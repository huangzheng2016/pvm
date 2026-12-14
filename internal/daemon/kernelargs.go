package daemon

import (
	"context"
	"errors"
	"fmt"
	"log"
	"slices"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// wantKernelArgs returns the guest kernel args the VM's CPU profile needs.
// ok is false while the VM runs on another accelerator than its build's
// own (a TCG fallback), when its args must be left as they are.
func (s *Server) wantKernelArgs(spec *vm.Spec, st *qemu.RunState) (want string, ok bool, err error) {
	tc, accel, err := s.qemuFor(spec)
	if err != nil {
		return "", false, err
	}
	if st != nil && st.Accel != "" && st.Accel != accel {
		return "", false, nil
	}
	prof, err := s.cpuProfile(spec, tc, accel)
	if err != nil {
		return "", false, err
	}
	return prof.KernelArgs(), true, nil
}

// kernelArgsCheck is a guest shell test that grub.cfg carries every arg of
// want and no other arg pvm manages.
func kernelArgsCheck(want string) string {
	check := "sync"
	for _, a := range qemu.ManagedKernelArgs {
		grep := "sudo grep -qwF -- " + shellQuote(a) + " /boot/grub/grub.cfg"
		if slices.Contains(strings.Fields(want), a) {
			check += " && " + grep
		} else {
			check += " && ! " + grep
		}
	}
	return check
}

// installKernelArgs makes the guest's grub boot with want: it writes or
// deletes the pvm drop-in, runs update-grub and checks grub.cfg. A guest
// whose grub.cfg already matches is left alone.
func (s *Server) installKernelArgs(ctx context.Context, spec *vm.Spec, want string) error {
	if err := vm.ValidateKernelArgs(want); err != nil {
		return err
	}
	check := kernelArgsCheck(want)
	if _, err := s.sshRunCtx(ctx, spec, check); err == nil {
		return nil
	}
	if out, err := s.sshRunCtx(ctx, spec, kernelArgsDropIn(want)+" && sudo update-grub 2>&1"); err != nil {
		err = fmt.Errorf("set guest kernel args %q: update-grub: %v%s", want, err, indentOutput(out))
		// Put back the drop-in for the recorded args, so a later
		// update-grub in the guest (a kernel update) keeps them.
		if _, rerr := s.sshRunCtx(ctx, spec, kernelArgsDropIn(spec.KernelArgs)); rerr != nil {
			err = errors.Join(err, fmt.Errorf("restore the guest grub drop-in for %s: %w", kernelArgsLabel(spec.KernelArgs), rerr))
		}
		return err
	}
	if out, err := s.sshRunCtx(ctx, spec, check); err != nil {
		return fmt.Errorf("guest grub does not carry kernel args %q after update-grub: %v%s", want, err, indentOutput(out))
	}
	return nil
}

// kernelArgsDropIn is the guest command that writes the pvm grub drop-in
// for args, or deletes it for none.
func kernelArgsDropIn(args string) string {
	if args == "" {
		return "sudo rm -f " + vm.GrubKernelArgsPath
	}
	return "printf %s " + shellQuote(vm.GrubKernelArgsContent(args)) + " | sudo tee " + vm.GrubKernelArgsPath + " >/dev/null"
}

// cmdlineMatches reports whether a booted kernel's cmdline has every arg
// of want and no other arg pvm manages.
func cmdlineMatches(cmdline, want string) bool {
	have := strings.Fields(cmdline)
	for _, a := range qemu.ManagedKernelArgs {
		if slices.Contains(have, a) != slices.Contains(strings.Fields(want), a) {
			return false
		}
	}
	return true
}

// reconcileKernelArgs brings a user VM's guest kernel args to what its CPU
// profile needs, in either direction: after the first boot of a base
// image, after `pvm qemu use --vm` moves it to a build with or without
// PerfVM, and after perfvm: off. It records the new args, cold-boots (a
// -no-reboot guest cannot restart itself) and checks /proc/cmdline. Args
// for PerfVM are checked on a pending (qemu64) boot first, so the guest
// never gets the PerfVM profile without them. On a mismatch the VM is stopped and
// left pending, so its next boot runs on the CPU model that is safe
// without the args. spec is updated in place.
func (s *Server) reconcileKernelArgs(ctx context.Context, spec *vm.Spec, seq uint64) error {
	st, err := s.instance(spec).Running()
	if err != nil {
		return err
	}
	want, ok, err := s.wantKernelArgs(spec, st)
	if err != nil {
		// The build cannot be resolved now; the VM's next start reports
		// why. Pending args are still those recorded for its build.
		if !spec.KernelArgsPending {
			log.Printf("vm %s: kernel args left as they are: %v", spec.Name, err)
			return nil
		}
		want, ok = spec.KernelArgs, true
	}
	if !ok || (!spec.KernelArgsPending && want == spec.KernelArgs) {
		return nil
	}
	if err := s.installKernelArgs(ctx, spec, want); err != nil {
		return err
	}
	checkFirst := slices.Contains(strings.Fields(want), qemu.KernelArgsAVX)
	if err := s.kernelArgsBoot(ctx, spec, seq, want, checkFirst); err != nil {
		return err
	}
	cmdline, err := s.sshRunCtx(ctx, spec, "cat /proc/cmdline")
	if err != nil {
		return fmt.Errorf("read guest kernel cmdline: %w", err)
	}
	if !cmdlineMatches(cmdline, want) {
		bootErr := fmt.Errorf("booted without kernel args %s (cmdline: %s)", kernelArgsLabel(want), strings.TrimSpace(cmdline))
		pendingErr := s.setKernelArgsPending(spec, true)
		stopErr := s.instance(spec).Stop()
		if pendingErr == nil && stopErr == nil {
			return fmt.Errorf("%w; vm stopped and safe boot state restored", bootErr)
		}
		return errors.Join(bootErr, pendingErr, stopErr)
	}
	if checkFirst {
		return s.kernelArgsBoot(ctx, spec, seq, want, false)
	}
	return nil
}

// kernelArgsBoot records args with pending and cold-boots the VM into the
// CPU model they give, then waits for SSH.
func (s *Server) kernelArgsBoot(ctx context.Context, spec *vm.Spec, seq uint64, args string, pending bool) error {
	what := "apply"
	if pending {
		what = "check"
	}
	s.stageIfCurrent(spec.Name, seq, "provision", "cold boot to "+what+" kernel args "+kernelArgsLabel(args))
	err := s.withInstallVM(ctx, spec, seq, func(fresh *vm.Spec) error {
		if err := s.recordKernelArgs(fresh, args, pending); err != nil {
			return err
		}
		log.Printf("vm %s: cold boot to %s guest kernel args %s", fresh.Name, what, kernelArgsLabel(args))
		if err := s.instance(fresh).Stop(); err != nil {
			return fmt.Errorf("stop for kernel args: %w", err)
		}
		s.invalidateAgent(fresh.Name)
		if _, _, err := s.startVM(ctx, fresh); err != nil {
			return fmt.Errorf("restart for kernel args: %w; run `pvm start %s`", err, fresh.Name)
		}
		return nil
	})
	if err != nil {
		return err
	}
	spec.KernelArgs, spec.KernelArgsPending = args, pending
	if err := s.waitSSHCtx(ctx, spec, 6*time.Minute); err != nil {
		return fmt.Errorf("after kernel-args cold boot: %w", err)
	}
	return nil
}

// recordKernelArgs stores the args grub now carries, so the next boot
// gets the CPU model they make safe, or qemu64 while pending. The caller
// holds the VM lock and cold-boots afterwards.
func (s *Server) recordKernelArgs(spec *vm.Spec, args string, pending bool) error {
	prevArgs, prevPending := spec.KernelArgs, spec.KernelArgsPending
	spec.KernelArgs, spec.KernelArgsPending = args, pending
	if err := spec.Save(s.P); err != nil {
		spec.KernelArgs, spec.KernelArgsPending = prevArgs, prevPending
		return fmt.Errorf("save %s spec: %w", spec.Name, err)
	}
	s.cacheSpec(spec)
	return nil
}

func kernelArgsLabel(args string) string {
	if args == "" {
		return "(none)"
	}
	return fmt.Sprintf("%q", args)
}

package cli

import (
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/keys"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func checkExistingKey(path string) error {
	if _, err := os.Lstat(path); err != nil {
		return err
	}
	return keys.CheckPermissions(path)
}

// Privacy checks read local snapshots only; they neither start the daemon nor
// probe destinations. Details deliberately omit paths, names and credentials.
func privacyChecks(p *paths.Paths, name string) []auditCheck {
	var checks []auditCheck
	add := func(name, status, detail string) { checks = append(checks, auditCheck{name, status, detail}) }
	if err := p.CheckPermissions(); err != nil {
		add("state_permissions", "fail", "state directory missing, unreadable, or not private; check owner and mode 0700")
	} else {
		add("state_permissions", "ok", "state directories are private")
	}
	cfg, err := config.Load(p.ConfigFile())
	if err != nil {
		add("update_check", "fail", "cannot parse local configuration")
	} else {
		enabled := (cfg.UpdateCheck || os.Getenv("PVM_UPDATE_CHECK") == "1") && os.Getenv("PVM_NO_UPDATE_CHECK") != "1"
		if enabled {
			add("update_check", "warn", "host update checks are enabled and contact GitHub")
		} else {
			add("update_check", "ok", "automatic host update checks are disabled")
		}
	}
	spec, err := vm.Load(p, name)
	if err != nil {
		add("vm", "fail", "VM metadata missing or unreadable")
		return checks
	}
	if err := checkExistingKey(spec.SSHKeyPath(p)); err != nil {
		add("ssh_key", "fail", "management private key missing or permissions unsafe; restore the key or restrict it to its owner")
	} else if spec.SSHKeyName == "" {
		add("ssh_key", "warn", "uses a shared management key, which can correlate guests")
	} else {
		add("ssh_key", "ok", "uses a dedicated management key")
	}
	switch spec.ShareMode {
	case vm.ShareNone:
		add("share", "ok", "automatic host share disabled")
	case vm.SharePrivate:
		add("share", "ok", "private per-VM share")
	default:
		add("share", "warn", "global writable share can transmit data between guests")
	}
	ro := 0
	for _, mount := range spec.Mounts {
		if mount.ReadOnly {
			ro++
		}
	}
	status := "ok"
	if len(spec.Mounts) != ro {
		status = "warn"
	}
	add("mounts", status, fmt.Sprintf("%d explicit mounts, %d read-only; source paths withheld", len(spec.Mounts), ro))
	store, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		add("route", "fail", "cluster state is unreadable")
		return checks
	}
	cl := store.Get(spec.ClusterID)
	if cl == nil {
		add("route", "warn", "no managed cluster route")
		return checks
	}
	via, ok := cl.VMExits[spec.Name]
	if !ok {
		via = cl.DefaultExit
	}
	if via == "" || via == exit.RouteDirect {
		add("default_route", "warn", "unmatched traffic uses host egress")
	} else if via == exit.RouteNoExit {
		add("default_route", "ok", "noexit: external egress is blocked")
	} else if _, err := exit.LoadEntry(filepath.Join(p.Home, "exits"), via); err != nil {
		add("default_route", "fail", "selected exit is missing or unreadable")
	} else {
		add("default_route", "ok", "unmatched traffic selects an exit; name withheld")
	}
	exceptions := 0
	for _, rule := range cl.Rules {
		if rule.Action == rules.Direct || rule.Action == rules.Internal {
			exceptions++
		}
	}
	if rg, isRG := cl.RuleGroups[via]; isRG {
		for _, rule := range rg {
			if rule.Action == rules.Direct || rule.Action == rules.Internal {
				exceptions++
			}
		}
	}
	status = "ok"
	if exceptions > 0 || len(cl.Rules) > 0 {
		status = "warn"
	}
	if len(cl.Rules) > 0 {
		add("route_exceptions", status, fmt.Sprintf("%d explicit direct/internal rules (%d deprecated legacy global rule(s) active; clear with `pvm route legacy clear -y`); patterns withheld", exceptions, len(cl.Rules)))
	} else {
		add("route_exceptions", status, fmt.Sprintf("%d explicit direct/internal rules; patterns withheld", exceptions))
	}
	add("runtime", "skipped", "local configuration only; live forwarding and tunnel-loss behavior not tested")
	return checks
}

func cmdPrivacyAudit(name string) int {
	if err := vm.ValidateName(name); err != nil {
		return fatalf("invalid VM name")
	}
	p, err := paths.Default()
	if err != nil {
		return fatalf("cannot locate pvm state")
	}
	return printAudit(os.Stdout, privacyChecks(p, name))
}

func CmdDoctor(args []string) int {
	args = scanJSONFlag(args)
	fix := false
	var rest []string
	for _, a := range args {
		if a == "--fix" || a == "-fix" {
			fix = true
		} else {
			rest = append(rest, a)
		}
	}
	if len(rest) != 0 {
		return fatalf("usage: pvm doctor [--fix] [--json]")
	}
	p, err := paths.Default()
	if err != nil {
		return fatalf("cannot locate pvm state")
	}
	checks := []auditCheck{}
	if fix {
		if n, err := doctorFixSafe(p); err != nil {
			checks = append(checks, auditCheck{"fix", "fail", err.Error()})
		} else {
			checks = append(checks, auditCheck{"fix", "ok", fmt.Sprintf("repaired %d item(s) (directory modes 0700, unreferenced temp artifacts)", n)})
		}
	}
	if err := p.CheckPermissions(); err != nil {
		checks = append(checks, auditCheck{"permissions", "fail", "check state directory ownership and mode 0700 (or run `pvm doctor --fix`)"})
	} else {
		checks = append(checks, auditCheck{"permissions", "ok", "state directories are private"})
	}
	specs, err := vm.ListAll(p)
	if err != nil {
		checks = append(checks, auditCheck{"metadata", "fail", "one or more VM metadata files are unreadable"})
	}
	if entries, err := exit.ListEntries(filepath.Join(p.Home, "exits")); err != nil {
		checks = append(checks, auditCheck{"exit_names", "fail", "one or more exit files are unreadable"})
	} else {
		for _, e := range entries {
			if exit.Reserved(e.Name) {
				checks = append(checks, auditCheck{"exit_names", "fail", exit.ReservedNameNote(e.Name)})
			}
		}
	}
	store, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		checks = append(checks, auditCheck{"clusters", "fail", "cluster state is unreadable"})
	}
	known := map[string]*vm.Spec{}
	var missingDisks, badKeys, badMembers []string
	for _, spec := range specs {
		known[spec.Name] = spec
		if _, err := os.Stat(spec.Disk(p)); err != nil {
			missingDisks = append(missingDisks, spec.Name)
		}
		if err := checkExistingKey(spec.SSHKeyPath(p)); err != nil {
			badKeys = append(badKeys, spec.Name)
		}
		if store != nil && spec.Role != "gateway" && spec.ClusterID != 0 {
			cl := store.Get(spec.ClusterID)
			if cl == nil || cl.VMs[spec.Name] == nil || cl.VMs[spec.Name].IP != spec.IP || cl.VMs[spec.Name].MAC != spec.MAC {
				badMembers = append(badMembers, spec.Name)
			}
		}
	}
	legacyRules := 0
	if store != nil {
		for _, cl := range store.List() {
			legacyRules += len(cl.Rules)
			for name := range cl.VMs {
				if known[name] == nil {
					badMembers = append(badMembers, name)
				}
			}
			for _, m := range cl.Maps {
				if member := cl.VMs[m.VM]; member == nil || member.IP != m.VMIP {
					badMembers = append(badMembers, m.VM)
				}
			}
		}
	}
	for _, item := range []struct {
		name string
		vms  []string
	}{{"disks", missingDisks}, {"keys", badKeys}, {"membership", badMembers}} {
		status := "ok"
		detail := "0 inconsistencies"
		if len(item.vms) != 0 {
			status = "fail"
			detail = fmt.Sprintf("%d inconsistencies: %s", len(item.vms), strings.Join(item.vms, ", "))
		}
		checks = append(checks, auditCheck{item.name, status, detail})
	}
	if legacyRules > 0 {
		checks = append(checks, auditCheck{"legacy_routes", "warn", fmt.Sprintf("%d deprecated legacy global rule(s) still active; they stop applying once cleared with `pvm route legacy clear -y`", legacyRules)})
	}
	checks = append(checks, hostDoctorChecks(p)...)
	checks = append(checks, windowsDoctorChecks(p)...)
	checks = append(checks, qemuDoctorChecks(p)...)
	checks = append(checks, auditCheck{"runtime", "skipped", "local disk snapshot; active relays and applied gateway rules are not inspected"})
	return printAudit(os.Stdout, checks)
}

var (
	doctorGOOS           = runtime.GOOS
	doctorLookPath       = exec.LookPath
	doctorServiceAtLogin = daemon.ServiceAtLogin
	doctorResolveQEMU    = qemu.Resolve
	doctorDetectAccel    = qemu.Detect
	doctorKVMPath        = "/dev/kvm"
)

func hostDoctorChecks(p *paths.Paths) []auditCheck {
	var checks []auditCheck
	add := func(name, status, detail string) { checks = append(checks, auditCheck{name, status, detail}) }

	if _, err := doctorLookPath("ssh"); err != nil {
		hint := "install the OpenSSH client"
		switch doctorGOOS {
		case "darwin":
			hint = "install Command Line Tools (xcode-select --install) or restore /usr/bin/ssh"
		case "linux":
			hint = "install it (for example: sudo apt install openssh-client, sudo dnf install openssh-clients, or sudo pacman -S openssh)"
		case "windows":
			hint = "enable Windows OpenSSH Client"
		}
		add("ssh_client", "fail", "OpenSSH client (ssh) was not found in PATH; "+hint)
	} else {
		add("ssh_client", "ok", "OpenSSH client is available")
	}

	switch st, err := doctorServiceAtLogin(p); {
	case err != nil:
		add("login_service", "warn", "cannot read the login service status; run `pvm daemon install` to reinstall it")
	case st == daemon.ServiceOld:
		add("login_service", "warn", "the login service is outdated; run `pvm daemon install` to update it so VMs set to autostart start at login")
	case st == daemon.ServiceCurrent:
		add("login_service", "ok", "login service is installed and starts autostart VMs at login")
	default:
		add("login_service", "ok", "login service is not installed; optional: run `pvm daemon install` to start autostart VMs at login")
	}

	if st, err := qemu.LoadState(p); err == nil && st.Default != "" {
		switch doctorGOOS {
		case "darwin":
			if tc, err := doctorResolveQEMU(p); err == nil {
				if doctorDetectAccel(tc, doctorGOOS) == qemu.AccelHVF {
					add("accelerator", "ok", "HVF hardware acceleration is available")
				} else {
					add("accelerator", "warn", "HVF is unavailable, so QEMU falls back to slow TCG; reboot the host if Hypervisor.framework is refusing new VMs")
				}
			}
		case "linux":
			f, err := os.OpenFile(doctorKVMPath, os.O_RDWR, 0)
			if err == nil {
				f.Close()
			}
			c := kvmAccelCheck(err)
			add("accelerator", c.Status, c.Detail)
		}
	}
	return checks
}

func kvmAccelCheck(openErr error) auditCheck {
	switch {
	case openErr == nil:
		return auditCheck{"accelerator", "ok", "KVM hardware acceleration is available"}
	case errors.Is(openErr, os.ErrPermission):
		return auditCheck{"accelerator", "warn", "/dev/kvm is not readable and writable by this user; add your user to the kvm group (sudo usermod -aG kvm $USER) and log in again, otherwise QEMU falls back to slow TCG"}
	case errors.Is(openErr, os.ErrNotExist):
		return auditCheck{"accelerator", "warn", "/dev/kvm is missing; enable hardware virtualization or nested virtualization, otherwise QEMU falls back to slow TCG"}
	default:
		return auditCheck{"accelerator", "warn", "/dev/kvm cannot be opened for reading and writing; check KVM device permissions, otherwise QEMU falls back to slow TCG"}
	}
}

// doctorFixSafe performs only non-destructive repairs: tightening private
// state directory modes to 0700 and removing temporary artifacts that no live
// VM or upgrade is using. It never touches SSH keys, vm.json or disks.
func doctorFixSafe(p *paths.Paths) (int, error) {
	fixed := 0
	for _, d := range []string{p.Home, p.Images, p.VMs, p.Clusters, p.Keys, p.Run, p.Runtime} {
		fi, err := os.Lstat(d)
		if os.IsNotExist(err) {
			continue
		}
		if err != nil || !fi.IsDir() || fi.Mode()&os.ModeSymlink != 0 {
			continue
		}
		if fi.Mode().Perm() != 0o700 {
			if err := os.Chmod(d, 0o700); err != nil {
				return fixed, err
			}
			fixed++
		}
	}
	patterns := []string{
		filepath.Join(p.Images, "*.tmp"),
		filepath.Join(p.Images, "golden", "*.tmp"),
		filepath.Join(p.Runtime, "qemu", ".upgrade-qemu-*"),
	}
	for _, pat := range patterns {
		matches, _ := filepath.Glob(pat)
		for _, m := range matches {
			if err := os.RemoveAll(m); err == nil {
				fixed++
			}
		}
	}
	tc, tcErr := qemu.Resolve(p)
	if entries, err := os.ReadDir(p.VMs); err == nil {
		for _, e := range entries {
			if !e.IsDir() {
				continue
			}
			vmDir := p.VMDir(e.Name())
			inst := &qemu.Instance{StatePath: filepath.Join(vmDir, "run.json")}
			if st, err := inst.Running(); err != nil || st != nil {
				continue
			}
			if matches, _ := filepath.Glob(filepath.Join(vmDir, ".tmp-*")); len(matches) > 0 {
				for _, m := range matches {
					if err := os.RemoveAll(m); err == nil {
						fixed++
					}
				}
			}
			if tcErr == nil && tc != nil && tc.Img != "" {
				overlay := filepath.Join(vmDir, "disk.qcow2")
				if cur, err := qemu.InspectBacking(tc.Img, overlay); err == nil && filepath.IsAbs(cur) {
					if target := findLocalImageByBase(p, filepath.Base(cur)); target != "" {
						if rel := vm.RelativeBacking(p, overlay, target); rel != cur {
							if err := qemu.RebaseBacking(tc.Img, overlay, rel); err == nil {
								fixed++
							}
						}
					}
				}
			}
		}
	}
	return fixed, nil
}

func findLocalImageByBase(p *paths.Paths, base string) string {
	for _, dir := range []string{p.Images, filepath.Join(p.Images, "golden")} {
		cand := filepath.Join(dir, base)
		if fi, err := os.Stat(cand); err == nil && fi.Mode().IsRegular() {
			return cand
		}
	}
	return ""
}

func routeExplanation(cl *cluster.Cluster, name, destination string) (string, error) {
	ip := net.ParseIP(destination)
	domain := destination
	if ip != nil {
		domain = ""
	}
	via, ok := cl.VMExits[name]
	source := "cluster default"
	if ok {
		source = "VM override"
	} else {
		via = cl.DefaultExit
	}
	if rg, isRG := cl.RuleGroups[via]; isRG {
		eng, err := rules.NewGroupEngine(rg, rules.DefaultInternal())
		if err != nil {
			return "", err
		}
		if d, matched := eng.Match(domain, ip); matched {
			if d.Internal {
				return "configured route: cluster-local (built-in internal suffix)", nil
			}
			if d.Action == rules.Proxy && d.Exit == exit.RouteNoExit {
				return "configured route: noexit (rule group; blocked)", nil
			}
			if d.Action == rules.Proxy {
				return "configured route: proxy (rule group; exit name withheld)", nil
			}
			return "configured route: direct (rule group; host egress)", nil
		}
		return "configured route: noexit (rule group terminal fallback; external egress blocked)", nil
	}
	eng, err := rules.NewEngine("", rules.DefaultInternal())
	if err != nil {
		return "", err
	}
	for _, rule := range cl.Rules {
		if err := eng.Add(rule); err != nil {
			return "", err
		}
	}
	if d, matched := eng.Match(domain, ip); matched {
		if d.Internal {
			return "configured route: cluster-local (built-in internal suffix)", nil
		}
		if d.Action == rules.Proxy && d.Exit == exit.RouteNoExit {
			return "configured route: noexit (explicit rule; blocked)", nil
		}
		if d.Action == rules.Proxy {
			return "configured route: proxy (explicit rule; exit name withheld)", nil
		}
		return "configured route: direct (explicit rule; host egress)", nil
	}
	if via == "" || via == exit.RouteDirect {
		return "configured route: direct (" + source + "; host egress)", nil
	}
	if via == exit.RouteNoExit {
		return "configured route: noexit (" + source + "; external egress blocked)", nil
	}
	return "configured route: proxy (" + source + "; exit name withheld)", nil
}

func cmdRouteExplain(args []string) int {
	args = scanJSONFlag(args)
	if len(args) != 2 {
		return fatalf("usage: pvm route explain <vm> <domain-or-ip>")
	}
	if err := vm.ValidateName(args[0]); err != nil {
		return fatalf("invalid VM name")
	}
	p, err := paths.Default()
	if err != nil {
		return fatalf("cannot locate pvm state")
	}
	spec, err := vm.Load(p, args[0])
	if err != nil {
		return fatalf("cannot read VM metadata")
	}
	store, err := cluster.LoadStore(p.Clusters)
	if err != nil {
		return fatalf("cannot read cluster state")
	}
	cl := store.Get(spec.ClusterID)
	if cl == nil {
		return fatalf("VM has no managed cluster route")
	}
	result, err := routeExplanation(cl, spec.Name, args[1])
	if err != nil {
		return fatalf("invalid stored routing rules")
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]string{"vm": spec.Name, "destination": args[1], "decision": result}}))
	}
	fmt.Println(result)
	fmt.Println("Local configuration only; no DNS query or connection made. Domain results do not include CIDR rules for unresolved addresses or cached direct-domain IPs.")
	return 0
}

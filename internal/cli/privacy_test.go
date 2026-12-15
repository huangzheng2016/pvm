package cli

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/cluster"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/gw/rules"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestPrivacyAuditRedactsAndDoesNotInitializeState(t *testing.T) {
	p := paths.New(filepath.Join(t.TempDir(), "absent"))
	var out bytes.Buffer
	if printAudit(&out, privacyChecks(p, "dev1")) != 1 {
		t.Fatal("missing state must fail")
	}
	if _, err := os.Stat(p.Home); !os.IsNotExist(err) {
		t.Fatalf("audit created state: %v", err)
	}
	if strings.Contains(out.String(), p.Home) || strings.Contains(out.String(), "dev1") {
		t.Fatalf("private identifier leaked: %s", out.String())
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(p.VMDir("dev1"), 0700); err != nil {
		t.Fatal(err)
	}
	spec := &vm.Spec{Name: "dev1", ShareMode: vm.ShareGlobal, Mounts: []vm.GuestMount{{Host: "/private/example", Guest: "/work"}}}
	if err := spec.Save(p); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	printAudit(&out, privacyChecks(p, "dev1"))
	for _, private := range []string{p.Home, "/private/example", "dev1"} {
		if strings.Contains(out.String(), private) {
			t.Fatalf("private identifier leaked: %s", private)
		}
	}
	if !strings.Contains(out.String(), "share=warn") {
		t.Fatalf("missing share warning: %s", out.String())
	}
}

func TestRouteExplanationUsesRulePriorityWithoutResolving(t *testing.T) {
	cl := &cluster.Cluster{DefaultExit: "my-exit", VMExits: map[string]string{"dev1": "direct"}, Rules: []rules.Rule{
		{Type: rules.CIDR, Pattern: "203.0.113.0/24", Action: rules.Direct},
		{Type: rules.DomainSuffix, Pattern: "example.com", Action: rules.Proxy, Exit: "my-exit"},
		{Type: rules.DomainSuffix, Pattern: "example.net", Action: rules.Proxy, Exit: "noexit"},
	}}
	for _, tt := range []struct{ destination, want string }{
		{"example.com", "proxy (explicit rule"},
		{"www.example.net", "noexit (explicit rule; blocked"},
		{"203.0.113.1", "direct (explicit rule"},
		{"dev1.pvm.internal", "cluster-local"},
		{"unmatched.test", "direct (VM override"},
	} {
		got, err := routeExplanation(cl, "dev1", tt.destination)
		if err != nil || !strings.Contains(got, tt.want) {
			t.Fatalf("%s: %s, %v", tt.destination, got, err)
		}
		if strings.Contains(got, "my-exit") {
			t.Fatal("exit identifier leaked")
		}
	}
}

func doctorCheckByName(checks []auditCheck, name string) *auditCheck {
	for i := range checks {
		if checks[i].Name == name {
			return &checks[i]
		}
	}
	return nil
}

func stubDoctorDeps(t *testing.T) {
	t.Helper()
	oldGOOS, oldLook, oldSvc, oldResolve, oldDetect, oldKVM := doctorGOOS, doctorLookPath, doctorServiceAtLogin, doctorResolveQEMU, doctorDetectAccel, doctorKVMPath
	t.Cleanup(func() {
		doctorGOOS, doctorLookPath, doctorServiceAtLogin, doctorResolveQEMU, doctorDetectAccel, doctorKVMPath = oldGOOS, oldLook, oldSvc, oldResolve, oldDetect, oldKVM
	})
}

func TestDoctorHostChecksSSHAndLoginService(t *testing.T) {
	stubDoctorDeps(t)
	p := paths.New(t.TempDir())
	doctorGOOS = "linux"
	doctorLookPath = func(string) (string, error) { return "", errors.New("missing") }
	doctorServiceAtLogin = func(*paths.Paths) (daemon.ServiceState, error) { return daemon.ServiceOld, nil }

	checks := hostDoctorChecks(p)
	ssh := doctorCheckByName(checks, "ssh_client")
	if ssh == nil || ssh.Status != "fail" || !strings.Contains(ssh.Detail, "openssh-client") {
		t.Fatalf("missing ssh check = %+v", ssh)
	}
	svc := doctorCheckByName(checks, "login_service")
	if svc == nil || svc.Status != "warn" || !strings.Contains(svc.Detail, "pvm daemon install") {
		t.Fatalf("old login service check = %+v", svc)
	}
	if doctorCheckByName(checks, "accelerator") != nil {
		t.Fatal("accelerator check must be skipped when no QEMU build is selected")
	}

	doctorLookPath = func(string) (string, error) { return "/usr/bin/ssh", nil }
	doctorServiceAtLogin = func(*paths.Paths) (daemon.ServiceState, error) { return daemon.ServiceCurrent, nil }
	checks = hostDoctorChecks(p)
	if ssh := doctorCheckByName(checks, "ssh_client"); ssh == nil || ssh.Status != "ok" {
		t.Fatalf("ssh check = %+v", ssh)
	}
	if svc := doctorCheckByName(checks, "login_service"); svc == nil || svc.Status != "ok" {
		t.Fatalf("current login service check = %+v", svc)
	}
}

func TestDoctorHostChecksAccelerators(t *testing.T) {
	stubDoctorDeps(t)
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p.QEMUState(), []byte(`{"schema":1,"default":"official","builds":[{"id":"official","source":"official","system":"/nonexistent"}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	doctorLookPath = func(string) (string, error) { return "/usr/bin/ssh", nil }
	doctorServiceAtLogin = func(*paths.Paths) (daemon.ServiceState, error) { return daemon.ServiceNone, nil }
	doctorResolveQEMU = func(*paths.Paths) (*qemu.Toolchain, error) { return &qemu.Toolchain{}, nil }

	doctorGOOS = "darwin"
	doctorDetectAccel = func(*qemu.Toolchain, string) qemu.Accel { return qemu.AccelHVF }
	if c := doctorCheckByName(hostDoctorChecks(p), "accelerator"); c == nil || c.Status != "ok" {
		t.Fatalf("darwin HVF check = %+v", c)
	}
	doctorDetectAccel = func(*qemu.Toolchain, string) qemu.Accel { return qemu.AccelTCG }
	if c := doctorCheckByName(hostDoctorChecks(p), "accelerator"); c == nil || c.Status != "warn" || !strings.Contains(c.Detail, "HVF") {
		t.Fatalf("darwin TCG fallback check = %+v", c)
	}

	doctorGOOS = "linux"
	kvmFile := filepath.Join(t.TempDir(), "kvm")
	if err := os.WriteFile(kvmFile, nil, 0o600); err != nil {
		t.Fatal(err)
	}
	doctorKVMPath = kvmFile
	if c := doctorCheckByName(hostDoctorChecks(p), "accelerator"); c == nil || c.Status != "ok" {
		t.Fatalf("linux KVM check = %+v", c)
	}
	doctorKVMPath = kvmFile + ".absent"
	if c := doctorCheckByName(hostDoctorChecks(p), "accelerator"); c == nil || c.Status != "warn" || !strings.Contains(c.Detail, "TCG") {
		t.Fatalf("linux missing KVM check = %+v", c)
	}
	if c := kvmAccelCheck(os.ErrPermission); c.Status != "warn" || !strings.Contains(c.Detail, "kvm") || !strings.Contains(c.Detail, "TCG") {
		t.Fatalf("linux KVM permission check = %+v", c)
	}
}

func TestDoctorCmdReportsHostChecks(t *testing.T) {
	stubDoctorDeps(t)
	home := t.TempDir()
	state := filepath.Join(t.TempDir(), "state")
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("PVM_HOME", state)
	p, err := paths.Default()
	if err != nil {
		t.Fatal(err)
	}
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	doctorLookPath = func(string) (string, error) { return "/usr/bin/ssh", nil }
	doctorServiceAtLogin = func(*paths.Paths) (daemon.ServiceState, error) { return daemon.ServiceNone, nil }
	code, out := captureStdout(t, func() int { return CmdDoctor(nil) })
	if code != 0 {
		t.Fatalf("CmdDoctor exit %d:\n%s", code, out)
	}
	for _, want := range []string{"ssh_client=ok", "login_service=ok"} {
		if !strings.Contains(out, want) {
			t.Errorf("CmdDoctor output missing %q:\n%s", want, out)
		}
	}
}

func TestMountReadOnlyFlag(t *testing.T) {
	options, err := parseMountAddArgs([]string{"dev1", "--read-only", "/host:/guest"})
	if err != nil || !options.readOnly {
		t.Fatalf("options=%+v err=%v", options, err)
	}
}

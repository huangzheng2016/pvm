package daemon

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func newPinTestServer(t *testing.T, accel qemu.Accel, declares map[string]bool) (*Server, *vm.Spec) {
	t.Helper()
	base, spec, _ := newMountTestServer(t)
	p := base.P
	tc := &qemu.Toolchain{
		System:   "/fake/qemu-system",
		Build:    &qemu.BuildIdentity{ID: "11.1.3-pvm1", Source: qemu.SourceProject, Version: "11.1.3", SystemSHA256: "aa"},
		Declares: declares,
	}
	if err := qemu.UpdateState(p, func(st *qemu.State) error {
		st.Put(qemu.Build{BuildIdentity: *tc.Build, System: tc.System})
		st.Default = tc.Build.ID
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	s := NewServer(p, &config.Config{}, tc, accel, nil)
	s.vms[spec.Name] = spec
	return s, spec
}

func postVMQEMU(s *Server, body string) *httptest.ResponseRecorder {
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("POST", "/v1/vms/dev1/qemu", bytes.NewBufferString(body)))
	return rr
}

func TestVMQEMUPin(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, map[string]bool{qemu.DeclareWHPXAVX: true})
	saved := func() *vm.Spec {
		t.Helper()
		got, err := vm.Load(s.P, spec.Name)
		if err != nil {
			t.Fatal(err)
		}
		return got
	}
	for body, want := range map[string]string{
		`{}`:                      "nothing to change",
		`{"build":"latest"}`:      "invalid QEMU build",
		`{"build":"../x"}`:        "invalid QEMU build",
		`{"build":"11.1.4-pvm1"}`: "removed meanwhile",
	} {
		rr := postVMQEMU(s, body)
		if rr.Code < 400 || !strings.Contains(rr.Body.String(), want) {
			t.Errorf("%s: %d %s, want an error with %q", body, rr.Code, rr.Body.String(), want)
		}
	}
	if got := saved(); got.QEMUBuild != "" {
		t.Fatalf("a refused request changed the spec: %+v", got)
	}

	rr := postVMQEMU(s, `{"build":"11.1.3-pvm1"}`)
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"perfvm":true`) || !strings.Contains(rr.Body.String(), qemu.KernelArgsAVX) {
		t.Fatalf("pin: %d %s", rr.Code, rr.Body.String())
	}
	if got := saved(); got.QEMUBuild != "11.1.3-pvm1" {
		t.Fatalf("after pin: %+v", got)
	}
	if cached, _ := s.getSpec(spec.Name); cached.QEMUBuild != "11.1.3-pvm1" {
		t.Fatalf("the daemon would start the vm with %+v", cached)
	}

	// an unconsumed snapshot holds the build that wrote it
	manifest := filepath.Join(s.P.VMDir(spec.Name), "snapshot.json")
	if err := os.WriteFile(manifest, []byte(`{"name":"dev1","consumed":false,"qemu_build":{"id":"official","source":"official","version":"11.1.3","system_sha256":"bb"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if rr := postVMQEMU(s, `{"build":"default"}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "restores only into that build") {
		t.Errorf("rebuild with a snapshot of another build: %d %s", rr.Code, rr.Body.String())
	}
	if err := os.Remove(manifest); err != nil {
		t.Fatal(err)
	}

	if rr := postVMQEMU(s, `{"build":"default"}`); rr.Code != 200 {
		t.Fatalf("back to default: %d %s", rr.Code, rr.Body.String())
	}
	if got := saved(); got.QEMUBuild != "" {
		t.Fatalf("after default: %+v", got)
	}
}

func TestStatusListsPinnedBuilds(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, nil)
	spec.QEMUBuild = "11.1.3-pvm1"
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	s.cacheSpec(spec)
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("GET", "/v1/status", nil))
	if rr.Code != 200 || !strings.Contains(rr.Body.String(), `"qemu_builds":[{`) || !strings.Contains(rr.Body.String(), `"vms":["dev1"]`) {
		t.Fatalf("status: %d %s", rr.Code, rr.Body.String())
	}
}

func TestPerfVMProfile(t *testing.T) {
	ok := map[string]bool{qemu.DeclareWHPXAVX: true}
	for _, c := range []struct {
		name     string
		accel    qemu.Accel
		declares map[string]bool
		config   string
		role     string
		want     bool
	}{
		{"whpx, validated build", qemu.AccelWHPX, ok, "", "user", true},
		{"whpx, auto", qemu.AccelWHPX, ok, "perfvm: auto\n", "user", true},
		{"perfvm off", qemu.AccelWHPX, ok, "perfvm: off\n", "user", false},
		{"gateway", qemu.AccelWHPX, ok, "", "gateway", false},
		{"build not validated", qemu.AccelWHPX, nil, "", "user", false},
		{"kvm", qemu.AccelKVM, ok, "", "user", false},
	} {
		s, spec := newPinTestServer(t, c.accel, c.declares)
		if c.config != "" {
			if err := os.WriteFile(s.P.ConfigFile(), []byte(c.config), 0o600); err != nil {
				t.Fatal(err)
			}
		}
		spec.Role = c.role
		got, err := s.cpuProfile(spec, s.TC, c.accel)
		if err != nil || got.PerfVM != c.want {
			t.Errorf("%s: PerfVM = %v, %v; want %v", c.name, got.PerfVM, err, c.want)
		}
	}
}

// A virgl GPU asked for while the VM ran is added at its next cold start,
// and waits while a RAM snapshot is to be restored.
func TestApplyVirglNext(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, map[string]bool{qemu.DeclareVirgl: true})
	s.TC.Caps.Virgl = true
	spec.VirglNext = true
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	snap := qemu.SnapPaths(s.P.VMDir(spec.Name)).Manifest
	if err := os.MkdirAll(filepath.Dir(snap), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte(`{"name":"dev1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.applyVirglNext(spec); err != nil || spec.Virgl || !spec.VirglNext {
		t.Fatalf("with a snapshot to restore: virgl %v, next %v, %v", spec.Virgl, spec.VirglNext, err)
	}
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	if err := s.applyVirglNext(spec); err != nil || !spec.Virgl || spec.VirglNext {
		t.Fatalf("cold start: virgl %v, next %v, %v", spec.Virgl, spec.VirglNext, err)
	}
	if saved, err := vm.Load(s.P, spec.Name); err != nil || !saved.Virgl || saved.VirglNext {
		t.Fatalf("saved spec: %+v, %v", saved, err)
	}
	// a build without virgl refuses the start, naming the way out
	spec.Virgl, spec.VirglNext, spec.VirglOffNext = false, true, false
	s.TC.Caps.Virgl = false
	if err := s.applyVirglNext(spec); err == nil || !strings.Contains(err.Error(), "--no-virgl") {
		t.Fatalf("build without virgl: %v", err)
	}
	// turning virgl off at the next cold start waits for a snapshot and clears virgl
	spec.Virgl, spec.VirglNext, spec.VirglOffNext = true, false, true
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(snap, []byte(`{"name":"dev1"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := s.applyVirglNext(spec); err != nil || !spec.Virgl || !spec.VirglOffNext {
		t.Fatalf("off with snapshot: virgl %v, off_next %v, %v", spec.Virgl, spec.VirglOffNext, err)
	}
	if err := os.Remove(snap); err != nil {
		t.Fatal(err)
	}
	if err := s.applyVirglNext(spec); err != nil || spec.Virgl || spec.VirglOffNext {
		t.Fatalf("off cold start: virgl %v, off_next %v, %v", spec.Virgl, spec.VirglOffNext, err)
	}
	if saved, err := vm.Load(s.P, spec.Name); err != nil || saved.Virgl || saved.VirglOffNext {
		t.Fatalf("saved off spec: %+v, %v", saved, err)
	}
}

func TestVMQEMUVirglImageValidation(t *testing.T) {
	s, spec := newPinTestServer(t, qemu.AccelWHPX, map[string]bool{qemu.DeclareVirgl: true})
	s.TC.Caps.Virgl = true
	spec.Image = "ubuntu:24.04"
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	if rr := postVMQEMU(s, `{"virgl":true}`); rr.Code != 409 || !strings.Contains(rr.Body.String(), "TigerVNC") {
		t.Fatalf("ubuntu:24.04 --virgl = %d %s", rr.Code, rr.Body.String())
	}
	// An existing ubuntu:24.04 VM with virgl on must still be allowed to turn it off.
	spec.Virgl = true
	if err := spec.Save(s.P); err != nil {
		t.Fatal(err)
	}
	if rr := postVMQEMU(s, `{"virgl":false}`); rr.Code != 200 || !strings.Contains(rr.Body.String(), `"virgl":false`) {
		t.Fatalf("ubuntu:24.04 --no-virgl = %d %s", rr.Code, rr.Body.String())
	}
}

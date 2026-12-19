package daemon

import (
	"bytes"
	"net/http/httptest"
	"os"
	"testing"

	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/qemu"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestAutostartSetPersistsAndRejectsGateway(t *testing.T) {
	home := t.TempDir()
	t.Setenv("PVM_HOME", home)
	p := paths.New(home)
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	for _, spec := range []*vm.Spec{
		{Name: "dev1", Role: "user", User: "dev", CPUs: 1, MemMB: 128},
		{Name: "gw1", Role: "gateway", CPUs: 1, MemMB: 128},
	} {
		if err := os.MkdirAll(p.VMDir(spec.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := spec.Save(p); err != nil {
			t.Fatal(err)
		}
	}
	s := NewServer(p, &config.Config{}, nil, qemu.AccelTCG, nil)

	req := httptest.NewRequest("POST", "/v1/vms/dev1/autostart", bytes.NewBufferString(`{"on":true}`))
	req.SetPathValue("name", "dev1")
	rr := httptest.NewRecorder()
	s.handleAutostartSet(rr, req)
	if rr.Code != 200 {
		t.Fatalf("set autostart: %d %s", rr.Code, rr.Body.String())
	}
	got, err := vm.Load(p, "dev1")
	if err != nil || !got.Autostart {
		t.Fatalf("autostart not saved: %+v %v", got, err)
	}

	req = httptest.NewRequest("POST", "/v1/vms/gw1/autostart", bytes.NewBufferString(`{"on":true}`))
	req.SetPathValue("name", "gw1")
	rr = httptest.NewRecorder()
	s.handleAutostartSet(rr, req)
	if rr.Code != 400 {
		t.Fatalf("gateway autostart must be refused: %d %s", rr.Code, rr.Body.String())
	}
}

func TestAutostartDoesNotListGateway(t *testing.T) {
	s := newPushTestServer(t)
	cl, err := s.Clusters.Ensure(1)
	if err != nil {
		t.Fatal(err)
	}
	for _, spec := range []*vm.Spec{
		{Name: "dev1", Role: "user", User: "dev", CPUs: 1, MemMB: 128, ClusterID: cl.ID, Autostart: false},
		{Name: cl.Gateway, Role: "gateway", User: "pvmgw", CPUs: 1, MemMB: 128, ClusterID: cl.ID},
	} {
		if err := os.MkdirAll(s.P.VMDir(spec.Name), 0o700); err != nil {
			t.Fatal(err)
		}
		if err := spec.Save(s.P); err != nil {
			t.Fatal(err)
		}
	}
	t.Cleanup(s.prewarmWG.Wait)
	starting := s.autostartVMs()
	if len(starting) != 0 {
		t.Fatalf("autostartVMs must not include gateways or non-autostart user VMs, got %v", starting)
	}
}

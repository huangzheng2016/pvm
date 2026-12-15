package daemon

import (
	"bytes"
	"net/http/httptest"
	"os"
	"path/filepath"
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
		if err := os.MkdirAll(filepath.Dir(p.QMPSock(spec.Name)), 0o700); err != nil {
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

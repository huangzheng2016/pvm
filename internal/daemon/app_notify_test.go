package daemon

import (
	"testing"

	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestNotifyStreamTargetGating(t *testing.T) {
	if !validStreamTarget("notify") || !validStreamTarget("notify:desktop") {
		t.Fatal("notify stream targets must be valid")
	}
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	s := &Server{P: p}
	spec := &vm.Spec{Name: "dev1", GuestUID: 1000}

	// Default is off -> 403.
	if _, code, err := s.clipTarget(spec, "notify"); err == nil || code != 403 {
		t.Fatalf("expected 403 when notifications off, got code=%d err=%v", code, err)
	}
	if _, code, err := s.clipTarget(spec, "notify:desktop"); err == nil || code != 403 {
		t.Fatalf("expected 403 for desktop when notifications off, got code=%d err=%v", code, err)
	}

	if err := s.saveAppState("dev1", &appState{Notifications: true}); err != nil {
		t.Fatal(err)
	}
	got, code, err := s.clipTarget(spec, "notify")
	if err != nil || code != 0 || got != "notify:1000" {
		t.Fatalf("notify target = (%q, %d, %v), want notify:1000", got, code, err)
	}
	got, code, err = s.clipTarget(spec, "notify:desktop")
	if err != nil || code != 0 || got != "notify:1000:desktop" {
		t.Fatalf("notify:desktop target = (%q, %d, %v), want notify:1000:desktop", got, code, err)
	}
}

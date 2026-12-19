package daemon

import (
	"bufio"
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestEventsStreamBroadcastsMutations(t *testing.T) {
	s := &Server{events: newEventHub()}
	s.events.debounce = 20 * time.Millisecond

	ts := httptest.NewServer(http.HandlerFunc(s.handleEvents))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("expected initial event, err=%v", sc.Err())
	}
	var ev stateEvent
	if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "state" || ev.Reason != "connected" {
		t.Fatalf("unexpected initial event: %+v", ev)
	}

	s.notifyState("vm_start")
	s.notifyState("vm_ready") // debounced into one notification

	if !sc.Scan() {
		t.Fatalf("expected broadcast event, err=%v", sc.Err())
	}
	var ev2 stateEvent
	if err := json.Unmarshal(sc.Bytes(), &ev2); err != nil {
		t.Fatal(err)
	}
	if ev2.Type != "state" || ev2.Seq != 1 || ev2.Reason != "vm_ready" {
		t.Fatalf("unexpected broadcast event: %+v", ev2)
	}
}

func TestEventsStreamBroadcastsVMStages(t *testing.T) {
	s := &Server{events: newEventHub()}
	s.events.debounce = 20 * time.Millisecond

	ts := httptest.NewServer(http.HandlerFunc(s.handleEvents))
	defer ts.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.URL, nil)
	if err != nil {
		t.Fatal(err)
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()

	sc := bufio.NewScanner(resp.Body)
	if !sc.Scan() {
		t.Fatalf("expected initial event, err=%v", sc.Err())
	}

	s.stage("dev1", "ssh", "waiting for ssh")

	if !sc.Scan() {
		t.Fatalf("expected stage event, err=%v", sc.Err())
	}
	var ev stateEvent
	if err := json.Unmarshal(sc.Bytes(), &ev); err != nil {
		t.Fatal(err)
	}
	if ev.Type != "state" || ev.Reason != "vm:dev1:ssh" {
		t.Fatalf("unexpected stage broadcast: %+v", ev)
	}
}

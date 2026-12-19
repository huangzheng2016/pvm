package qemu

import (
	"bufio"
	"encoding/json"
	"net"
	"testing"
)

func TestQMPSetLink(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	type req struct {
		Execute   string         `json:"execute"`
		Arguments map[string]any `json:"arguments"`
	}
	gotCh := make(chan []req, 1)
	go func() {
		conn, err := ln.Accept()
		if err != nil {
			return
		}
		defer conn.Close()
		_, _ = conn.Write([]byte(`{"QMP":{"version":{"qemu":{"micro":0,"minor":1,"major":11}}}}` + "\n"))
		sc := bufio.NewScanner(conn)
		var seen []req
		for sc.Scan() {
			var r req
			if err := json.Unmarshal(sc.Bytes(), &r); err == nil {
				seen = append(seen, r)
			}
			_, _ = conn.Write([]byte(`{"return":{}}` + "\n"))
		}
		gotCh <- seen
	}()

	q, err := DialQMP("tcp:" + ln.Addr().String())
	if err != nil {
		t.Fatalf("DialQMP: %v", err)
	}
	if err := q.SetLink("nic0", false); err != nil {
		t.Fatalf("SetLink(false): %v", err)
	}
	if err := q.SetLink("nic0", true); err != nil {
		t.Fatalf("SetLink(true): %v", err)
	}
	q.Close()

	seen := <-gotCh
	if len(seen) != 3 {
		t.Fatalf("got %d QMP commands, want 3: %+v", len(seen), seen)
	}
	if seen[1].Execute != "set_link" || seen[1].Arguments["name"] != "nic0" || seen[1].Arguments["up"] != false {
		t.Fatalf("first set_link mismatch: %+v", seen[1])
	}
	if seen[2].Execute != "set_link" || seen[2].Arguments["name"] != "nic0" || seen[2].Arguments["up"] != true {
		t.Fatalf("second set_link mismatch: %+v", seen[2])
	}
}

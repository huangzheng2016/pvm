package gateway

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSocks accepts SOCKS5 CONNECTs and joins each to target, whatever
// address it names, as a node would.
func fakeSocks(t *testing.T, target string) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	go func() {
		for {
			c, err := ln.Accept()
			if err != nil {
				return
			}
			go func() {
				defer c.Close()
				buf := make([]byte, 262)
				if _, err := io.ReadFull(c, buf[:3]); err != nil {
					return
				}
				c.Write([]byte{5, 0})
				if _, err := io.ReadFull(c, buf[:5]); err != nil {
					return
				}
				if _, err := io.ReadFull(c, buf[:int(buf[4])+2]); err != nil {
					return
				}
				up, err := net.Dial("tcp4", target)
				if err != nil {
					return
				}
				defer up.Close()
				c.Write([]byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0})
				go io.Copy(up, c)
				io.Copy(c, up)
			}()
		}
	}()
	return ln.Addr().(*net.TCPAddr).Port
}

func TestTestNodes(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/down") {
			w.Write(make([]byte, 2<<20))
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	oldL, oldS := nodeLatencyURL, nodeSpeedURL
	nodeLatencyURL, nodeSpeedURL = "http://node-test.example.com/generate_204", "http://node-test.example.com/down"
	defer func() { nodeLatencyURL, nodeSpeedURL = oldL, oldS }()

	good := fakeSocks(t, srv.Listener.Addr().String())
	// a port nothing listens on: a node that cannot be reached
	ln, _ := net.Listen("tcp4", "127.0.0.1:0")
	dead := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	res := TestNodes(context.Background(), []int{good, dead}, true)
	if !res[0].Reachable || res[0].Error != "" || res[0].Mbps <= 0 || res[0].Port != good {
		t.Fatalf("good node: %+v", res[0])
	}
	if res[1].Reachable || res[1].Error == "" || res[1].Mbps != 0 {
		t.Fatalf("dead node: %+v", res[1])
	}
	if strings.Contains(res[1].Error, "node-test.example.com") {
		t.Errorf("the error names the test URL: %s", res[1].Error)
	}
}

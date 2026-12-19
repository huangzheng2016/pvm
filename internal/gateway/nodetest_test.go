package gateway

import (
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

// fakeSocks accepts SOCKS5 CONNECTs and optionally UDP ASSOCIATEs.
func fakeSocks(t *testing.T, target string, allowUDP bool) int {
	t.Helper()
	ln, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { ln.Close() })
	var udpRelayPort int
	if allowUDP {
		uln, err := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { uln.Close() })
		udpRelayPort = uln.LocalAddr().(*net.UDPAddr).Port
		go func() {
			buf := make([]byte, 1500)
			for {
				n, src, err := uln.ReadFromUDP(buf)
				if err != nil {
					return
				}
				if n < 10+12 || buf[3] != 1 {
					continue
				}
				// Echo a minimal valid DNS response with QR=1 and matching txid
				reply := make([]byte, 10+12)
				copy(reply[:10], buf[:10])
				copy(reply[10:12], buf[10:12])
				reply[12] = 0x81 // QR=1, RD=1
				reply[13] = 0x80
				_, _ = uln.WriteToUDP(reply, src)
			}
		}()
	}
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
				if _, err := io.ReadFull(c, buf[:4]); err != nil {
					return
				}
				cmd, atyp := buf[1], buf[3]
				switch atyp {
				case 1:
					if _, err := io.ReadFull(c, buf[:6]); err != nil {
						return
					}
				case 3:
					if _, err := io.ReadFull(c, buf[:1]); err != nil {
						return
					}
					if _, err := io.ReadFull(c, buf[:int(buf[0])+2]); err != nil {
						return
					}
				default:
					return
				}
				if cmd == 3 {
					if !allowUDP {
						c.Write([]byte{5, 7, 0, 1, 0, 0, 0, 0, 0, 0})
						return
					}
					rep := []byte{5, 0, 0, 1, 127, 0, 0, 1, 0, 0}
					binary.BigEndian.PutUint16(rep[8:10], uint16(udpRelayPort))
					c.Write(rep)
					// Hold control connection open until client closes
					_, _ = io.Copy(io.Discard, c)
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
	oldL, oldS, oldU := nodeLatencyURL, nodeSpeedURL, nodeUDPTarget
	nodeLatencyURL, nodeSpeedURL, nodeUDPTarget = "http://node-test.example.com/generate_204", "http://node-test.example.com/down", "127.0.0.1:5353"
	defer func() { nodeLatencyURL, nodeSpeedURL, nodeUDPTarget = oldL, oldS, oldU }()

	good := fakeSocks(t, srv.Listener.Addr().String(), true)
	tcpOnly := fakeSocks(t, srv.Listener.Addr().String(), false)
	// a port nothing listens on: a node that cannot be reached
	ln, _ := net.Listen("tcp4", "127.0.0.1:0")
	dead := ln.Addr().(*net.TCPAddr).Port
	ln.Close()

	res := TestNodesWithConcurrency(context.Background(), []int{good, tcpOnly, dead}, true, 2)
	if !res[0].Reachable || !res[0].UDP || res[0].UDPError != "" || res[0].Error != "" || res[0].Mbps <= 0 || res[0].Port != good {
		t.Fatalf("good node: %+v", res[0])
	}
	if !res[1].Reachable || res[1].UDP || res[1].UDPError == "" || res[1].Error != "" {
		t.Fatalf("tcp-only node: %+v", res[1])
	}
	if res[2].Reachable || res[2].UDP || res[2].Error == "" || res[2].Mbps != 0 {
		t.Fatalf("dead node: %+v", res[2])
	}
	if strings.Contains(res[2].Error, "node-test.example.com") {
		t.Errorf("the error names the test URL: %s", res[2].Error)
	}
}

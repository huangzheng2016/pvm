package daemon

import (
	"bytes"
	"context"
	"encoding/binary"
	"io"
	"net"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/fido2"
	"github.com/huangzheng2016/pvm/internal/stream"
	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestPasskeyBridgeLifecycleOverStream(t *testing.T) {
	spec := &vm.Spec{Name: "dev1", User: "u", GuestUID: 1000}
	s := newAuditTestServer(t, spec)
	s.passkeys.isRunning = func(*vm.Spec) bool { return true }
	var verified []fido2.VerifyRequest
	s.passkeys.verify = func(_ context.Context, req fido2.VerifyRequest) (bool, error) {
		verified = append(verified, req)
		return true, nil
	}

	// Wire an in-memory pvm.stream session between the daemon and a fake guest.
	hostConn, guestConn := net.Pipe()
	defer hostConn.Close()
	defer guestConn.Close()

	guestFIDOOpened := make(chan net.Conn, 1)
	guestFIDOClosed := make(chan struct{})
	go func() {
		_ = stream.Serve(guestConn, func(target string) (io.ReadWriteCloser, error) {
			if target != "fido:1000" {
				t.Errorf("unexpected stream target %q", target)
				return nil, io.EOF
			}
			a, b := net.Pipe()
			guestFIDOOpened <- a
			return &notifyCloseConn{Conn: b, onClose: func() { close(guestFIDOClosed) }}, nil
		})
	}()

	sess, err := stream.Client(context.Background(), hostConn)
	if err != nil {
		t.Fatalf("stream.Client: %v", err)
	}
	defer sess.Close()
	s.streamState.sessions = map[string]*stream.Session{"dev1": sess}

	// Enable passkeys via PUT /v1/vms/dev1/apps/config -> starts bridge & opens fido:1000.
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("PUT", "/v1/vms/dev1/apps/config", strings.NewReader(`{"passkeys":"host"}`)))
	if rr.Code != 200 {
		t.Fatalf("PUT passkeys=host: %d %s", rr.Code, rr.Body.String())
	}

	var fidoConn net.Conn
	select {
	case fidoConn = <-guestFIDOOpened:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for daemon to open fido:1000 stream")
	}
	defer fidoConn.Close()

	// Send CTAPHID_INIT over the guest side of the fido:1000 stream.
	nonce := []byte{0x10, 0x20, 0x30, 0x40, 0x50, 0x60, 0x70, 0x80}
	var pkt [64]byte
	binary.BigEndian.PutUint32(pkt[0:4], 0xFFFFFFFF)
	pkt[4] = 0x86 // CTAPHID_INIT
	binary.BigEndian.PutUint16(pkt[5:7], 8)
	copy(pkt[7:15], nonce)
	if _, err := fidoConn.Write(pkt[:]); err != nil {
		t.Fatalf("write INIT: %v", err)
	}
	var resp [64]byte
	if _, err := io.ReadFull(fidoConn, resp[:]); err != nil {
		t.Fatalf("read INIT resp: %v", err)
	}
	if resp[4] != 0x86 || !bytes.Equal(resp[7:15], nonce) {
		t.Fatalf("bad INIT resp: cmd=%x nonce=%x", resp[4], resp[7:15])
	}
	cid := binary.BigEndian.Uint32(resp[15:19])

	// Send CTAP2 GetInfo (0x04) over CTAPHID_CBOR (0x90).
	clear(pkt[:])
	binary.BigEndian.PutUint32(pkt[0:4], cid)
	pkt[4] = 0x90
	binary.BigEndian.PutUint16(pkt[5:7], 1)
	pkt[7] = 0x04
	if _, err := fidoConn.Write(pkt[:]); err != nil {
		t.Fatalf("write GetInfo: %v", err)
	}
	if _, err := io.ReadFull(fidoConn, resp[:]); err != nil {
		t.Fatalf("read GetInfo resp: %v", err)
	}
	if resp[4] != 0x90 || resp[7] != 0x00 {
		t.Fatalf("GetInfo failed: cmd=%x status=%x", resp[4], resp[7])
	}
	// Drain any continuation packets of GetInfo so net.Pipe does not block.
	totalLen := int(binary.BigEndian.Uint16(resp[5:7]))
	for got := 64 - 7; got < totalLen; got += 64 - 5 {
		if _, err := io.ReadFull(fidoConn, resp[:]); err != nil {
			t.Fatalf("read GetInfo continuation: %v", err)
		}
	}

	// Disable passkeys -> bridge stops and closes fido:1000 stream.
	rr = httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("PUT", "/v1/vms/dev1/apps/config", strings.NewReader(`{"passkeys":"off"}`)))
	if rr.Code != 200 {
		t.Fatalf("PUT passkeys=off: %d %s", rr.Code, rr.Body.String())
	}
	select {
	case <-guestFIDOClosed:
	case <-time.After(3 * time.Second):
		t.Fatal("fido:1000 stream did not close when passkeys turned off")
	}
	if len(verified) != 0 {
		t.Fatalf("GetInfo should not invoke host verifier, got %+v", verified)
	}
}

type notifyCloseConn struct {
	net.Conn
	onClose func()
}

func (c *notifyCloseConn) Close() error {
	if c.onClose != nil {
		fn := c.onClose
		c.onClose = nil
		fn()
	}
	return c.Conn.Close()
}

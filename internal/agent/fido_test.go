package agent

import (
	"bytes"
	"encoding/binary"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/fido2"
)

func TestFIDOUHIDEncodingAndOutputExtract(t *testing.T) {
	createEv := encodeUHIDCreate2("PVM Passkey", "pvm.stream/0", "pvm-fido2-0", fido2.ReportDescriptor)
	if len(createEv) != uhidEventSize {
		t.Fatalf("create2 len = %d, want %d", len(createEv), uhidEventSize)
	}
	if got := binary.LittleEndian.Uint32(createEv[0:4]); got != uhidCreate2 {
		t.Fatalf("create2 type = %d, want %d", got, uhidCreate2)
	}
	if got := binary.LittleEndian.Uint16(createEv[260:262]); int(got) != len(fido2.ReportDescriptor) {
		t.Fatalf("rd_size = %d, want %d", got, len(fido2.ReportDescriptor))
	}
	if got := binary.LittleEndian.Uint32(createEv[264:268]); got != fidoVendorID {
		t.Fatalf("vendor = 0x%x, want 0x%x", got, fidoVendorID)
	}
	if got := binary.LittleEndian.Uint32(createEv[268:272]); got != fidoProductID {
		t.Fatalf("product = 0x%x, want 0x%x", got, fidoProductID)
	}

	wantPkt := bytes.Repeat([]byte{0xAB}, fidoPacketSize)
	// 65-byte report with leading 0x00 report ID (standard Linux hidraw unnumbered report).
	ev65 := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(ev65[0:4], uhidOutput)
	ev65[4] = 0x00
	copy(ev65[5:5+fidoPacketSize], wantPkt)
	binary.LittleEndian.PutUint16(ev65[4100:4102], fidoPacketSize+1)
	got65, ok := extractUHIDOutputPacket(ev65)
	if !ok || !bytes.Equal(got65[:], wantPkt) {
		t.Fatalf("extract 65B = ok:%v match:%v", ok, bytes.Equal(got65[:], wantPkt))
	}

	// 64-byte raw report without report ID.
	ev64 := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(ev64[0:4], uhidOutput)
	copy(ev64[4:4+fidoPacketSize], wantPkt)
	binary.LittleEndian.PutUint16(ev64[4100:4102], fidoPacketSize)
	got64, ok := extractUHIDOutputPacket(ev64)
	if !ok || !bytes.Equal(got64[:], wantPkt) {
		t.Fatalf("extract 64B = ok:%v match:%v", ok, bytes.Equal(got64[:], wantPkt))
	}

	// Non-output event is ignored.
	evOther := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(evOther[0:4], 2)
	if _, ok := extractUHIDOutputPacket(evOther); ok {
		t.Fatal("non-output event should be ignored")
	}
}

func TestFIDOLookupUserAndUdevRule(t *testing.T) {
	passwd := "root:x:0:0:root:/root:/bin/bash\nalice:x:1000:1000::/home/alice:/bin/bash\n"
	user, err := lookupUserByUID(strings.NewReader(passwd), 1000)
	if err != nil || user != "alice" {
		t.Fatalf("lookupUserByUID(1000) = %q, %v; want alice", user, err)
	}
	if _, err := lookupUserByUID(strings.NewReader(passwd), 9999); err == nil {
		t.Fatal("missing uid should error")
	}
	rule := passkeyUdevRule("alice")
	if !strings.Contains(rule, `OWNER="alice"`) || !strings.Contains(rule, `TAG+="snap_firefox_firefox"`) {
		t.Fatalf("unexpected udev rule: %s", rule)
	}
}

//go:build darwin

package hostnet

import (
	"os"
	"reflect"
	"syscall"
	"testing"
)

func TestDarwinParsers(t *testing.T) {
	hw := parseHardwarePorts("Hardware Port: Wi-Fi\nDevice: en0\nEthernet Address: aa:bb:cc:dd:ee:ff\n\nHardware Port: Bridge\nDevice: bridge0\n")
	if !hw["en0"] || hw["bridge0"] {
		t.Fatalf("hardware ports = %v", hw)
	}
	nwi := "Network information\n\nIPv4 network interface information\n   en0 : flags 0x5 (IPv4,DNS)\n  utun3 : flags 0x4 (IPv4)\n\nIPv6 network interface information\n   en0 : flags 0x4 (IPv6)\n"
	order := parseScutilIPv4Order(nwi)
	if !reflect.DeepEqual(order, []string{"en0", "utun3"}) {
		t.Fatalf("scutil order = %v", order)
	}
}

func TestDarwinIPv6BindControl(t *testing.T) {
	ifc := SelectPhysical()
	if ifc == nil || ifc.Index <= 0 {
		t.Skip("no physical interface on this host")
	}
	fd, err := syscall.Socket(syscall.AF_INET6, syscall.SOCK_STREAM, 0)
	if err != nil {
		t.Fatal(err)
	}
	f := os.NewFile(uintptr(fd), "v6")
	defer f.Close()
	rc, err := f.SyscallConn()
	if err != nil {
		t.Fatal(err)
	}
	// Must not fail with EINVAL whether the NIC has global IPv6 or not.
	if err := bindControl(ifc.Name, ifc.Index)("tcp6", "[2606:4700:4700::1111]:443", rc); err != nil {
		t.Fatalf("IPv6 bindControl failed: %v", err)
	}
}

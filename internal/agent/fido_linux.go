//go:build linux

package agent

import (
	"fmt"
	"io"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fido2"
	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const (
	uhidDevicePath  = "/dev/uhid"
	passkeyRulePath = "/etc/udev/rules.d/69-pvm-passkey.rules"
	fidoHIDIDLine   = "HID_ID=0003:00001209:0000F1D0"
)

var (
	fidoMu         sync.Mutex
	activeFIDO     *uhidDevice
	snapConnectRan sync.Once
)

type uhidDevice struct {
	f         *os.File
	closeOnce sync.Once
	closed    chan struct{}

	readBuf []byte
	evBuf   []byte

	writeMu  sync.Mutex
	writeBuf []byte
}

func openFIDODevice(uid int) (io.ReadWriteCloser, error) {
	fidoMu.Lock()
	old := activeFIDO
	activeFIDO = nil
	fidoMu.Unlock()

	if old != nil {
		_ = old.Close()
		<-old.closed
	}

	user, err := lookupGuestUser(uid)
	if err != nil {
		return nil, err
	}
	if err := prepareGuestFIDO(user); err != nil {
		return nil, err
	}

	f, err := os.OpenFile(uhidDevicePath, os.O_RDWR, 0)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", uhidDevicePath, err)
	}
	createEv := encodeUHIDCreate2("PVM Passkey", "pvm.stream/0", "pvm-fido2-0", fido2.ReportDescriptor)
	if _, err := f.Write(createEv); err != nil {
		f.Close()
		return nil, fmt.Errorf("uhid create2: %w", err)
	}

	dev := &uhidDevice{
		f:      f,
		closed: make(chan struct{}),
		evBuf:  make([]byte, uhidEventSize+64),
	}
	fidoMu.Lock()
	activeFIDO = dev
	fidoMu.Unlock()

	// Grant hidraw ownership to the VM user and trigger udev so snap-confine
	// device cgroups pick up the newly hot-plugged token immediately.
	go grantHIDRawAccess(uid)

	return dev, nil
}

func lookupGuestUser(uid int) (string, error) {
	f, err := os.Open("/etc/passwd")
	if err != nil {
		return "", err
	}
	defer f.Close()
	return lookupUserByUID(f, uid)
}

func prepareGuestFIDO(user string) error {
	if _, err := os.Stat(uhidDevicePath); os.IsNotExist(err) {
		if out, err := exec.Command("modprobe", "uhid").CombinedOutput(); err != nil {
			return fmt.Errorf("modprobe uhid: %v (%s)", err, strings.TrimSpace(string(out)))
		}
	}
	rule := passkeyUdevRule(user)
	if existing, err := os.ReadFile(passkeyRulePath); err != nil || string(existing) != rule {
		if err := os.MkdirAll(filepath.Dir(passkeyRulePath), 0o755); err != nil {
			return err
		}
		if err := fsutil.AtomicWrite(passkeyRulePath, []byte(rule), 0o644); err != nil {
			return err
		}
		_ = exec.Command("udevadm", "control", "--reload-rules").Run()
	}
	snapConnectRan.Do(func() {
		if _, err := os.Stat("/snap/bin/firefox"); err == nil {
			_ = exec.Command("snap", "connect", "firefox:u2f-devices").Run()
		}
	})
	return nil
}

func grantHIDRawAccess(uid int) {
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		matches, _ := filepath.Glob("/sys/class/hidraw/hidraw*/device/uevent")
		for _, m := range matches {
			raw, err := os.ReadFile(m)
			if err != nil || !strings.Contains(string(raw), fidoHIDIDLine) {
				continue
			}
			name := filepath.Base(filepath.Dir(filepath.Dir(m)))
			devPath := filepath.Join("/dev", name)
			if err := os.Chown(devPath, uid, 0); err != nil {
				log.Printf("agent: fido chown %s: %v", devPath, err)
			}
			if err := os.Chmod(devPath, 0o600); err != nil {
				log.Printf("agent: fido chmod %s: %v", devPath, err)
			}
			_ = exec.Command("udevadm", "trigger", "--action=add", filepath.Join("/sys/class/hidraw", name)).Run()
			return
		}
		time.Sleep(50 * time.Millisecond)
	}
}

func (d *uhidDevice) Read(p []byte) (int, error) {
	if len(d.readBuf) > 0 {
		n := copy(p, d.readBuf)
		d.readBuf = d.readBuf[n:]
		return n, nil
	}
	for {
		n, err := d.f.Read(d.evBuf)
		if err != nil {
			return 0, err
		}
		pkt, ok := extractUHIDOutputPacket(d.evBuf[:n])
		if !ok {
			continue
		}
		copied := copy(p, pkt[:])
		if copied < len(pkt) {
			d.readBuf = append(d.readBuf[:0], pkt[copied:]...)
		}
		return copied, nil
	}
}

func (d *uhidDevice) Write(p []byte) (int, error) {
	d.writeMu.Lock()
	defer d.writeMu.Unlock()
	d.writeBuf = append(d.writeBuf, p...)
	for len(d.writeBuf) >= fidoPacketSize {
		ev := encodeUHIDInput2(d.writeBuf[:fidoPacketSize])
		if _, err := d.f.Write(ev); err != nil {
			return 0, err
		}
		d.writeBuf = d.writeBuf[fidoPacketSize:]
	}
	return len(p), nil
}

func (d *uhidDevice) Close() error {
	var err error
	d.closeOnce.Do(func() {
		_, _ = d.f.Write(encodeUHIDDestroy())
		err = d.f.Close()
		fidoMu.Lock()
		if activeFIDO == d {
			activeFIDO = nil
		}
		fidoMu.Unlock()
		close(d.closed)
	})
	return err
}

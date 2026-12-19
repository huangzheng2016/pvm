package agent

import (
	"bufio"
	"encoding/binary"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
)

// Linux <linux/uhid.h> packed struct uhid_event constants and offsets.
const (
	uhidEventSize = 4376

	uhidDestroy = 1
	uhidOutput  = 6
	uhidCreate2 = 11
	uhidInput2  = 12

	uhidBusUSB = 0x03

	fidoVendorID   = 0x1209
	fidoProductID  = 0xF1D0
	fidoPacketSize = 64
)

var validPasswdUserRe = regexp.MustCompile(`^[a-z_][a-z0-9_-]{0,31}$`)

func encodeUHIDCreate2(name, phys, uniq string, reportDesc []byte) []byte {
	buf := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(buf[0:4], uhidCreate2)
	copy(buf[4:132], name)
	copy(buf[132:196], phys)
	copy(buf[196:260], uniq)
	binary.LittleEndian.PutUint16(buf[260:262], uint16(len(reportDesc)))
	binary.LittleEndian.PutUint16(buf[262:264], uhidBusUSB)
	binary.LittleEndian.PutUint32(buf[264:268], fidoVendorID)
	binary.LittleEndian.PutUint32(buf[268:272], fidoProductID)
	binary.LittleEndian.PutUint32(buf[272:276], 0x0100)
	binary.LittleEndian.PutUint32(buf[276:280], 0)
	copy(buf[280:], reportDesc)
	return buf
}

func encodeUHIDInput2(pkt []byte) []byte {
	buf := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(buf[0:4], uhidInput2)
	binary.LittleEndian.PutUint16(buf[4:6], uint16(len(pkt)))
	copy(buf[6:], pkt)
	return buf
}

func encodeUHIDDestroy() []byte {
	buf := make([]byte, uhidEventSize)
	binary.LittleEndian.PutUint32(buf[0:4], uhidDestroy)
	return buf
}

// extractUHIDOutputPacket parses a raw uhid_event read from /dev/uhid.
// If it is a UHID_OUTPUT event containing a 64-byte CTAPHID packet (with or
// without Linux's leading 0x00 unnumbered report ID byte), it returns the
// 64-byte packet and ok=true.
func extractUHIDOutputPacket(ev []byte) ([fidoPacketSize]byte, bool) {
	var out [fidoPacketSize]byte
	if len(ev) < 4103 {
		return out, false
	}
	if binary.LittleEndian.Uint32(ev[0:4]) != uhidOutput {
		return out, false
	}
	size := int(binary.LittleEndian.Uint16(ev[4100:4102]))
	data := ev[4:4100]
	switch {
	case size == fidoPacketSize+1 && data[0] == 0x00:
		copy(out[:], data[1:1+fidoPacketSize])
		return out, true
	case size == fidoPacketSize:
		copy(out[:], data[:fidoPacketSize])
		return out, true
	default:
		return out, false
	}
}

func lookupUserByUID(r io.Reader, uid int) (string, error) {
	want := strconv.Itoa(uid)
	sc := bufio.NewScanner(r)
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ":")
		if len(parts) < 3 {
			continue
		}
		if parts[2] == want {
			if !validPasswdUserRe.MatchString(parts[0]) {
				return "", fmt.Errorf("invalid username %q for uid %d", parts[0], uid)
			}
			return parts[0], nil
		}
	}
	if err := sc.Err(); err != nil {
		return "", err
	}
	return "", fmt.Errorf("uid %d not found in /etc/passwd", uid)
}

func passkeyUdevRule(user string) string {
	return fmt.Sprintf(
		"SUBSYSTEM==\"hidraw\", KERNEL==\"hidraw*\", KERNELS==\"*:1209:F1D0.*\", OWNER=%q, MODE=\"0600\", ENV{ID_FIDO_TOKEN}=\"1\", ENV{ID_SECURITY_TOKEN}=\"1\", TAG+=\"uaccess\", TAG+=\"snap_firefox_firefox\", TAG+=\"snap_chromium_chromium\"\n",
		user,
	)
}

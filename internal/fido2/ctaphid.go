package fido2

import (
	"context"
	"encoding/binary"
	"io"
	"sync"
	"time"
)

const (
	hidPacketSize   = 64
	hidBroadcastCID = 0xFFFFFFFF

	hidCmdPing      = 0x81
	hidCmdInit      = 0x86
	hidCmdWink      = 0x88
	hidCmdCBOR      = 0x90
	hidCmdCancel    = 0x91
	hidCmdKeepalive = 0xBB
	hidCmdError     = 0xBF

	hidErrInvalidCmd  = 0x01
	hidErrInvalidPar  = 0x02
	hidErrInvalidLen  = 0x03
	hidErrInvalidSeq  = 0x04
	hidErrMsgTimeout  = 0x05
	hidErrChannelBusy = 0x06
	hidErrInvalidCID  = 0x0B

	hidCapWink = 0x01
	hidCapCBOR = 0x04
	hidCapNMSG = 0x08

	hidKeepaliveUPNeeded = 0x02
	hidKeepaliveInterval = 200 * time.Millisecond
)

// ReportDescriptor is the standard 34-byte FIDO CTAPHID USB HID descriptor
// (Usage Page 0xF1D0, Usage 0x01, 64-byte input and output reports).
var ReportDescriptor = []byte{
	0x06, 0xD0, 0xF1, // Usage Page (FIDO Alliance)
	0x09, 0x01, // Usage (U2F HID Authenticator Device)
	0xA1, 0x01, // Collection (Application)
	0x09, 0x20, // Usage (Input Report Data)
	0x15, 0x00, // Logical Minimum (0)
	0x26, 0xFF, 0x00, // Logical Maximum (255)
	0x75, 0x08, // Report Size (8)
	0x95, 0x40, // Report Count (64)
	0x81, 0x02, // Input (Data, Variable, Absolute)
	0x09, 0x21, // Usage (Output Report Data)
	0x15, 0x00, // Logical Minimum (0)
	0x26, 0xFF, 0x00, // Logical Maximum (255)
	0x75, 0x08, // Report Size (8)
	0x95, 0x40, // Report Count (64)
	0x91, 0x02, // Output (Data, Variable, Absolute)
	0xC0, // End Collection
}

type hidReassembly struct {
	cid      uint32
	cmd      byte
	totalLen int
	nextSeq  byte
	buf      []byte
}

// ServeHID runs the CTAPHID transport loop over a stream of 64-byte HID
// packets until ctx is canceled or rw returns an error.
func ServeHID(ctx context.Context, rw io.ReadWriter, auth *Authenticator) error {
	var (
		writeMu sync.Mutex
		nextCID uint32 = 1
		cids           = map[uint32]bool{}
		reasm          = map[uint32]*hidReassembly{}

		inflightMu     sync.Mutex
		inflightSeq    uint64
		inflightCID    uint32
		inflightCancel context.CancelFunc
	)

	sendMessage := func(cid uint32, cmd byte, payload []byte) error {
		writeMu.Lock()
		defer writeMu.Unlock()
		var pkt [hidPacketSize]byte
		binary.BigEndian.PutUint32(pkt[0:4], cid)
		pkt[4] = cmd
		binary.BigEndian.PutUint16(pkt[5:7], uint16(len(payload)))
		n := copy(pkt[7:], payload)
		if _, err := rw.Write(pkt[:]); err != nil {
			return err
		}
		rem := payload[n:]
		var seq byte
		for len(rem) > 0 {
			clear(pkt[:])
			binary.BigEndian.PutUint32(pkt[0:4], cid)
			pkt[4] = seq
			k := copy(pkt[5:], rem)
			if _, err := rw.Write(pkt[:]); err != nil {
				return err
			}
			rem = rem[k:]
			seq++
		}
		return nil
	}

	sendError := func(cid uint32, code byte) {
		_ = sendMessage(cid, hidCmdError, []byte{code})
	}

	dispatch := func(cid uint32, cmd byte, payload []byte) error {
		switch cmd {
		case hidCmdInit:
			if len(payload) != 8 {
				sendError(cid, hidErrInvalidLen)
				return nil
			}
			var assigned uint32
			if cid == hidBroadcastCID {
				assigned = nextCID
				nextCID++
				if nextCID == 0 || nextCID == hidBroadcastCID {
					nextCID = 1
				}
				cids[assigned] = true
			} else if cids[cid] {
				assigned = cid
				delete(reasm, cid)
			} else {
				sendError(cid, hidErrInvalidCID)
				return nil
			}
			var resp [17]byte
			copy(resp[0:8], payload)
			binary.BigEndian.PutUint32(resp[8:12], assigned)
			resp[12] = 2                                   // CTAPHID protocol version
			resp[13] = 1                                   // major
			resp[14] = 6                                   // minor
			resp[15] = 0                                   // build
			resp[16] = hidCapWink | hidCapCBOR | hidCapNMSG // capabilities = 0x0D
			return sendMessage(cid, hidCmdInit, resp[:])

		case hidCmdPing:
			if !cids[cid] {
				sendError(cid, hidErrInvalidCID)
				return nil
			}
			return sendMessage(cid, hidCmdPing, payload)

		case hidCmdWink:
			if !cids[cid] {
				sendError(cid, hidErrInvalidCID)
				return nil
			}
			if len(payload) != 0 {
				sendError(cid, hidErrInvalidLen)
				return nil
			}
			return sendMessage(cid, hidCmdWink, nil)

		case hidCmdCancel:
			inflightMu.Lock()
			if inflightCID == cid && inflightCancel != nil {
				inflightCancel()
			}
			inflightMu.Unlock()
			return nil

		case hidCmdCBOR:
			if !cids[cid] {
				sendError(cid, hidErrInvalidCID)
				return nil
			}
			inflightMu.Lock()
			if inflightCancel != nil {
				inflightMu.Unlock()
				sendError(cid, hidErrChannelBusy)
				return nil
			}
			txCtx, txCancel := context.WithCancel(ctx)
			inflightSeq++
			mySeq := inflightSeq
			inflightCID = cid
			inflightCancel = txCancel
			inflightMu.Unlock()

			reqCopy := append([]byte(nil), payload...)
			go func() {
				clearInflight := func() {
					txCancel()
					inflightMu.Lock()
					if inflightSeq == mySeq {
						inflightCID = 0
						inflightCancel = nil
					}
					inflightMu.Unlock()
				}
				defer clearInflight()

				done := make(chan []byte, 1)
				go func() {
					done <- auth.HandleCBOR(txCtx, reqCopy)
				}()

				ticker := time.NewTicker(hidKeepaliveInterval)
				defer ticker.Stop()
				for {
					select {
					case resp := <-done:
						clearInflight()
						_ = sendMessage(cid, hidCmdCBOR, resp)
						return
					case <-ticker.C:
						if err := sendMessage(cid, hidCmdKeepalive, []byte{hidKeepaliveUPNeeded}); err != nil {
							txCancel()
							return
						}
					case <-ctx.Done():
						return
					}
				}
			}()
			return nil

		default:
			sendError(cid, hidErrInvalidCmd)
			return nil
		}
	}

	defer func() {
		inflightMu.Lock()
		if inflightCancel != nil {
			inflightCancel()
		}
		inflightMu.Unlock()
	}()

	var pkt [hidPacketSize]byte
	for {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if _, err := io.ReadFull(rw, pkt[:]); err != nil {
			return err
		}
		cid := binary.BigEndian.Uint32(pkt[0:4])
		if cid == 0 {
			sendError(cid, hidErrInvalidCID)
			continue
		}
		if pkt[4]&0x80 != 0 {
			// Initialization packet.
			cmd := pkt[4]
			bcnt := int(binary.BigEndian.Uint16(pkt[5:7]))
			if bcnt > maxCTAPMsg {
				sendError(cid, hidErrInvalidLen)
				continue
			}
			if cmd == hidCmdCancel {
				_ = dispatch(cid, cmd, nil)
				continue
			}
			if bcnt <= len(pkt)-7 {
				delete(reasm, cid)
				if err := dispatch(cid, cmd, pkt[7:7+bcnt]); err != nil {
					return err
				}
				continue
			}
			buf := make([]byte, 0, bcnt)
			buf = append(buf, pkt[7:]...)
			reasm[cid] = &hidReassembly{
				cid:      cid,
				cmd:      cmd,
				totalLen: bcnt,
				nextSeq:  0,
				buf:      buf,
			}
		} else {
			// Continuation packet.
			seq := pkt[4]
			r := reasm[cid]
			if r == nil {
				continue
			}
			if seq != r.nextSeq {
				delete(reasm, cid)
				sendError(cid, hidErrInvalidSeq)
				continue
			}
			r.nextSeq++
			need := r.totalLen - len(r.buf)
			take := len(pkt) - 5
			if take > need {
				take = need
			}
			r.buf = append(r.buf, pkt[5:5+take]...)
			if len(r.buf) == r.totalLen {
				delete(reasm, cid)
				if err := dispatch(cid, r.cmd, r.buf); err != nil {
					return err
				}
			}
		}
	}
}

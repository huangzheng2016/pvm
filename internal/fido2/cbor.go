package fido2

import (
	"bytes"
	"encoding/binary"
	"errors"
	"fmt"
	"math"
	"sort"
	"unicode/utf8"
)

const (
	cborMaxBytes = 4096
	cborMaxDepth = 8
	cborMaxItems = 64
)

var (
	errCBORInvalid = errors.New("invalid cbor")
	errCBORLimit   = errors.New("cbor limit exceeded")
)

// cborMapEntry represents one key-value pair in a CBOR map.
// Keys in CTAP2 are either int64 (including uint) or string.
type cborMapEntry struct {
	key any
	val any
}

func encodeCBOR(v any) ([]byte, error) {
	var buf bytes.Buffer
	if err := appendCBOR(&buf, v); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}

func appendCBORHead(buf *bytes.Buffer, major byte, n uint64) {
	hi := major << 5
	switch {
	case n < 24:
		buf.WriteByte(hi | byte(n))
	case n <= math.MaxUint8:
		buf.WriteByte(hi | 24)
		buf.WriteByte(byte(n))
	case n <= math.MaxUint16:
		buf.WriteByte(hi | 25)
		var b [2]byte
		binary.BigEndian.PutUint16(b[:], uint16(n))
		buf.Write(b[:])
	case n <= math.MaxUint32:
		buf.WriteByte(hi | 26)
		var b [4]byte
		binary.BigEndian.PutUint32(b[:], uint32(n))
		buf.Write(b[:])
	default:
		buf.WriteByte(hi | 27)
		var b [8]byte
		binary.BigEndian.PutUint64(b[:], n)
		buf.Write(b[:])
	}
}

func appendCBOR(buf *bytes.Buffer, v any) error {
	switch x := v.(type) {
	case int:
		return appendCBORInt64(buf, int64(x))
	case int64:
		return appendCBORInt64(buf, x)
	case uint:
		appendCBORHead(buf, 0, uint64(x))
		return nil
	case uint64:
		appendCBORHead(buf, 0, x)
		return nil
	case bool:
		if x {
			buf.WriteByte(0xf5)
		} else {
			buf.WriteByte(0xf4)
		}
		return nil
	case []byte:
		appendCBORHead(buf, 2, uint64(len(x)))
		buf.Write(x)
		return nil
	case string:
		appendCBORHead(buf, 3, uint64(len(x)))
		buf.WriteString(x)
		return nil
	case []string:
		appendCBORHead(buf, 4, uint64(len(x)))
		for _, s := range x {
			appendCBORHead(buf, 3, uint64(len(s)))
			buf.WriteString(s)
		}
		return nil
	case []any:
		appendCBORHead(buf, 4, uint64(len(x)))
		for _, item := range x {
			if err := appendCBOR(buf, item); err != nil {
				return err
			}
		}
		return nil
	case []cborMapEntry:
		return appendCBORMap(buf, x)
	default:
		return fmt.Errorf("unsupported cbor type %T", v)
	}
}

func appendCBORInt64(buf *bytes.Buffer, n int64) error {
	if n >= 0 {
		appendCBORHead(buf, 0, uint64(n))
	} else {
		appendCBORHead(buf, 1, uint64(-1-n))
	}
	return nil
}

// appendCBORMap encodes a CBOR map in CTAP2 canonical order:
// keys sorted by encoded byte length first, then lexicographically by bytes.
func appendCBORMap(buf *bytes.Buffer, entries []cborMapEntry) error {
	type encodedKV struct {
		k []byte
		v []byte
	}
	items := make([]encodedKV, 0, len(entries))
	for _, e := range entries {
		kb, err := encodeCBOR(e.key)
		if err != nil {
			return err
		}
		vb, err := encodeCBOR(e.val)
		if err != nil {
			return err
		}
		items = append(items, encodedKV{k: kb, v: vb})
	}
	sort.Slice(items, func(i, j int) bool {
		if len(items[i].k) != len(items[j].k) {
			return len(items[i].k) < len(items[j].k)
		}
		return bytes.Compare(items[i].k, items[j].k) < 0
	})
	appendCBORHead(buf, 5, uint64(len(items)))
	for _, it := range items {
		buf.Write(it.k)
		buf.Write(it.v)
	}
	return nil
}

type cborDecoder struct {
	data []byte
	pos  int
}

func decodeCBOR(data []byte) (any, error) {
	if len(data) == 0 || len(data) > cborMaxBytes {
		return nil, errCBORInvalid
	}
	d := &cborDecoder{data: data}
	val, err := d.readValue(0)
	if err != nil {
		return nil, err
	}
	if d.pos != len(d.data) {
		return nil, errCBORInvalid
	}
	return val, nil
}

func (d *cborDecoder) readByte() (byte, error) {
	if d.pos >= len(d.data) {
		return 0, errCBORInvalid
	}
	b := d.data[d.pos]
	d.pos++
	return b, nil
}

func (d *cborDecoder) readBytes(n uint64) ([]byte, error) {
	if n > uint64(len(d.data)-d.pos) {
		return nil, errCBORInvalid
	}
	out := make([]byte, n)
	copy(out, d.data[d.pos:d.pos+int(n)])
	d.pos += int(n)
	return out, nil
}

func (d *cborDecoder) readArg(ai byte) (uint64, error) {
	switch {
	case ai < 24:
		return uint64(ai), nil
	case ai == 24:
		b, err := d.readByte()
		return uint64(b), err
	case ai == 25:
		b, err := d.readBytes(2)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint16(b)), nil
	case ai == 26:
		b, err := d.readBytes(4)
		if err != nil {
			return 0, err
		}
		return uint64(binary.BigEndian.Uint32(b)), nil
	case ai == 27:
		b, err := d.readBytes(8)
		if err != nil {
			return 0, err
		}
		return binary.BigEndian.Uint64(b), nil
	default:
		// Indefinite-length items (31) and reserved values are invalid in CTAP2.
		return 0, errCBORInvalid
	}
}

func (d *cborDecoder) readValue(depth int) (any, error) {
	if depth > cborMaxDepth {
		return nil, errCBORLimit
	}
	head, err := d.readByte()
	if err != nil {
		return nil, err
	}
	major := head >> 5
	ai := head & 0x1f
	switch major {
	case 0: // unsigned integer
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > math.MaxInt64 {
			return n, nil
		}
		return int64(n), nil
	case 1: // negative integer
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > math.MaxInt64 {
			return nil, errCBORInvalid
		}
		return -1 - int64(n), nil
	case 2: // byte string
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		return d.readBytes(n)
	case 3: // text string
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		b, err := d.readBytes(n)
		if err != nil {
			return nil, err
		}
		if !utf8.Valid(b) {
			return nil, errCBORInvalid
		}
		return string(b), nil
	case 4: // array
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, errCBORLimit
		}
		arr := make([]any, 0, n)
		for i := uint64(0); i < n; i++ {
			v, err := d.readValue(depth + 1)
			if err != nil {
				return nil, err
			}
			arr = append(arr, v)
		}
		return arr, nil
	case 5: // map
		n, err := d.readArg(ai)
		if err != nil {
			return nil, err
		}
		if n > cborMaxItems {
			return nil, errCBORLimit
		}
		m := make(map[any]any, n)
		for i := uint64(0); i < n; i++ {
			k, err := d.readValue(depth + 1)
			if err != nil {
				return nil, err
			}
			switch k.(type) {
			case int64, uint64, string:
			default:
				return nil, errCBORInvalid
			}
			v, err := d.readValue(depth + 1)
			if err != nil {
				return nil, err
			}
			m[k] = v
		}
		return m, nil
	case 7: // simple values
		switch ai {
		case 20:
			return false, nil
		case 21:
			return true, nil
		case 22:
			return nil, nil
		default:
			return nil, errCBORInvalid
		}
	default:
		return nil, errCBORInvalid
	}
}

func asCBORMap(v any) (map[any]any, bool) {
	m, ok := v.(map[any]any)
	return m, ok
}

func asCBORBytes(v any) ([]byte, bool) {
	b, ok := v.([]byte)
	return b, ok
}

func asCBORString(v any) (string, bool) {
	s, ok := v.(string)
	return s, ok
}

func asCBORBool(v any) (bool, bool) {
	b, ok := v.(bool)
	return b, ok
}

func asCBORInt64(v any) (int64, bool) {
	n, ok := v.(int64)
	return n, ok
}

package fido2

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/binary"
	"io"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestCBORCanonicalRoundTripAndMalformed(t *testing.T) {
	in := []cborMapEntry{
		{key: "bb", val: true},
		{key: "a", val: int64(-7)},
		{key: int64(2), val: []byte{0x01, 0x02}},
		{key: int64(1), val: []string{"FIDO_2_0"}},
	}
	b, err := encodeCBOR(in)
	if err != nil {
		t.Fatalf("encodeCBOR: %v", err)
	}
	got, err := decodeCBOR(b)
	if err != nil {
		t.Fatalf("decodeCBOR: %v", err)
	}
	m, ok := asCBORMap(got)
	if !ok || len(m) != 4 {
		t.Fatalf("decoded map = %#v", got)
	}
	if v, _ := asCBORInt64(m["a"]); v != -7 {
		t.Fatalf("a = %v, want -7", v)
	}
	if v, _ := asCBORBool(m["bb"]); !v {
		t.Fatalf("bb = %v, want true", v)
	}
	// Trailing garbage must fail.
	if _, err := decodeCBOR(append(b, 0x00)); err == nil {
		t.Fatal("trailing bytes accepted")
	}
	// Indefinite-length map must fail.
	if _, err := decodeCBOR([]byte{0xbf, 0xff}); err == nil {
		t.Fatal("indefinite-length cbor accepted")
	}
}

func TestVaultEncryptionAADAndCorruptRefusal(t *testing.T) {
	dir := t.TempDir()
	v, err := LoadOrCreateVault(dir, "dev1")
	if err != nil {
		t.Fatalf("LoadOrCreateVault: %v", err)
	}
	cred := Credential{
		ID:           bytes.Repeat([]byte{0x11}, 32),
		RPID:         "example.com",
		UserID:       []byte("user-1"),
		UserName:     "alice@example.com",
		PrivKeyD:     bytes.Repeat([]byte{0x22}, 32),
		Discoverable: true,
		CreatedAt:    time.Now().UTC(),
	}
	if err := v.Put(cred); err != nil {
		t.Fatalf("Put: %v", err)
	}

	// Reload with same VM name succeeds.
	v2, err := LoadOrCreateVault(dir, "dev1")
	if err != nil {
		t.Fatalf("reload vault: %v", err)
	}
	got, ok := v2.FindByID("example.com", cred.ID)
	if !ok || got.UserName != "alice@example.com" {
		t.Fatalf("FindByID = %+v, %v", got, ok)
	}

	// Different VM name (AAD mismatch) must fail closed.
	if _, err := LoadOrCreateVault(dir, "dev2"); err == nil {
		t.Fatal("AAD mismatch should fail decryption")
	}

	// Corrupt vault file must error and must NOT be overwritten.
	encPath := filepath.Join(dir, vaultFileName)
	orig, err := os.ReadFile(encPath)
	if err != nil {
		t.Fatal(err)
	}
	corrupt := append([]byte(nil), orig...)
	corrupt[len(corrupt)-1] ^= 0xff
	if err := os.WriteFile(encPath, corrupt, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateVault(dir, "dev1"); err == nil {
		t.Fatal("corrupt vault should fail")
	}
	after, _ := os.ReadFile(encPath)
	if !bytes.Equal(after, corrupt) {
		t.Fatal("corrupt vault file was overwritten")
	}

	// Corrupt secret must error and must NOT be rotated.
	secPath := filepath.Join(dir, secretFileName)
	if err := os.WriteFile(secPath, []byte("short"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadOrCreateVault(dir, "dev1"); err == nil {
		t.Fatal("corrupt secret should fail")
	}
	secAfter, _ := os.ReadFile(secPath)
	if string(secAfter) != "short" {
		t.Fatal("corrupt secret was overwritten")
	}
}

func makeCredRequest(t *testing.T, rpID, userName string, userID []byte, rk bool, exclude [][]byte) []byte {
	t.Helper()
	cdh := sha256.Sum256([]byte("client-data-create-" + userName))
	entries := []cborMapEntry{
		{key: int64(1), val: cdh[:]},
		{key: int64(2), val: []cborMapEntry{{key: "id", val: rpID}}},
		{key: int64(3), val: []cborMapEntry{{key: "id", val: userID}, {key: "name", val: userName}}},
		{key: int64(4), val: []any{[]cborMapEntry{{key: "alg", val: int64(-7)}, {key: "type", val: "public-key"}}}},
		{key: int64(6), val: []cborMapEntry{{key: "credProps", val: true}}},
		{key: int64(7), val: []cborMapEntry{{key: "rk", val: rk}, {key: "uv", val: true}}},
	}
	if len(exclude) > 0 {
		ex := make([]any, 0, len(exclude))
		for _, id := range exclude {
			ex = append(ex, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
		}
		entries = append(entries, cborMapEntry{key: int64(5), val: ex})
	}
	b, err := encodeCBOR(entries)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{ctapCmdMakeCredential}, b...)
}

func getAssertionRequest(t *testing.T, rpID string, allow [][]byte) ([]byte, [32]byte) {
	t.Helper()
	cdh := sha256.Sum256([]byte("client-data-get-" + rpID))
	entries := []cborMapEntry{
		{key: int64(1), val: rpID},
		{key: int64(2), val: cdh[:]},
		{key: int64(5), val: []cborMapEntry{{key: "up", val: true}, {key: "uv", val: true}}},
	}
	if len(allow) > 0 {
		al := make([]any, 0, len(allow))
		for _, id := range allow {
			al = append(al, []cborMapEntry{{key: "id", val: id}, {key: "type", val: "public-key"}})
		}
		entries = append(entries, cborMapEntry{key: int64(3), val: al})
	}
	b, err := encodeCBOR(entries)
	if err != nil {
		t.Fatal(err)
	}
	return append([]byte{ctapCmdGetAssertion}, b...), cdh
}

func TestAuthenticatorLifecycle(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	allow := true
	var seen []VerifyRequest
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(_ context.Context, req VerifyRequest) (bool, error) {
			seen = append(seen, req)
			return allow, nil
		},
	}

	// GetInfo advertises FIDO_2_0 with rk/up/uv.
	infoResp := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetInfo})
	if len(infoResp) < 2 || infoResp[0] != ctapOK {
		t.Fatalf("GetInfo status = %x", infoResp)
	}

	// Denied verification returns CTAP2_ERR_OPERATION_DENIED.
	allow = false
	denied := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	if len(denied) != 1 || denied[0] != ctapErrOperationDenied {
		t.Fatalf("denied MakeCredential = %x, want 0x27", denied)
	}

	// Allowed MakeCredential creates two discoverable passkeys.
	allow = true
	resp1 := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	if len(resp1) < 2 || resp1[0] != ctapOK {
		t.Fatalf("MakeCredential 1 failed: %x", resp1)
	}
	m1, err := decodeCBOR(resp1[1:])
	if err != nil {
		t.Fatalf("decode MakeCredential 1: %v", err)
	}
	authData1, _ := asCBORBytes(m1.(map[any]any)[int64(2)])
	credIDLen := int(binary.BigEndian.Uint16(authData1[53:55]))
	credID1 := authData1[55 : 55+credIDLen]

	// excludeList with credID1 returns CTAP2_ERR_CREDENTIAL_EXCLUDED.
	exResp := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, [][]byte{credID1}))
	if len(exResp) != 1 || exResp[0] != ctapErrCredentialExcluded {
		t.Fatalf("excluded MakeCredential = %x, want 0x19", exResp)
	}

	time.Sleep(5 * time.Millisecond)
	resp2 := auth.HandleCBOR(context.Background(), makeCredRequest(t, "example.com", "bob@example.com", []byte("u2"), true, nil))
	if len(resp2) < 2 || resp2[0] != ctapOK {
		t.Fatalf("MakeCredential 2 failed: %x", resp2)
	}

	// Discoverable GetAssertion returns newest first (bob) + numberOfCredentials=2, then GetNextAssertion returns alice.
	getReq, cdh := getAssertionRequest(t, "example.com", nil)
	a1 := auth.HandleCBOR(context.Background(), getReq)
	if len(a1) < 2 || a1[0] != ctapOK {
		t.Fatalf("GetAssertion 1 failed: %x", a1)
	}
	am1 := a1[1:]
	dm1, err := decodeCBOR(am1)
	if err != nil {
		t.Fatal(err)
	}
	map1 := dm1.(map[any]any)
	if n, _ := asCBORInt64(map1[int64(5)]); n != 2 {
		t.Fatalf("numberOfCredentials = %d, want 2", n)
	}
	// Verify ECDSA signature on assertion 1.
	a1Data, _ := asCBORBytes(map1[int64(2)])
	a1Sig, _ := asCBORBytes(map1[int64(3)])
	a1CredID, _ := asCBORBytes(map1[int64(1)].(map[any]any)["id"])
	stored, ok := v.FindByID("example.com", a1CredID)
	if !ok {
		t.Fatal("assertion credential missing from vault")
	}
	if stored.SignCount != 1 {
		t.Fatalf("SignCount = %d, want 1", stored.SignCount)
	}
	priv, err := ecdsa.ParseRawPrivateKey(elliptic.P256(), stored.PrivKeyD)
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	h.Write(a1Data)
	h.Write(cdh[:])
	if !ecdsa.VerifyASN1(&priv.PublicKey, h.Sum(nil), a1Sig) {
		t.Fatal("assertion signature did not verify")
	}

	a2 := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetNextAssertion})
	if len(a2) < 2 || a2[0] != ctapOK {
		t.Fatalf("GetNextAssertion failed: %x", a2)
	}
	// Third GetNextAssertion returns CTAP2_ERR_NOT_ALLOWED.
	a3 := auth.HandleCBOR(context.Background(), []byte{ctapCmdGetNextAssertion})
	if len(a3) != 1 || a3[0] != ctapErrNotAllowed {
		t.Fatalf("exhausted GetNextAssertion = %x, want 0x30", a3)
	}
}

type pipePair struct {
	r *io.PipeReader
	w *io.PipeWriter
}

func (p pipePair) Read(b []byte) (int, error)  { return p.r.Read(b) }
func (p pipePair) Write(b []byte) (int, error) { return p.w.Write(b) }

func writeHIDMessage(t *testing.T, w io.Writer, cid uint32, cmd byte, payload []byte) {
	t.Helper()
	var pkt [hidPacketSize]byte
	binary.BigEndian.PutUint32(pkt[0:4], cid)
	pkt[4] = cmd
	binary.BigEndian.PutUint16(pkt[5:7], uint16(len(payload)))
	n := copy(pkt[7:], payload)
	if _, err := w.Write(pkt[:]); err != nil {
		t.Fatal(err)
	}
	rem := payload[n:]
	var seq byte
	for len(rem) > 0 {
		clear(pkt[:])
		binary.BigEndian.PutUint32(pkt[0:4], cid)
		pkt[4] = seq
		k := copy(pkt[5:], rem)
		if _, err := w.Write(pkt[:]); err != nil {
			t.Fatal(err)
		}
		rem = rem[k:]
		seq++
	}
}

func readHIDMessage(t *testing.T, r io.Reader) (uint32, byte, []byte) {
	t.Helper()
	var pkt [hidPacketSize]byte
	if _, err := io.ReadFull(r, pkt[:]); err != nil {
		t.Fatal(err)
	}
	cid := binary.BigEndian.Uint32(pkt[0:4])
	cmd := pkt[4]
	total := int(binary.BigEndian.Uint16(pkt[5:7]))
	buf := make([]byte, 0, total)
	take := len(pkt) - 7
	if take > total {
		take = total
	}
	buf = append(buf, pkt[7:7+take]...)
	var seq byte
	for len(buf) < total {
		if _, err := io.ReadFull(r, pkt[:]); err != nil {
			t.Fatal(err)
		}
		if pkt[4] != seq {
			t.Fatalf("got seq %d, want %d", pkt[4], seq)
		}
		seq++
		need := total - len(buf)
		k := len(pkt) - 5
		if k > need {
			k = need
		}
		buf = append(buf, pkt[5:5+k]...)
	}
	return cid, cmd, buf
}

func TestServeHIDKeepaliveAndCancel(t *testing.T) {
	v, err := LoadOrCreateVault(t.TempDir(), "dev1")
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{}, 2)
	auth := &Authenticator{
		VM:    "dev1",
		Vault: v,
		Verify: func(ctx context.Context, req VerifyRequest) (bool, error) {
			started <- struct{}{}
			if req.RPID == "cancel.example.com" {
				<-ctx.Done()
				return false, ctx.Err()
			}
			select {
			case <-time.After(450 * time.Millisecond):
				return true, nil
			case <-ctx.Done():
				return false, ctx.Err()
			}
		},
	}

	c2sR, c2sW := io.Pipe()
	s2cR, s2cW := io.Pipe()
	ctx, cancel := context.WithCancel(context.Background())
	defer func() {
		cancel()
		c2sW.Close()
		s2cR.Close()
	}()
	go func() {
		_ = ServeHID(ctx, pipePair{r: c2sR, w: s2cW}, auth)
	}()

	// CTAPHID_INIT
	nonce := []byte{1, 2, 3, 4, 5, 6, 7, 8}
	writeHIDMessage(t, c2sW, hidBroadcastCID, hidCmdInit, nonce)
	_, cmd, resp := readHIDMessage(t, s2cR)
	if cmd != hidCmdInit || len(resp) != 17 || !bytes.Equal(resp[0:8], nonce) {
		t.Fatalf("INIT resp = cmd %x len %d", cmd, len(resp))
	}
	cid := binary.BigEndian.Uint32(resp[8:12])

	// Multi-packet MakeCredential with slow verifier emits KEEPALIVE before CBOR response.
	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, makeCredRequest(t, "example.com", "alice@example.com", []byte("u1"), true, nil))
	<-started
	keepalives := 0
	for {
		_, c, payload := readHIDMessage(t, s2cR)
		if c == hidCmdKeepalive {
			keepalives++
			continue
		}
		if c != hidCmdCBOR || len(payload) < 2 || payload[0] != ctapOK {
			t.Fatalf("CBOR resp = cmd %x payload %x", c, payload)
		}
		break
	}
	if keepalives == 0 {
		t.Fatal("expected at least one CTAPHID_KEEPALIVE packet while waiting on verifier")
	}

	// CTAPHID_CANCEL aborts an in-flight prompt.
	writeHIDMessage(t, c2sW, cid, hidCmdCBOR, makeCredRequest(t, "cancel.example.com", "bob@example.com", []byte("u2"), true, nil))
	<-started
	writeHIDMessage(t, c2sW, cid, hidCmdCancel, nil)
	for {
		_, c, payload := readHIDMessage(t, s2cR)
		if c == hidCmdKeepalive {
			continue
		}
		if c != hidCmdCBOR || len(payload) != 1 || payload[0] != ctapErrKeepaliveCancel {
			t.Fatalf("canceled CBOR resp = cmd %x payload %x, want 0x2d", c, payload)
		}
		break
	}
}

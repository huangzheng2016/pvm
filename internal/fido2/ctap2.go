package fido2

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"sync"
	"time"
)

// CTAP2 command bytes.
const (
	ctapCmdMakeCredential    = 0x01
	ctapCmdGetAssertion      = 0x02
	ctapCmdGetInfo           = 0x04
	ctapCmdGetNextAssertion  = 0x08
)

// CTAP2 status codes.
const (
	ctapOK                         = 0x00
	ctapErrInvalidCommand          = 0x01
	ctapErrInvalidParameter        = 0x02
	ctapErrInvalidCBOR             = 0x12
	ctapErrMissingParameter        = 0x14
	ctapErrCredentialExcluded      = 0x19
	ctapErrUnsupportedAlgorithm    = 0x26
	ctapErrOperationDenied         = 0x27
	ctapErrUnsupportedOption       = 0x2B
	ctapErrInvalidOption           = 0x2C
	ctapErrKeepaliveCancel         = 0x2D
	ctapErrNoCredentials           = 0x2E
	ctapErrNotAllowed              = 0x30
	ctapErrPINNotSet               = 0x35
)

const (
	authFlagUP = 0x01
	authFlagUV = 0x04
	authFlagAT = 0x40
	authFlagED = 0x80

	coseAlgES256 = -7
	maxCTAPMsg   = 2048
)

// AAGUID identifies PVM's virtual per-VM passkey authenticator.
var AAGUID = func() []byte {
	sum := sha256.Sum256([]byte("pvm-virtual-passkey-aaguid-v1"))
	return sum[:16]
}()

// VerifyRequest describes a passkey operation requiring host user verification.
type VerifyRequest struct {
	VM      string
	Action  string // "create" or "sign"
	RPID    string
	Account string
}

// UserVerifier asks the host user (e.g. Windows Hello, Touch ID, or dialog)
// to authorize a passkey operation. Returning (false, nil) or any error denies.
type UserVerifier func(ctx context.Context, req VerifyRequest) (bool, error)

type pendingAssertion struct {
	payload []byte
}

// Authenticator implements CTAP 2.0 over a per-VM encrypted Vault.
type Authenticator struct {
	VM     string
	Vault  *Vault
	Verify UserVerifier

	mu           sync.Mutex
	nextQueue    []pendingAssertion
	nextDeadline time.Time
}

// HandleCBOR executes one CTAP2 CBOR command and returns the status byte
// followed by any CBOR-encoded response body.
func (a *Authenticator) HandleCBOR(ctx context.Context, msg []byte) []byte {
	if len(msg) == 0 {
		return []byte{ctapErrInvalidCommand}
	}
	cmd := msg[0]
	params := msg[1:]
	switch cmd {
	case ctapCmdGetInfo:
		return a.handleGetInfo()
	case ctapCmdMakeCredential:
		a.clearNextAssertions()
		return a.handleMakeCredential(ctx, params)
	case ctapCmdGetAssertion:
		a.clearNextAssertions()
		return a.handleGetAssertion(ctx, params)
	case ctapCmdGetNextAssertion:
		return a.handleGetNextAssertion()
	default:
		return []byte{ctapErrInvalidCommand}
	}
}

func (a *Authenticator) clearNextAssertions() {
	a.mu.Lock()
	a.nextQueue = nil
	a.nextDeadline = time.Time{}
	a.mu.Unlock()
}

func (a *Authenticator) handleGetInfo() []byte {
	body, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: []string{"FIDO_2_0"}},
		{key: int64(2), val: []string{"credProps"}},
		{key: int64(3), val: AAGUID},
		{key: int64(4), val: []cborMapEntry{
			{key: "plat", val: false},
			{key: "rk", val: true},
			{key: "up", val: true},
			{key: "uv", val: true},
		}},
		{key: int64(5), val: int64(maxCTAPMsg)},
	})
	if err != nil {
		return []byte{ctapErrInvalidCBOR}
	}
	return append([]byte{ctapOK}, body...)
}

func (a *Authenticator) verifyUser(ctx context.Context, req VerifyRequest) byte {
	if a.Verify == nil {
		return ctapErrOperationDenied
	}
	ok, err := a.Verify(ctx, req)
	if ctx.Err() != nil {
		return ctapErrKeepaliveCancel
	}
	if err != nil || !ok {
		return ctapErrOperationDenied
	}
	return ctapOK
}

func (a *Authenticator) handleMakeCredential(ctx context.Context, params []byte) []byte {
	raw, err := decodeCBOR(params)
	if err != nil {
		return []byte{ctapErrInvalidCBOR}
	}
	m, ok := asCBORMap(raw)
	if !ok {
		return []byte{ctapErrInvalidCBOR}
	}
	clientDataHash, ok := asCBORBytes(m[int64(1)])
	if !ok || len(clientDataHash) != 32 {
		return []byte{ctapErrMissingParameter}
	}
	rpMap, ok := asCBORMap(m[int64(2)])
	if !ok {
		return []byte{ctapErrMissingParameter}
	}
	rpID, ok := asCBORString(rpMap["id"])
	if !ok || rpID == "" {
		return []byte{ctapErrMissingParameter}
	}
	userMap, ok := asCBORMap(m[int64(3)])
	if !ok {
		return []byte{ctapErrMissingParameter}
	}
	userID, ok := asCBORBytes(userMap["id"])
	if !ok || len(userID) == 0 || len(userID) > 64 {
		return []byte{ctapErrInvalidParameter}
	}
	userName, _ := asCBORString(userMap["name"])
	displayName, _ := asCBORString(userMap["displayName"])

	// Require ES256 (-7) in pubKeyCredParams.
	algList, ok := m[int64(4)].([]any)
	if !ok || len(algList) == 0 {
		return []byte{ctapErrMissingParameter}
	}
	es256OK := false
	for _, item := range algList {
		pm, ok := asCBORMap(item)
		if !ok {
			continue
		}
		typ, _ := asCBORString(pm["type"])
		alg, ok := asCBORInt64(pm["alg"])
		if typ == "public-key" && ok && alg == coseAlgES256 {
			es256OK = true
			break
		}
	}
	if !es256OK {
		return []byte{ctapErrUnsupportedAlgorithm}
	}

	// Reject pinAuth since clientPin is not configured.
	if _, hasPinAuth := m[int64(8)]; hasPinAuth {
		return []byte{ctapErrPINNotSet}
	}

	// Parse options (param 7).
	rk := false
	if optVal, exists := m[int64(7)]; exists {
		optMap, ok := asCBORMap(optVal)
		if !ok {
			return []byte{ctapErrInvalidCBOR}
		}
		for k, v := range optMap {
			ks, ok := asCBORString(k)
			vb, bok := asCBORBool(v)
			if !ok || !bok {
				return []byte{ctapErrInvalidOption}
			}
			switch ks {
			case "rk":
				rk = vb
			case "uv":
				// Built-in host user verification is always performed.
			case "up":
				// CTAP2 forbids "up" in MakeCredential options.
				return []byte{ctapErrInvalidOption}
			default:
				return []byte{ctapErrUnsupportedOption}
			}
		}
	}

	// Parse extensions (param 6).
	wantCredProps := false
	if extVal, exists := m[int64(6)]; exists {
		if extMap, ok := asCBORMap(extVal); ok {
			if cp, ok := asCBORBool(extMap["credProps"]); ok && cp {
				wantCredProps = true
			}
		}
	}

	// Parse excludeList (param 5) before prompting, but check membership AFTER
	// user verification so guests cannot silently probe credential existence.
	var excludeIDs [][]byte
	if exVal, exists := m[int64(5)]; exists {
		exList, ok := exVal.([]any)
		if !ok {
			return []byte{ctapErrInvalidParameter}
		}
		for _, item := range exList {
			em, ok := asCBORMap(item)
			if !ok {
				continue
			}
			if id, ok := asCBORBytes(em["id"]); ok && len(id) > 0 {
				excludeIDs = append(excludeIDs, id)
			}
		}
	}

	account := userName
	if account == "" {
		account = displayName
	}
	if account == "" {
		n := len(userID)
		if n > 8 {
			n = 8
		}
		account = hex.EncodeToString(userID[:n])
	}
	if status := a.verifyUser(ctx, VerifyRequest{
		VM:      a.VM,
		Action:  "create",
		RPID:    rpID,
		Account: account,
	}); status != ctapOK {
		return []byte{status}
	}

	for _, id := range excludeIDs {
		if _, found := a.Vault.FindByID(rpID, id); found {
			return []byte{ctapErrCredentialExcluded}
		}
	}

	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return []byte{ctapErrOperationDenied}
	}
	privD, err := priv.Bytes()
	if err != nil {
		return []byte{ctapErrOperationDenied}
	}
	pubUncompressed, err := priv.PublicKey.Bytes()
	if err != nil || len(pubUncompressed) != 65 || pubUncompressed[0] != 0x04 {
		return []byte{ctapErrOperationDenied}
	}
	pubX := pubUncompressed[1:33]
	pubY := pubUncompressed[33:65]

	credID := make([]byte, 32)
	if _, err := rand.Read(credID); err != nil {
		return []byte{ctapErrOperationDenied}
	}

	coseKey, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: int64(2)},    // kty: EC2
		{key: int64(3), val: int64(-7)},   // alg: ES256
		{key: int64(-1), val: int64(1)},   // crv: P-256
		{key: int64(-2), val: pubX},       // x
		{key: int64(-3), val: pubY},       // y
	})
	if err != nil {
		return []byte{ctapErrOperationDenied}
	}

	var extBytes []byte
	flags := byte(authFlagUP | authFlagUV | authFlagAT)
	if wantCredProps {
		flags |= authFlagED
		extBytes, err = encodeCBOR([]cborMapEntry{
			{key: "credProps", val: []cborMapEntry{
				{key: "rk", val: rk},
			}},
		})
		if err != nil {
			return []byte{ctapErrOperationDenied}
		}
	}

	rpHash := sha256.Sum256([]byte(rpID))
	authData := make([]byte, 0, 37+16+2+len(credID)+len(coseKey)+len(extBytes))
	authData = append(authData, rpHash[:]...)
	authData = append(authData, flags)
	authData = binary.BigEndian.AppendUint32(authData, 0)
	authData = append(authData, AAGUID...)
	authData = binary.BigEndian.AppendUint16(authData, uint16(len(credID)))
	authData = append(authData, credID...)
	authData = append(authData, coseKey...)
	authData = append(authData, extBytes...)

	sig, err := signAuthData(priv, authData, clientDataHash)
	if err != nil {
		return []byte{ctapErrOperationDenied}
	}

	cred := Credential{
		ID:           credID,
		RPID:         rpID,
		UserID:       userID,
		UserName:     userName,
		DisplayName:  displayName,
		PrivKeyD:     privD,
		Discoverable: rk,
		SignCount:    0,
		CreatedAt:    time.Now().UTC(),
	}
	if err := a.Vault.Put(cred); err != nil {
		return []byte{ctapErrOperationDenied}
	}

	body, err := encodeCBOR([]cborMapEntry{
		{key: int64(1), val: "packed"},
		{key: int64(2), val: authData},
		{key: int64(3), val: []cborMapEntry{
			{key: "alg", val: int64(coseAlgES256)},
			{key: "sig", val: sig},
		}},
	})
	if err != nil {
		return []byte{ctapErrOperationDenied}
	}
	return append([]byte{ctapOK}, body...)
}

func (a *Authenticator) handleGetAssertion(ctx context.Context, params []byte) []byte {
	raw, err := decodeCBOR(params)
	if err != nil {
		return []byte{ctapErrInvalidCBOR}
	}
	m, ok := asCBORMap(raw)
	if !ok {
		return []byte{ctapErrInvalidCBOR}
	}
	rpID, ok := asCBORString(m[int64(1)])
	if !ok || rpID == "" {
		return []byte{ctapErrMissingParameter}
	}
	clientDataHash, ok := asCBORBytes(m[int64(2)])
	if !ok || len(clientDataHash) != 32 {
		return []byte{ctapErrMissingParameter}
	}
	if _, hasPinAuth := m[int64(6)]; hasPinAuth {
		return []byte{ctapErrPINNotSet}
	}

	up := true
	uv := false
	if optVal, exists := m[int64(5)]; exists {
		optMap, ok := asCBORMap(optVal)
		if !ok {
			return []byte{ctapErrInvalidCBOR}
		}
		for k, v := range optMap {
			ks, ok := asCBORString(k)
			vb, bok := asCBORBool(v)
			if !ok || !bok {
				return []byte{ctapErrInvalidOption}
			}
			switch ks {
			case "up":
				up = vb
			case "uv":
				uv = vb
			case "rk":
				return []byte{ctapErrInvalidOption}
			default:
				return []byte{ctapErrUnsupportedOption}
			}
		}
	}

	var allowList [][]byte
	if alVal, exists := m[int64(3)]; exists {
		al, ok := alVal.([]any)
		if !ok {
			return []byte{ctapErrInvalidParameter}
		}
		for _, item := range al {
			am, ok := asCBORMap(item)
			if !ok {
				continue
			}
			if id, ok := asCBORBytes(am["id"]); ok && len(id) > 0 {
				allowList = append(allowList, id)
			}
		}
	}

	var matches []Credential
	if len(allowList) > 0 {
		for _, id := range allowList {
			if c, found := a.Vault.FindByID(rpID, id); found {
				matches = append(matches, c)
			}
		}
	} else {
		matches = a.Vault.DiscoverableByRPID(rpID)
	}

	// Never produce a signature or leak discoverable RP IDs on silent (up=false)
	// pre-flight requests.
	if !up {
		if uv {
			return []byte{ctapErrUnsupportedOption}
		}
		if len(allowList) == 0 || len(matches) == 0 {
			return []byte{ctapErrNoCredentials}
		}
		return []byte{ctapErrOperationDenied}
	}

	account := ""
	if len(matches) == 1 {
		account = matches[0].AccountLabel()
	} else if len(matches) > 1 {
		account = matches[0].AccountLabel()
		if account == "" {
			account = fmt.Sprintf("%d accounts", len(matches))
		} else {
			account = fmt.Sprintf("%s (+%d more)", account, len(matches)-1)
		}
	}

	// Prompt host user even when no credentials match so a guest cannot
	// silently enumerate which relying parties exist in the VM's vault.
	if status := a.verifyUser(ctx, VerifyRequest{
		VM:      a.VM,
		Action:  "sign",
		RPID:    rpID,
		Account: account,
	}); status != ctapOK {
		return []byte{status}
	}

	if len(matches) == 0 {
		return []byte{ctapErrNoCredentials}
	}

	includeUser := len(allowList) == 0 || len(matches) > 1
	rpHash := sha256.Sum256([]byte(rpID))
	encoded := make([][]byte, 0, len(matches))
	for i, cred := range matches {
		priv, err := cred.PrivateKey()
		if err != nil {
			return []byte{ctapErrOperationDenied}
		}
		signCount, err := a.Vault.IncrementSignCount(cred.ID)
		if err != nil {
			return []byte{ctapErrOperationDenied}
		}
		authData := make([]byte, 0, 37)
		authData = append(authData, rpHash[:]...)
		authData = append(authData, authFlagUP|authFlagUV)
		authData = binary.BigEndian.AppendUint32(authData, signCount)

		sig, err := signAuthData(priv, authData, clientDataHash)
		if err != nil {
			return []byte{ctapErrOperationDenied}
		}
		entries := []cborMapEntry{
			{key: int64(1), val: []cborMapEntry{
				{key: "id", val: cred.ID},
				{key: "type", val: "public-key"},
			}},
			{key: int64(2), val: authData},
			{key: int64(3), val: sig},
		}
		if includeUser {
			userEntries := []cborMapEntry{
				{key: "id", val: cred.UserID},
			}
			if cred.UserName != "" {
				userEntries = append(userEntries, cborMapEntry{key: "name", val: cred.UserName})
			}
			if cred.DisplayName != "" {
				userEntries = append(userEntries, cborMapEntry{key: "displayName", val: cred.DisplayName})
			}
			entries = append(entries, cborMapEntry{key: int64(4), val: userEntries})
		}
		if i == 0 && len(matches) > 1 {
			entries = append(entries, cborMapEntry{key: int64(5), val: int64(len(matches))})
		}
		body, err := encodeCBOR(entries)
		if err != nil {
			return []byte{ctapErrOperationDenied}
		}
		encoded = append(encoded, append([]byte{ctapOK}, body...))
	}

	if len(encoded) > 1 {
		a.mu.Lock()
		a.nextQueue = make([]pendingAssertion, 0, len(encoded)-1)
		for _, p := range encoded[1:] {
			a.nextQueue = append(a.nextQueue, pendingAssertion{payload: p})
		}
		a.nextDeadline = time.Now().Add(30 * time.Second)
		a.mu.Unlock()
	}
	return encoded[0]
}

func (a *Authenticator) handleGetNextAssertion() []byte {
	a.mu.Lock()
	defer a.mu.Unlock()
	if len(a.nextQueue) == 0 || time.Now().After(a.nextDeadline) {
		a.nextQueue = nil
		a.nextDeadline = time.Time{}
		return []byte{ctapErrNotAllowed}
	}
	next := a.nextQueue[0]
	a.nextQueue = a.nextQueue[1:]
	if len(a.nextQueue) == 0 {
		a.nextDeadline = time.Time{}
	}
	return next.payload
}

func signAuthData(priv *ecdsa.PrivateKey, authData, clientDataHash []byte) ([]byte, error) {
	h := sha256.New()
	h.Write(authData)
	h.Write(clientDataHash)
	digest := h.Sum(nil)
	return ecdsa.SignASN1(rand.Reader, priv, digest)
}

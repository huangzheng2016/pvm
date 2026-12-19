package fido2

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
)

const (
	vaultFileName  = "passkeys.enc"
	secretFileName = "passkeys.secret"
	vaultMagic     = "PVMPK1"
)

// Credential is one FIDO2/WebAuthn passkey stored in a VM's encrypted vault.
type Credential struct {
	ID           []byte    `json:"id"`
	RPID         string    `json:"rp_id"`
	UserID       []byte    `json:"user_id"`
	UserName     string    `json:"user_name,omitempty"`
	DisplayName  string    `json:"display_name,omitempty"`
	PrivKeyD     []byte    `json:"priv_key_d"`
	Discoverable bool      `json:"discoverable"`
	SignCount    uint32    `json:"sign_count"`
	CreatedAt    time.Time `json:"created_at"`
}

// PrivateKey reconstructs the P-256 private key for signing.
func (c Credential) PrivateKey() (*ecdsa.PrivateKey, error) {
	return ecdsa.ParseRawPrivateKey(elliptic.P256(), c.PrivKeyD)
}

// AccountLabel returns the human-readable account label for host verification prompts.
func (c Credential) AccountLabel() string {
	if c.UserName != "" {
		return c.UserName
	}
	if c.DisplayName != "" {
		return c.DisplayName
	}
	if len(c.UserID) > 0 {
		n := len(c.UserID)
		if n > 8 {
			n = 8
		}
		return hex.EncodeToString(c.UserID[:n])
	}
	return ""
}

type vaultPayload struct {
	Version     int          `json:"version"`
	Credentials []Credential `json:"credentials"`
}

// Vault stores one VM's passkeys encrypted at rest with AES-256-GCM.
// Corrupt keys or vaults return an explicit error and are never silently replaced.
type Vault struct {
	mu     sync.Mutex
	vmName string
	path   string
	key    []byte
	creds  []Credential
}

// LoadOrCreateVault opens a VM's passkey vault under appDir, creating the
// secret file on first use. A damaged secret or ciphertext is always an error.
func LoadOrCreateVault(appDir, vmName string) (*Vault, error) {
	if vmName == "" {
		return nil, errors.New("empty vm name for passkey vault")
	}
	key, err := loadOrCreateSecret(appDir)
	if err != nil {
		return nil, err
	}
	v := &Vault{
		vmName: vmName,
		path:   filepath.Join(appDir, vaultFileName),
		key:    key,
	}
	raw, err := os.ReadFile(v.path)
	if errors.Is(err, os.ErrNotExist) {
		return v, nil
	}
	if err != nil {
		return nil, fmt.Errorf("read passkey vault %s: %w", v.path, err)
	}
	plain, err := decryptVault(key, vmName, raw)
	if err != nil {
		return nil, fmt.Errorf("decrypt passkey vault %s: %w", v.path, err)
	}
	var payload vaultPayload
	if err := json.Unmarshal(plain, &payload); err != nil {
		return nil, fmt.Errorf("decode passkey vault %s: %w", v.path, err)
	}
	v.creds = payload.Credentials
	return v, nil
}

func loadOrCreateSecret(appDir string) ([]byte, error) {
	p := filepath.Join(appDir, secretFileName)
	raw, err := os.ReadFile(p)
	if err == nil {
		s := strings.TrimSpace(string(raw))
		if len(s) != 64 {
			return nil, fmt.Errorf("invalid passkey secret in %s; restore it or move it away and retry", p)
		}
		key, decErr := hex.DecodeString(s)
		if decErr != nil || len(key) != 32 {
			return nil, fmt.Errorf("invalid passkey secret in %s; restore it or move it away and retry", p)
		}
		return key, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	if err := os.MkdirAll(appDir, 0o700); err != nil {
		return nil, err
	}
	key := make([]byte, 32)
	if _, err := rand.Read(key); err != nil {
		return nil, err
	}
	if err := fsutil.AtomicWrite(p, []byte(hex.EncodeToString(key)), 0o600); err != nil {
		return nil, err
	}
	return key, nil
}

func vaultAAD(vmName string) []byte {
	return []byte("pvm-passkeys-v1:" + vmName)
}

func encryptVault(key []byte, vmName string, plain []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, err
	}
	sealed := gcm.Seal(nil, nonce, plain, vaultAAD(vmName))
	out := make([]byte, 0, len(vaultMagic)+len(nonce)+len(sealed))
	out = append(out, vaultMagic...)
	out = append(out, nonce...)
	out = append(out, sealed...)
	return out, nil
}

func decryptVault(key []byte, vmName string, data []byte) ([]byte, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	minLen := len(vaultMagic) + gcm.NonceSize() + gcm.Overhead()
	if len(data) < minLen || string(data[:len(vaultMagic)]) != vaultMagic {
		return nil, errors.New("corrupt vault header")
	}
	nonceStart := len(vaultMagic)
	nonceEnd := nonceStart + gcm.NonceSize()
	return gcm.Open(nil, data[nonceStart:nonceEnd], data[nonceEnd:], vaultAAD(vmName))
}

func (v *Vault) saveLocked() error {
	plain, err := json.Marshal(vaultPayload{
		Version:     1,
		Credentials: v.creds,
	})
	if err != nil {
		return err
	}
	enc, err := encryptVault(v.key, v.vmName, plain)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(v.path), 0o700); err != nil {
		return err
	}
	return fsutil.AtomicWrite(v.path, enc, 0o600)
}

func cloneCredential(c Credential) Credential {
	c.ID = append([]byte(nil), c.ID...)
	c.UserID = append([]byte(nil), c.UserID...)
	c.PrivKeyD = append([]byte(nil), c.PrivKeyD...)
	return c
}

// DiscoverableByRPID returns discoverable credentials for rpID sorted newest first.
func (v *Vault) DiscoverableByRPID(rpID string) []Credential {
	v.mu.Lock()
	defer v.mu.Unlock()
	var out []Credential
	for _, c := range v.creds {
		if c.RPID == rpID && c.Discoverable {
			out = append(out, cloneCredential(c))
		}
	}
	sort.Slice(out, func(i, j int) bool {
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out
}

// FindByID looks up a credential for rpID by its credential ID.
func (v *Vault) FindByID(rpID string, credID []byte) (Credential, bool) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for _, c := range v.creds {
		if c.RPID == rpID && bytes.Equal(c.ID, credID) {
			return cloneCredential(c), true
		}
	}
	return Credential{}, false
}

// Put stores cred in the vault and persists atomically. For discoverable
// credentials, an existing credential for the same (RPID, UserID) is replaced
// per the CTAP2 resident-key specification.
func (v *Vault) Put(cred Credential) error {
	v.mu.Lock()
	defer v.mu.Unlock()
	prev := append([]Credential(nil), v.creds...)
	if cred.Discoverable {
		kept := v.creds[:0]
		for _, c := range v.creds {
			if c.Discoverable && c.RPID == cred.RPID && bytes.Equal(c.UserID, cred.UserID) {
				continue
			}
			kept = append(kept, c)
		}
		v.creds = kept
	}
	v.creds = append(v.creds, cloneCredential(cred))
	if err := v.saveLocked(); err != nil {
		v.creds = prev
		return err
	}
	return nil
}

// IncrementSignCount increments and persists the credential's signature counter.
func (v *Vault) IncrementSignCount(credID []byte) (uint32, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	for i := range v.creds {
		if bytes.Equal(v.creds[i].ID, credID) {
			v.creds[i].SignCount++
			if err := v.saveLocked(); err != nil {
				v.creds[i].SignCount--
				return 0, err
			}
			return v.creds[i].SignCount, nil
		}
	}
	return 0, errors.New("credential not found")
}

package apps

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/sha512"
	"encoding/base64"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"fmt"
	"slices"
	"strings"

	"golang.org/x/crypto/ssh"
)

const (
	// NamespaceIndex domain-separates remote source index.json signatures.
	NamespaceIndex = "pvm-app-index@v1"
	// NamespacePackage domain-separates standalone .pvmapp archive signatures.
	NamespacePackage = "pvm-app-package@v1"

	// DefaultKeyType matches OpenSSH -current's default key type (ECDSA NIST P-384).
	DefaultKeyType = "ecdsa-sha2-nistp384"

	sshsigMagic   = "SSHSIG"
	sshsigVersion = uint32(1)
	sshsigHeader  = "-----BEGIN SSH SIGNATURE-----"
	sshsigFooter  = "-----END SSH SIGNATURE-----"
)

// AllowedKeyTypes are the public-key algorithms accepted by the SSHSIG verifier.
// Legacy ssh-rsa and ssh-dss keys are rejected.
var AllowedKeyTypes = []string{
	ssh.KeyAlgoECDSA384,
	ssh.KeyAlgoECDSA521,
	ssh.KeyAlgoED25519,
}

// GenerateSigningKey creates a new ECDSA NIST P-384 OpenSSH signing keypair.
func GenerateSigningKey(comment string) (privPEM, pubAuthorized []byte, fingerprint string, err error) {
	priv, err := ecdsa.GenerateKey(elliptic.P384(), rand.Reader)
	if err != nil {
		return nil, nil, "", fmt.Errorf("generate P-384 key: %w", err)
	}
	block, err := ssh.MarshalPrivateKey(priv, comment)
	if err != nil {
		return nil, nil, "", fmt.Errorf("marshal openssh private key: %w", err)
	}
	privPEM = pem.EncodeToMemory(block)
	pub, err := ssh.NewPublicKey(&priv.PublicKey)
	if err != nil {
		return nil, nil, "", fmt.Errorf("derive ssh public key: %w", err)
	}
	pubLine := strings.TrimSpace(string(ssh.MarshalAuthorizedKey(pub)))
	if strings.TrimSpace(comment) != "" {
		pubLine += " " + strings.TrimSpace(comment)
	}
	return privPEM, []byte(pubLine + "\n"), ssh.FingerprintSHA256(pub), nil
}

// ParseTrustedPublicKey parses an OpenSSH authorized_keys public key and
// verifies its algorithm is in AllowedKeyTypes.
func ParseTrustedPublicKey(pub []byte) (ssh.PublicKey, string, error) {
	key, _, _, _, err := ssh.ParseAuthorizedKey(bytes.TrimSpace(pub))
	if err != nil {
		return nil, "", fmt.Errorf("parse ssh public key: %w", err)
	}
	if !slices.Contains(AllowedKeyTypes, key.Type()) {
		return nil, "", fmt.Errorf("unsupported signing key type %q (allowed: %s)", key.Type(), strings.Join(AllowedKeyTypes, ", "))
	}
	return key, ssh.FingerprintSHA256(key), nil
}

// SignSSHSIG produces an OpenSSH PROTOCOL.sshsig armored signature over msg
// in namespace using SHA-512 message hashing.
func SignSSHSIG(privPEM []byte, namespace string, msg []byte) ([]byte, error) {
	if strings.TrimSpace(namespace) == "" {
		return nil, errors.New("sshsig namespace must not be empty")
	}
	signer, err := ssh.ParsePrivateKey(privPEM)
	if err != nil {
		return nil, fmt.Errorf("parse signing private key: %w", err)
	}
	pub := signer.PublicKey()
	if !slices.Contains(AllowedKeyTypes, pub.Type()) {
		return nil, fmt.Errorf("unsupported signing key type %q (allowed: %s)", pub.Type(), strings.Join(AllowedKeyTypes, ", "))
	}
	digest := sha512.Sum512(msg)
	signedData := buildSSHSIGSignedData(namespace, "sha512", digest[:])
	sig, err := signer.Sign(rand.Reader, signedData)
	if err != nil {
		return nil, fmt.Errorf("sign sshsig payload: %w", err)
	}
	blob := marshalSSHSIGBlob(pub.Marshal(), namespace, "sha512", ssh.Marshal(sig))
	return armorSSHSIG(blob), nil
}

// VerifySSHSIG verifies an OpenSSH PROTOCOL.sshsig armored signature over msg
// against trustedPubKey in expectedNamespace.
func VerifySSHSIG(trustedPubKey []byte, expectedNamespace string, msg, sigArmor []byte) error {
	if strings.TrimSpace(expectedNamespace) == "" {
		return errors.New("sshsig namespace must not be empty")
	}
	pub, _, err := ParseTrustedPublicKey(trustedPubKey)
	if err != nil {
		return err
	}
	blob, err := dearmorSSHSIG(sigArmor)
	if err != nil {
		return err
	}
	blobPub, ns, hashAlg, sigWire, err := unmarshalSSHSIGBlob(blob)
	if err != nil {
		return err
	}
	if !bytes.Equal(blobPub, pub.Marshal()) {
		return errors.New("sshsig public key does not match trusted key")
	}
	if ns != expectedNamespace {
		return fmt.Errorf("sshsig namespace mismatch: got %q, want %q", ns, expectedNamespace)
	}
	var digest []byte
	switch hashAlg {
	case "sha512":
		h := sha512.Sum512(msg)
		digest = h[:]
	case "sha256":
		h := sha256.Sum256(msg)
		digest = h[:]
	default:
		return fmt.Errorf("unsupported sshsig hash algorithm %q", hashAlg)
	}
	var sig ssh.Signature
	if err := ssh.Unmarshal(sigWire, &sig); err != nil {
		return fmt.Errorf("unmarshal sshsig signature: %w", err)
	}
	if !slices.Contains(AllowedKeyTypes, sig.Format) {
		return fmt.Errorf("unsupported sshsig signature format %q", sig.Format)
	}
	signedData := buildSSHSIGSignedData(ns, hashAlg, digest)
	if err := pub.Verify(signedData, &sig); err != nil {
		return fmt.Errorf("sshsig verification failed: %w", err)
	}
	return nil
}

func buildSSHSIGSignedData(namespace, hashAlg string, digest []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString(sshsigMagic)
	writeSSHString(&buf, []byte(namespace))
	writeSSHString(&buf, nil) // reserved
	writeSSHString(&buf, []byte(hashAlg))
	writeSSHString(&buf, digest)
	return buf.Bytes()
}

func marshalSSHSIGBlob(pubKeyBlob []byte, namespace, hashAlg string, sigBlob []byte) []byte {
	var buf bytes.Buffer
	buf.WriteString(sshsigMagic)
	_ = binary.Write(&buf, binary.BigEndian, sshsigVersion)
	writeSSHString(&buf, pubKeyBlob)
	writeSSHString(&buf, []byte(namespace))
	writeSSHString(&buf, nil) // reserved
	writeSSHString(&buf, []byte(hashAlg))
	writeSSHString(&buf, sigBlob)
	return buf.Bytes()
}

func unmarshalSSHSIGBlob(blob []byte) (pubKey []byte, namespace, hashAlg string, sigWire []byte, err error) {
	if len(blob) < len(sshsigMagic)+4 {
		return nil, "", "", nil, errors.New("sshsig blob too short")
	}
	if string(blob[:len(sshsigMagic)]) != sshsigMagic {
		return nil, "", "", nil, errors.New("invalid sshsig magic")
	}
	rest := blob[len(sshsigMagic):]
	ver := binary.BigEndian.Uint32(rest[:4])
	if ver != sshsigVersion {
		return nil, "", "", nil, fmt.Errorf("unsupported sshsig version %d", ver)
	}
	rest = rest[4:]
	pubBytes, rest, err := readSSHString(rest)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("sshsig publickey: %w", err)
	}
	nsBytes, rest, err := readSSHString(rest)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("sshsig namespace: %w", err)
	}
	_, rest, err = readSSHString(rest) // reserved
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("sshsig reserved: %w", err)
	}
	hashBytes, rest, err := readSSHString(rest)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("sshsig hash_algorithm: %w", err)
	}
	sigBytes, rest, err := readSSHString(rest)
	if err != nil {
		return nil, "", "", nil, fmt.Errorf("sshsig signature: %w", err)
	}
	if len(rest) != 0 {
		return nil, "", "", nil, errors.New("trailing bytes in sshsig blob")
	}
	return pubBytes, string(nsBytes), string(hashBytes), sigBytes, nil
}

func writeSSHString(buf *bytes.Buffer, b []byte) {
	_ = binary.Write(buf, binary.BigEndian, uint32(len(b)))
	buf.Write(b)
}

func readSSHString(in []byte) ([]byte, []byte, error) {
	if len(in) < 4 {
		return nil, nil, errors.New("truncated length")
	}
	n := binary.BigEndian.Uint32(in[:4])
	in = in[4:]
	if uint64(n) > uint64(len(in)) {
		return nil, nil, errors.New("truncated value")
	}
	return in[:n], in[n:], nil
}

func armorSSHSIG(blob []byte) []byte {
	enc := base64.StdEncoding.EncodeToString(blob)
	var b strings.Builder
	b.WriteString(sshsigHeader + "\n")
	for len(enc) > 70 {
		b.WriteString(enc[:70] + "\n")
		enc = enc[70:]
	}
	if len(enc) > 0 {
		b.WriteString(enc + "\n")
	}
	b.WriteString(sshsigFooter + "\n")
	return []byte(b.String())
}

func dearmorSSHSIG(armor []byte) ([]byte, error) {
	block, _ := pem.Decode(bytes.TrimSpace(armor))
	if block == nil || block.Type != "SSH SIGNATURE" {
		return nil, errors.New("invalid SSH SIGNATURE armor")
	}
	return block.Bytes, nil
}

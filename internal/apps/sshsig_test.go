package apps

import (
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"encoding/pem"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"golang.org/x/crypto/ssh"
)

func TestSSHSIGRoundTripAndRejections(t *testing.T) {
	priv, pub, fp, err := GenerateSigningKey("test@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(pub), DefaultKeyType+" ") || !strings.HasPrefix(fp, "SHA256:") {
		t.Fatalf("unexpected key: pub=%q fp=%q", string(pub), fp)
	}
	msg := []byte(`{"schema":1,"packages":[]}` + "\n")
	sig, err := SignSSHSIG(priv, NamespaceIndex, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySSHSIG(pub, NamespaceIndex, msg, sig); err != nil {
		t.Fatalf("VerifySSHSIG failed: %v", err)
	}
	if err := VerifySSHSIG(pub, NamespacePackage, msg, sig); err == nil {
		t.Fatal("expected namespace mismatch error")
	}
	if err := VerifySSHSIG(pub, NamespaceIndex, append(msg, 'x'), sig); err == nil {
		t.Fatal("expected tampered payload error")
	}
	_, pub2, _, err := GenerateSigningKey("other@example.com")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySSHSIG(pub2, NamespaceIndex, msg, sig); err == nil {
		t.Fatal("expected wrong key error")
	}

	// Ed25519 is also accepted.
	_, edPriv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	edBlock, err := ssh.MarshalPrivateKey(edPriv, "ed@example.com")
	if err != nil {
		t.Fatal(err)
	}
	edSigner, err := ssh.NewSignerFromKey(edPriv)
	if err != nil {
		t.Fatal(err)
	}
	edPub := ssh.MarshalAuthorizedKey(edSigner.PublicKey())
	edSig, err := SignSSHSIG(pem.EncodeToMemory(edBlock), NamespacePackage, msg)
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySSHSIG(edPub, NamespacePackage, msg, edSig); err != nil {
		t.Fatalf("ed25519 VerifySSHSIG failed: %v", err)
	}

	// Legacy RSA must be rejected.
	rsaPriv, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	rsaPub, err := ssh.NewPublicKey(&rsaPriv.PublicKey)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := ParseTrustedPublicKey(ssh.MarshalAuthorizedKey(rsaPub)); err == nil {
		t.Fatal("expected ssh-rsa to be rejected")
	}
}

func TestSSHSIGOpenSSHInterop(t *testing.T) {
	if _, err := exec.LookPath("ssh-keygen"); err != nil {
		t.Skip("ssh-keygen not in PATH")
	}
	dir := t.TempDir()
	priv, pub, _, err := GenerateSigningKey("pvm-test")
	if err != nil {
		t.Fatal(err)
	}
	msg := []byte("hello pvm sshsig interop\n")
	sig, err := SignSSHSIG(priv, NamespaceIndex, msg)
	if err != nil {
		t.Fatal(err)
	}
	allowed := filepath.Join(dir, "allowed_signers")
	sigFile := filepath.Join(dir, "msg.sig")
	if err := os.WriteFile(allowed, []byte("signer@example.com "+string(pub)), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(sigFile, sig, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command("ssh-keygen", "-Y", "verify", "-f", allowed, "-I", "signer@example.com", "-n", NamespaceIndex, "-s", sigFile)
	cmd.Stdin = strings.NewReader(string(msg))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -Y verify rejected Go-generated P-384 SSHSIG: %v\n%s", err, out)
	}

	if runtime.GOOS == "windows" {
		// Windows OpenSSH ssh-keygen -Y sign rejects inherited %TEMP% ACLs.
		return
	}
	// Now sign with ssh-keygen and verify with Go VerifySSHSIG.
	privPath := filepath.Join(dir, "id_ecdsa")
	msgPath := filepath.Join(dir, "payload.json")
	if err := os.WriteFile(privPath, priv, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(msgPath, msg, 0o600); err != nil {
		t.Fatal(err)
	}
	signCmd := exec.Command("ssh-keygen", "-Y", "sign", "-f", privPath, "-n", NamespacePackage, msgPath)
	if out, err := signCmd.CombinedOutput(); err != nil {
		t.Fatalf("ssh-keygen -Y sign failed: %v\n%s", err, out)
	}
	osSig, err := os.ReadFile(msgPath + ".sig")
	if err != nil {
		t.Fatal(err)
	}
	if err := VerifySSHSIG(pub, NamespacePackage, msg, osSig); err != nil {
		t.Fatalf("VerifySSHSIG rejected ssh-keygen P-384 signature: %v", err)
	}
}

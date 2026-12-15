package diaglog

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/huangzheng2016/pvm/internal/exit"
	"github.com/huangzheng2016/pvm/internal/paths"
)

func TestSecretsWarpPendingAndSubscriptionURL(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	exitsDir := filepath.Join(p.Home, "exits")
	if err := os.MkdirAll(filepath.Join(exitsDir, "sources"), 0o700); err != nil {
		t.Fatal(err)
	}
	pending := `{
  "private_key": "warpPendingPrivateKey0000000000000000000000=",
  "registration": {
    "id": "dev-id-1",
    "token": "warpPendingRegistrationToken0123456789",
    "account": {
      "license": "warp-license-abcdef123456"
    }
  }
}`
	if err := os.WriteFile(filepath.Join(exitsDir, "my-exit.warp-pending"), []byte(pending), 0o600); err != nil {
		t.Fatal(err)
	}
	subURL := "https://sub.example.com/api/v1/client/subscribe?token=subsecret987654321&flag=clash"
	if err := os.WriteFile(filepath.Join(exitsDir, "sources", "my-exit.url"), []byte("  "+subURL+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	r := RedactorForPaths(p)
	got := r.Redact(strings.Join([]string{
		"key warpPendingPrivateKey0000000000000000000000=",
		"warpPendingRegistrationToken0123456789",
		"warp-license-abcdef123456",
		subURL,
	}, " "))
	for _, secret := range []string{
		"warpPendingPrivateKey", "warpPendingRegistrationToken", "warp-license-abcdef123456", "subsecret987654321",
	} {
		if strings.Contains(got, secret) {
			t.Errorf("redacted output still contains %q: %s", secret, got)
		}
	}
	if strings.Count(got, "[redacted]") != 4 {
		t.Errorf("expected 4 exact redactions, got: %s", got)
	}
}

func TestSecretsRedactorRefreshesNewExits(t *testing.T) {
	p := paths.New(t.TempDir())
	if err := p.Ensure(); err != nil {
		t.Fatal(err)
	}
	r := RedactorForPaths(p)
	if got := r.Redact("dial new-exit.example.com:18443"); !strings.Contains(got, "new-exit.example.com") {
		t.Fatalf("unexpected redaction before exit exists: %s", got)
	}

	if err := exit.SaveEntry(filepath.Join(p.Home, "exits"), &exit.Entry{
		Name: "my-exit", Server: "new-exit.example.com:18443", Endpoint: "new-exit.example.com:51820",
		Token: "new-exit-token-abcdef123456", WGPrivateKey: "newExitWGKey0000000000000000000000000000000=",
	}); err != nil {
		t.Fatal(err)
	}

	r.Refresh()
	got := r.Redact("dial new-exit.example.com:51820 with new-exit-token-abcdef123456")
	if strings.Contains(got, "new-exit.example.com") || strings.Contains(got, "new-exit-token-abcdef123456") {
		t.Fatalf("Refresh did not pick up new exit: %s", got)
	}
	if !strings.Contains(got, "[host]:51820") {
		t.Fatalf("expected host placeholder: %s", got)
	}

	if err := exit.SaveEntry(filepath.Join(p.Home, "exits"), &exit.Entry{
		Name: "second-exit", Server: "second.example.com:18443", Token: "second-exit-token-abcdef123456",
	}); err != nil {
		t.Fatal(err)
	}
	old := redactorRefreshInterval
	redactorRefreshInterval = time.Millisecond
	t.Cleanup(func() { redactorRefreshInterval = old })
	time.Sleep(5 * time.Millisecond)
	if got := r.Redact("second.example.com"); strings.Contains(got, "second.example.com") {
		t.Fatalf("periodic reload did not pick up second exit: %s", got)
	}
}

func TestSecretsANSIEscapeSequences(t *testing.T) {
	in := strings.Join([]string{
		"\x1b[31mred\x1b[0m",
		"\x1b]0;window title\x07title",
		"\x1b]8;;https://example.com\x1b\\link\x1b]8;;\x1b\\",
		"\x1b]52;c;Y2xpcGJvYXJk\x07clip",
		"\x1bP$dcs-payload\x1b\\after-dcs",
		"\x1b_apc-payload\x1b\\after-apc",
		"\x1b^pm-payload\x1b\\after-pm",
		"\x1bXsos-payload\x1b\\after-sos",
	}, "\n")
	got := Redact(in)
	for _, payload := range []string{"window title", "Y2xpcGJvYXJk", "dcs-payload", "apc-payload", "pm-payload", "sos-payload", "\x1b", "\x07"} {
		if strings.Contains(got, payload) {
			t.Errorf("escape payload %q survived: %q", payload, got)
		}
	}
	for _, text := range []string{"red", "title", "link", "clip", "after-dcs", "after-apc", "after-pm", "after-sos"} {
		if !strings.Contains(got, text) {
			t.Errorf("visible text %q lost: %q", text, got)
		}
	}
}

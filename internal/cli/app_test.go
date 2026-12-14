package cli

import (
	"flag"
	"io"
	"os"
	"slices"
	"testing"
)

// A command started inside a workspace is sent with its guest folder and
// the workspace root; a web app and a start outside a workspace are not.
func TestFlagsFirstLeavesBoolFlagsAlone(t *testing.T) {
	fs := flag.NewFlagSet("app", flag.ContinueOnError)
	fs.String("name", "", "")
	fs.Bool("kiosk", false, "")
	got := flagsFirst(fs, []string{"dev1", "--kiosk", "https://example.com", "--name", "mail"})
	want := []string{"--kiosk", "--name", "mail", "--", "dev1", "https://example.com"}
	if !slices.Equal(got, want) {
		t.Fatalf("flagsFirst = %q, want %q", got, want)
	}
	if err := fs.Parse(got); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(fs.Args(), []string{"dev1", "https://example.com"}) {
		t.Fatalf("positionals = %q", fs.Args())
	}
}

func captureStderr(t *testing.T, fn func()) string {
	t.Helper()
	r, w, err := os.Pipe()
	if err != nil {
		t.Fatal(err)
	}
	old := os.Stderr
	os.Stderr = w
	fn()
	os.Stderr = old
	w.Close()
	out, _ := io.ReadAll(r)
	r.Close()
	return string(out)
}

// `pvm app install` sends one request per app, prepares a window app
// first, prints the script output and stops at the first failure.
func TestXpraClientEnv(t *testing.T) {
	for _, tt := range []struct {
		goos  string
		scale float64
		want  []string
	}{
		{"linux", 1, nil},
		{"linux", 1.25, []string{"XPRA_SCALING_FILTER=bilinear"}},
		{"windows", 1, []string{"XPRA_METADATA_SUPPORTED=" + xpraWindowMetadata}},
		{"windows", 1.5, []string{"XPRA_METADATA_SUPPORTED=" + xpraWindowMetadata, "XPRA_SCALING_FILTER=bilinear"}},
	} {
		if got := xpraClientEnv(tt.goos, tt.scale); !slices.Equal(got, tt.want) {
			t.Errorf("xpraClientEnv(%s, %v) = %q, want %q", tt.goos, tt.scale, got, tt.want)
		}
	}
}

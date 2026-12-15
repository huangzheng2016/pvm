package workspace

import (
	"crypto/rand"
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestExtractPreservesExistingFilePermissions(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	dst := t.TempDir()
	for name, mode := range map[string]os.FileMode{
		"secret.txt": 0o600,
		"script.sh":  0o600,
		"shared.txt": 0o640,
	} {
		p := filepath.Join(dst, name)
		if err := os.WriteFile(p, []byte("old"), mode); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(p, mode); err != nil {
			t.Fatal(err)
		}
	}
	_, err := ExtractTar(buildTar(t,
		tarEntry{name: "secret.txt", body: "new", mode: 0o644},
		tarEntry{name: "script.sh", body: "#!/bin/sh\n", mode: 0o755},
		tarEntry{name: "shared.txt", body: "new", mode: 0o644},
	), openRoot(t, dst), ExtractOptions{Overwrite: true})
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]os.FileMode{
		"secret.txt": 0o600,
		"script.sh":  0o711,
		"shared.txt": 0o640,
	} {
		fi, err := os.Stat(filepath.Join(dst, name))
		if err != nil {
			t.Fatal(err)
		}
		if fi.Mode().Perm() != want {
			t.Errorf("%s mode = %04o, want %04o", name, fi.Mode().Perm(), want)
		}
	}
}

func TestExtractNewFilesRespectProcessUmask(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Unix permission bits")
	}
	// Probe the effective process umask via open(2) without reading or
	// changing the process-global umask.
	refDir := t.TempDir()
	refPerm := func(mode os.FileMode) os.FileMode {
		p := filepath.Join(refDir, "ref-"+rand.Text()[:12])
		f, err := os.OpenFile(p, os.O_WRONLY|os.O_CREATE|os.O_EXCL, mode)
		if err != nil {
			t.Fatal(err)
		}
		f.Close()
		fi, err := os.Stat(p)
		if err != nil {
			t.Fatal(err)
		}
		return fi.Mode().Perm()
	}
	wantFile := refPerm(0o666)
	wantExec := refPerm(0o777)

	for _, overwrite := range []bool{false, true} {
		dst := t.TempDir()
		_, err := ExtractTar(buildTar(t,
			tarEntry{name: "plain.txt", body: "x", mode: 0o644},
			tarEntry{name: "run.sh", body: "#!/bin/sh\n", mode: 0o755},
		), openRoot(t, dst), ExtractOptions{Overwrite: overwrite})
		if err != nil {
			t.Fatal(err)
		}
		for name, want := range map[string]os.FileMode{"plain.txt": wantFile, "run.sh": wantExec} {
			fi, err := os.Stat(filepath.Join(dst, name))
			if err != nil {
				t.Fatal(err)
			}
			if fi.Mode().Perm() != want {
				t.Errorf("overwrite=%v %s mode = %04o, want %04o", overwrite, name, fi.Mode().Perm(), want)
			}
		}
	}
}

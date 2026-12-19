package image

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// snap_content installs a missing provider, connects the unconnected
// content plugs and fails when one stays unconnected.
func TestSnapContentFunc(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs a shell script")
	}
	run := func(t *testing.T, connectWorks bool) (string, string, error) {
		dir := t.TempDir()
		log := filepath.Join(dir, "log")
		conn := filepath.Join(dir, "connected")
		works := "1"
		if !connectWorks {
			works = ""
		}
		files := map[string]string{
			// the plugs and providers snap_content reads from snap.yaml
			"python3": "#!/bin/sh\nprintf 'gnome-core26 gnome-core26\\ngpu-2604 mesa-2604\\ngtk-3-themes gtk-common-themes\\n'\n",
			"snap": `#!/bin/sh
echo "$*" >> "` + log + `"
case "$1" in
list) [ "$2" != mesa-2604 ] ;;
install) ;;
connect) if [ -n "` + works + `" ]; then echo "$2" >> "` + conn + `"; fi ;;
connections)
  echo 'Interface  Plug  Slot  Notes'
  for p in firefox:gnome-core26 firefox:gpu-2604 firefox:gtk-3-themes; do
    if [ "$p" = firefox:gtk-3-themes ] || grep -qx "$p" "` + conn + `" 2>/dev/null; then
      echo "content[x] $p provider:x -"
    else
      echo "content $p - -"
    fi
  done
  echo "desktop firefox:desktop :desktop -" ;;
esac
`,
		}
		for name, body := range files {
			if err := os.WriteFile(filepath.Join(dir, name), []byte(body), 0o755); err != nil {
				t.Fatal(err)
			}
		}
		cmd := exec.Command("bash", "-c", "set -euo pipefail\n"+SnapContentFunc+"snap_content firefox")
		cmd.Env = append(os.Environ(), "PATH="+dir+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		calls, _ := os.ReadFile(log)
		return string(out), string(calls), err
	}
	t.Run("connects", func(t *testing.T) {
		out, calls, err := run(t, true)
		if err != nil {
			t.Fatalf("%v\n%s", err, out)
		}
		for _, want := range []string{"install mesa-2604", "connect firefox:gnome-core26 gnome-core26", "connect firefox:gpu-2604 mesa-2604"} {
			if !strings.Contains(calls, want+"\n") {
				t.Errorf("no %q in\n%s", want, calls)
			}
		}
		for _, not := range []string{"install gnome-core26", "connect firefox:gtk-3-themes"} {
			if strings.Contains(calls, not) {
				t.Errorf("%q in\n%s", not, calls)
			}
		}
		if !strings.Contains(out, "connected firefox:gpu-2604 to mesa-2604") {
			t.Errorf("output %q", out)
		}
	})
	t.Run("fails when a plug stays unconnected", func(t *testing.T) {
		out, _, err := run(t, false)
		if err == nil || !strings.Contains(out, "firefox still has unconnected content plugs: firefox:gnome-core26 firefox:gpu-2604") {
			t.Fatalf("err %v, output %q", err, out)
		}
	})
}

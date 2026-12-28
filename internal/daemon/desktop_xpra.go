package daemon

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/vm"
)

// pvm desktop --modern shows the VM's Xfce desktop in one Xpra window on
// the host, served by a second Xpra server in desktop mode next to the app
// server. The session is the one noVNC shows: Xfce with a D-Bus session of
// its own, here the one Xpra starts for the display.
const (
	desktopXpraDisplay = ":101"
	desktopXpraUnit    = "pvm-xpra-desktop"
)

// desktopXpraState records the host port of the desktop's listener, so a
// daemon restart keeps it for a client that reconnects.
type desktopXpraState struct {
	Port int `json:"port"`
}

func (s *Server) desktopXpraPath(name string) string {
	return s.P.VMDir(name) + "/desktop-xpra.json"
}

func (s *Server) loadDesktopXpraState(name string) desktopXpraState {
	var st desktopXpraState
	if raw, err := os.ReadFile(s.desktopXpraPath(name)); err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	return st
}

// desktopXpraScript starts the desktop's Xpra server unless it runs, and
// waits for its display. Its stdin is the Xpra secret and then
// xpra-start.py, which it shares with the app server; the file is
// replaced, not rewritten, as the app server's audio processes start
// through it. size is the screen's first size; the client's window
// resizes it. When the Xfce session ends, by logging out, the server
// ends with it. With gpu, the display runs on Xtigervnc with the virgl
// GPU (xpraXServer), after appGPUScript.
func desktopXpraScript(size, silence string, gpu bool) string {
	opts := append(xpraServerOpts(),
		"--exit-with-children=yes", "--start-child=startxfce4", "--resize-display="+size)
	xvnc, xvncEnv, xvncOpt := xpraXServer(desktopXpraDisplay, size, gpu)
	return `set -e
loginctl show-user "$USER" -p Linger 2>/dev/null | grep -qx Linger=yes || sudo -n loginctl enable-linger "$USER"
d="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/pvm"
mkdir -p "$d"
chmod 700 "$d"
IFS= read -r secret
(umask 077; printf %s "$secret" > "$d/xpra.secret")
while IFS= read -r line && [ "$line" != '` + appXInputEnd + `' ]; do printf '%s\n' "$line"; done > "$d/pvm-xinput.c.new"
mv -f "$d/pvm-xinput.c.new" "$d/pvm-xinput.c"
cat > "$d/xpra-start.py.new"
mv -f "$d/xpra-start.py.new" "$d/xpra-start.py"
printf %s ` + shellQuote(silence) + ` > "$d/audio-silence"
# the image's ibus autostart, unless the user changed it, so that it
# leaves the Xpra session's ibus alone
f="$HOME/.config/autostart/ibus.desktop"
if [ -f "$f" ] && [ "$(cat "$f")" = ` + shellQuote(strings.TrimSuffix(image.IbusAutostartV1, "\n")) + ` ]; then
  printf %s ` + shellQuote(image.IbusAutostart) + ` > "$f.new"
  mv -f "$f.new" "$f"
fi
tso=$(python3 "$d/xpra-start.py" --pvm-prep "$d" 2>/dev/null || true)
if ! systemctl --user is-active --quiet ` + desktopXpraUnit + `; then
  systemctl --user reset-failed ` + desktopXpraUnit + ` >/dev/null 2>&1 || true
  rm -f "$d/xpra-desktop.sock"
` + xvnc + `  # the app server's D-Bus session and its display stay out of the
  # desktop's: Xpra starts a session bus for the display, as the VNC
  # desktop's startxfce4 did
  systemd-run --user --quiet --collect --unit=` + desktopXpraUnit + ` -p KillMode=mixed -E DISPLAY=` + desktopXpraDisplay + ` -E PVM_DESKTOP=1 -E MOZ_USE_XINPUT2=1 -E "XPRA_AUDIO_COMMAND=python3 $d/xpra-start.py" -E "PULSE_RUNTIME_PATH=$(dirname "$d")/xpra/` + strings.TrimPrefix(desktopXpraDisplay, ":") + `/pulse"` + xvncEnv + ` -- env -u PULSE_SERVER -u DBUS_SESSION_BUS_ADDRESS -u SESSION_MANAGER python3 "$d/xpra-start.py" start-desktop ` + desktopXpraDisplay + ` --bind="$d/xpra-desktop.sock,auth=file:filename=$d/xpra.secret"` + xvncOpt + ` ` + strings.Join(opts, " ") + `
fi
up=
for i in $(seq 1 300); do
  if [ -S "$d/xpra-desktop.sock" ] && DISPLAY=` + desktopXpraDisplay + ` xset q >/dev/null 2>&1; then up=1; break; fi
  systemctl --user is-active --quiet ` + desktopXpraUnit + ` || break
  sleep 0.1
done
if [ -z "$up" ]; then
  echo "xpra desktop server did not come up:" >&2
  journalctl --user -u ` + desktopXpraUnit + ` -n 30 --no-pager >&2 || true
  exit 1
fi
` + appSnapAudio(desktopXpraDisplay)
}

// handleDesktopXpra starts the desktop's Xpra server and its host
// listener, and tells the CLI how to attach. The client takes the VM's
// app settings: clipboard, drops, audio and scale.
func (s *Server) handleDesktopXpra(w http.ResponseWriter, r *http.Request) {
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.powerHold(spec.Name, holdApp, reasonApp)
	size := r.URL.Query().Get("size")
	if size == "" {
		size = "1920x1080"
	}
	if !desktopSizeRe.MatchString(size) {
		writeErr(w, 400, fmt.Errorf("invalid --size %q, want e.g. 1920x1080", size))
		return
	}
	cwd := r.URL.Query().Get("cwd")
	cwdRoot := r.URL.Query().Get("cwd_root")
	if err := validateAppCwd(&appStartRequest{Cwd: cwd, CwdRoot: cwdRoot}); err != nil {
		writeErr(w, 400, err)
		return
	}
	s.deskMu.Lock()
	defer s.deskMu.Unlock()
	lock := s.appLock(spec.Name)
	lock.Lock()
	st, err := s.loadAppState(spec.Name)
	lock.Unlock()
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if out, err := s.guestRunCtx(ctx, spec, "command -v startxfce4 >/dev/null && echo HAVE_XFCE"); err != nil {
		writeErr(w, 503, fmt.Errorf("ssh to %s is not ready yet (%v); the vm may still be booting, retry shortly", spec.Name, err))
		return
	} else if !strings.Contains(out, "HAVE_XFCE") {
		writeErr(w, 400, fmt.Errorf("no Xfce in %s; create the vm from a golden image built with desktop support (pvm image build)", spec.Name))
		return
	}
	if out, err := s.guestRunCtx(ctx, spec, appInstallScript(false)); err != nil {
		writeErr(w, 500, fmt.Errorf("install xpra in %s: %v%s", spec.Name, err, indentOutput(out)))
		return
	}
	virglX := spec.Virgl
	if spec.Virgl {
		out, err := s.guestRunCtx(ctx, spec, appGPUScript(spec.Name))
		if err != nil {
			writeErr(w, 500, fmt.Errorf("set up the virgl GPU in %s: %v%s", spec.Name, err, indentOutput(out)))
			return
		}
		if hasLine(out, appGPUNoRenderNode) {
			virglX = false
			log.Printf("desktop %s: TigerVNC is older than 1.14; using Xvfb in software", spec.Name)
		}
	}
	if out, err := s.guestRunCtx(ctx, spec, desktopDisableLockScript); err != nil {
		writeErr(w, 500, fmt.Errorf("disable screen lock: %v%s", err, indentOutput(out)))
		return
	}
	pw, secret, err := s.appSecret(spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := s.installSnapGuard(ctx, spec); err != nil {
		writeErr(w, 500, err)
		return
	}
	if out, err := s.guestRunInputCtx(ctx, spec, desktopXpraScript(size, st.audioSilence(), virglX), desktopXpraInput(secret)); err != nil {
		writeErr(w, 500, fmt.Errorf("start xpra desktop server in %s: %v%s", spec.Name, err, indentOutput(out)))
		return
	}
	s.syncPasskeyBridge(spec)
	if cwd != "" {
		if out, err := s.guestRunCtx(ctx, spec, desktopWorkspaceFilesScript(cwd, cwdRoot)); err != nil {
			log.Printf("desktop %s: open workspace folder %s: %v%s", spec.Name, cwd, err, indentOutput(out))
		}
	}
	f, err := s.ensureDesktopXpraForward(spec, s.loadDesktopXpraState(spec.Name).Port)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if err := s.saveDesktopXpraState(spec.Name, desktopXpraState{Port: f.port()}); err != nil {
		writeErr(w, 500, err)
		return
	}
	// force: the caller starts a client in any case, which takes over
	// from a connected one, as pvm app config does for new settings
	connected := f.active.Load() > 0 && r.URL.Query().Get("force") != "1"
	writeJSON(w, 200, appAttach{
		Port: f.port(), PasswordFile: pw, Title: spec.Name + " desktop",
		Clipboard: st.clipboard(), Drop: st.Drop, Notifications: st.Notifications, Audio: st.audio(), Scale: st.scale(), Touch: st.touch(),
		Connected: connected, Desktop: true,
	})
}

// desktopWorkspaceFilesScript opens Thunar on the workspace folder inside the
// Xpra desktop display when `pvm desktop` is invoked from a host workspace.
func desktopWorkspaceFilesScript(cwd, root string) string {
	return `set -e
` + appWorkDir(cwd, root) + `if command -v thunar >/dev/null 2>&1; then
  systemd-run --user --quiet --collect --working-directory="$dir" -E DISPLAY=` + desktopXpraDisplay + ` -- thunar "$dir"
fi
`
}

func (s *Server) saveDesktopXpraState(name string, st desktopXpraState) error {
	raw, err := json.Marshal(st)
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(s.desktopXpraPath(name), raw, 0o600)
}

// ensureDesktopXpraForward starts the host listener for the desktop's
// Xpra server, on port when it is free.
func (s *Server) ensureDesktopXpraForward(spec *vm.Spec, port int) (*streamForward, error) {
	s.mu.Lock()
	f := s.desktopXpraForwards[spec.Name]
	s.mu.Unlock()
	if f != nil {
		return f, nil
	}
	target := "xpradesk:" + strconv.Itoa(spec.GuestUID)
	f, err := s.startStreamForward(spec.Name, target, "127.0.0.1", port)
	if err != nil && port != 0 {
		f, err = s.startStreamForward(spec.Name, target, "127.0.0.1", 0)
	}
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	if s.desktopXpraForwards == nil {
		s.desktopXpraForwards = make(map[string]*streamForward)
	}
	s.desktopXpraForwards[spec.Name] = f
	s.mu.Unlock()
	return f, nil
}

// desktopXpraAttached reports whether a client is connected to the VM's
// desktop server.
func (s *Server) desktopXpraAttached(name string) bool {
	s.mu.Lock()
	f := s.desktopXpraForwards[name]
	s.mu.Unlock()
	return f != nil && f.active.Load() > 0
}

func (s *Server) stopDesktopXpraForward(name string) {
	s.mu.Lock()
	f := s.desktopXpraForwards[name]
	delete(s.desktopXpraForwards, name)
	s.mu.Unlock()
	if f != nil {
		f.Close()
	}
}

// stopDesktopXpra stops the desktop's server, which tells its client to
// exit, and its listener.
func (s *Server) stopDesktopXpra(spec *vm.Spec) error {
	if run, err := s.instance(spec).Running(); err == nil && run != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if out, err := s.guestRunCtx(ctx, spec, "if systemctl --user is-active --quiet "+desktopXpraUnit+"; then systemctl --user stop "+desktopXpraUnit+"; fi"); err != nil {
			return fmt.Errorf("stop xpra desktop server in %s: %v%s", spec.Name, err, indentOutput(out))
		}
	}
	s.stopDesktopXpraForward(spec.Name)
	if err := os.Remove(s.desktopXpraPath(spec.Name)); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
}

// closeDesktopXpra stops the desktop's server before the VM goes down, so
// its client exits instead of reconnecting to a VM that is gone.
func (s *Server) closeDesktopXpra(spec *vm.Spec) {
	s.mu.Lock()
	f := s.desktopXpraForwards[spec.Name]
	s.mu.Unlock()
	if f == nil {
		return
	}
	if err := s.stopDesktopXpra(spec); err != nil {
		log.Printf("desktop %s: %v", spec.Name, err)
	}
}

// recoverDesktopXpraForwards restores the desktop listeners after a daemon
// restart, on their recorded ports, so attached clients reconnect.
func (s *Server) recoverDesktopXpraForwards(specs []*vm.Spec) {
	for _, spec := range specs {
		st := s.loadDesktopXpraState(spec.Name)
		if st.Port == 0 || !s.streamPortAvailable(spec) {
			continue
		}
		if _, err := s.ensureDesktopXpraForward(spec, st.Port); err != nil {
			log.Printf("desktop %s: restore listener on %d: %v", spec.Name, st.Port, err)
		}
	}
}

package daemon

import (
	"context"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"math"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode"

	"github.com/huangzheng2016/pvm/internal/fsutil"
	"github.com/huangzheng2016/pvm/internal/hostdpi"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/vm"
	"github.com/huangzheng2016/pvm/internal/workspace"
)

// `pvm app` shows single guest applications as host windows through Xpra.
// Each VM runs one Xpra server on appDisplay as the VM user, and every app
// is a child of it, so apps in a VM share one X display and clipboard.
// The server and each app run as user systemd units, which stop the whole
// process tree. The host reaches the server's unix socket over pvm.stream.
const (
	appDisplay = ":100"
	// where Xpra writes the display's cookie; a snap app, such as Firefox
	// on core26, has its own home and finds no cookie unless told
	appXauthority = `"$HOME/.Xauthority"`
	// Firefox on X11 takes touch events only with MOZ_USE_XINPUT2: without
	// it a long press on the touchscreen opened the context menu and never
	// selected a word or showed the selection handles.
	appXEnv       = `-E DISPLAY=` + appDisplay + ` -E XAUTHORITY=` + appXauthority + ` -E MOZ_USE_XINPUT2=1`
	appServerUnit = "pvm-xpra"
	appUnitPrefix = "pvm-app-"
	// All web apps of a VM are windows of one Firefox, so they share
	// logins, cookies and cache; a profile allows only one process.
	webappUnit  = "pvm-webapps"
	webappClass = "pvm-webapp"
)

var appIDRe = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,31}$`)

// appDropLimit caps one file dropped into a VM.
const appDropLimit = "100M"

type appRecord struct {
	ID      string    `json:"id"`
	Kind    string    `json:"kind"` // "cmd" or "url"
	Argv    []string  `json:"argv,omitempty"`
	URL     string    `json:"url,omitempty"`
	Kiosk   bool      `json:"kiosk,omitempty"`
	Created time.Time `json:"created"`
	// Window is the X window of a web app in the shared Firefox.
	Window string `json:"window,omitempty"`
}

// appState is persisted under the VM dir. Port keeps the host listener
// stable across daemon restarts, so an attached client reconnects.
type appState struct {
	Port int         `json:"port,omitempty"`
	Apps []appRecord `json:"apps"`
	// Clipboard is off (the default), to-guest, to-host or both.
	Clipboard string `json:"clipboard,omitempty"`
	// Drop lets files dropped on the VM's windows upload into it.
	Drop bool `json:"drop,omitempty"`
	// Notifications forwards guest org.freedesktop.Notifications to the host.
	Notifications bool `json:"notifications,omitempty"`
	// Audio is out (the default: VM sound plays on the host), both (the
	// host microphone also reaches the VM) or off.
	Audio string `json:"audio,omitempty"`
	// AudioSilence is skip (the default: nothing is sent while the VM plays
	// nothing) or send.
	AudioSilence string `json:"audio_silence,omitempty"`
	// Installed are the catalog apps `pvm app install` put into the VM.
	Installed []string `json:"installed,omitempty"`
	// RenderCPUs is how many vCPUs the renderers of a Chromium app may
	// use; nil is defaultRenderCPUs and 0 is no limit.
	RenderCPUs *int `json:"render_cpus,omitempty"`
	// Scale is how much the host client enlarges the VM's windows, one of
	// appScales; 0 is 1, no scaling.
	Scale float64 `json:"scale,omitempty"`
	// Keyring is off (the default: pvm leaves the VM's keyring alone) or
	// host (the login keyring is encrypted with a password kept on the
	// host and unlocked before apps start). Empty is not decided yet: the
	// next server start moves pvm's earlier empty-password keyring to
	// host, and records off for a VM without one.
	Keyring string `json:"keyring,omitempty"`
	// Passkeys is off (the default) or host (exposes a per-VM virtual
	// FIDO2/WebAuthn token backed by an encrypted vault on the host with
	// host OS user verification on every operation).
	Passkeys string `json:"passkeys,omitempty"`
	// GPU is how Chromium and Electron apps draw: off (the default, in
	// software) or gl (on the virgl GPU).
	GPU string `json:"gpu,omitempty"`
	// Motion is whether apps animate: system, reduce or full; empty is
	// the default for the VM's CPU (motion.go).
	Motion string `json:"motion,omitempty"`
	// Touch is how touchscreen input works on Windows hosts: scroll (the
	// default), mouse or off.
	Touch string `json:"touch,omitempty"`
}

var touchModes = []string{"scroll", "mouse", "off"}

func (st *appState) touch() string {
	if st.Touch == "" {
		return "scroll"
	}
	return st.Touch
}

var gpuModes = []string{"off", "gl"}

func (st *appState) gpu() string {
	if st.GPU == "" {
		return "off"
	}
	return st.GPU
}

var keyringModes = []string{"off", "host"}

func (st *appState) keyring() string {
	if st.Keyring == "" {
		return "off"
	}
	return st.Keyring
}

var passkeyModes = []string{"off", "host"}

func (st *appState) passkeys() string {
	if st.Passkeys == "" {
		return "off"
	}
	return st.Passkeys
}

// appScales are the window scales offered. At 1.25 the VM draws its
// windows at 64% of the pixels, with Xpra lowering the DPI it reports to
// match, so text keeps its size on the host.
var appScales = []float64{1, 1.25, 1.5, 2}

func (st *appState) scale() float64 {
	if st.Scale == 0 {
		return 1
	}
	return st.Scale
}

// scaleList is appScales for an error message: "1, 1.25, 1.5 or 2".
func scaleList() string {
	var s []string
	for _, v := range appScales {
		s = append(s, strconv.FormatFloat(v, 'f', -1, 64))
	}
	return strings.Join(s[:len(s)-1], ", ") + " or " + s[len(s)-1]
}

// defaultRenderCPUs: in a 10-vCPU WHPX VM, Claude Desktop scrolled and
// redrew visibly faster with its renderers on 2 vCPUs than on all of
// them, and slower on 1.
const defaultRenderCPUs = 2

// maxRenderCPUs bounds the setting; QEMU caps a VM's vCPUs lower.
const maxRenderCPUs = 256

func (st *appState) renderCPUs() int {
	if st.RenderCPUs == nil {
		return defaultRenderCPUs
	}
	return *st.RenderCPUs
}

var clipboardModes = []string{"off", "to-guest", "to-host", "both"}

var audioModes = []string{"off", "out", "both"}

func (st *appState) audio() string {
	if st.Audio == "" {
		return "out"
	}
	return st.Audio
}

var audioSilenceModes = []string{"skip", "send"}

func (st *appState) audioSilence() string {
	if st.AudioSilence == "" {
		return "skip"
	}
	return st.AudioSilence
}

func (st *appState) clipboard() string {
	if st.Clipboard == "" {
		return "off"
	}
	return st.Clipboard
}

// appAttached reports whether a client is connected to the VM's server.
func (s *Server) appAttached(name string) bool {
	s.apps.mu.Lock()
	f := s.apps.fwd[name]
	s.apps.mu.Unlock()
	return f != nil && f.active.Load() > 0
}

// appRescaleScript resizes and moves the VM's windows by ratio, the old
// scale over the new one, so that a client attached with the new scale
// shows them at the size and place they had on the host. Maximized and
// fullscreen windows follow the screen by themselves. Without xprop the
// state cannot be read, and nothing is moved.
func appRescaleScript(ratio float64) string {
	r := strconv.FormatFloat(ratio, 'f', -1, 64)
	return `export DISPLAY=` + appDisplay + `
command -v xprop >/dev/null || exit 0
wmctrl -lG | while read -r id desk x y w h rest; do
  case $(xprop -id "$id" _NET_WM_STATE 2>/dev/null) in *MAXIMIZED*|*FULLSCREEN*) continue ;; esac
  set -- $(awk -v r=` + r + ` -v x="$x" -v y="$y" -v w="$w" -v h="$h" 'BEGIN { printf "%d %d %d %d", x * r, y * r, w * r + 0.5, h * r + 0.5 }')
  xdotool windowsize "$id" "$3" "$4" windowmove "$id" "$1" "$2" || true
done
`
}

// policy is the answer of the app config routes, with the defaults named.
func (st *appState) policy() map[string]any {
	return map[string]any{"clipboard": st.clipboard(), "drop": st.Drop, "notifications": st.Notifications, "audio": st.audio(), "audio_silence": st.audioSilence(), "render_cpus": st.renderCPUs(), "scale": st.scale(), "keyring": st.keyring(), "passkeys": st.passkeys(), "gpu": st.gpu(), "touch": st.touch()}
}

// clipToGuest reports whether host clipboard content may enter the VM.
func (st *appState) clipToGuest() bool {
	return st.Clipboard == "to-guest" || st.Clipboard == "both"
}

// clipToHost reports whether the VM's clipboard content may reach the host.
func (st *appState) clipToHost() bool {
	return st.Clipboard == "to-host" || st.Clipboard == "both"
}

type appView struct {
	VM string `json:"vm"`
	appRecord
	State string `json:"state"` // running, exited or unknown
}

// appAttach tells the CLI how to connect the host client.
type appAttach struct {
	Port          int    `json:"port"`
	PasswordFile  string `json:"password_file"`
	Title         string `json:"title"`
	Clipboard     string `json:"clipboard"`
	Drop          bool   `json:"drop"`
	Notifications bool   `json:"notifications"`
	Audio         string `json:"audio"`
	// Scale is the client's --desktop-scaling, 1 for none.
	Scale float64 `json:"scale"`
	// Touch is how touchscreen input works on Windows hosts.
	Touch string `json:"touch,omitempty"`
	// Connected is true while a client is attached or one was started in
	// the last appAttachGrace; the CLI then starts no second client.
	Connected bool `json:"connected"`
	// Desktop is set for pvm desktop's server, whose clipboard is that of
	// its own display.
	Desktop bool `json:"desktop,omitempty"`
}

type appStartRequest struct {
	ID    string   `json:"id"`
	Argv  []string `json:"argv"`
	URL   string   `json:"url"`
	Kiosk bool     `json:"kiosk"`
	// Cwd is the guest directory a command starts in, inside the
	// workspace CwdRoot. Both are empty outside a workspace.
	Cwd     string `json:"cwd"`
	CwdRoot string `json:"cwd_root"`
	// HostScale is the host display's scale factor (e.g. 1.25 on 125% Windows).
	// When unset, the daemon falls back to hostdpi.DisplayScale().
	HostScale float64 `json:"host_scale,omitempty"`
}

type appStartResponse struct {
	App    appView   `json:"app"`
	Attach appAttach `json:"attach"`
	Note   string    `json:"note,omitempty"`
}

const appAttachGrace = 20 * time.Second

type appHost struct {
	mu      sync.Mutex
	fwd     map[string]*streamForward
	pending map[string]time.Time // last client start per VM
	locks   sync.Map             // vm name -> *sync.Mutex
	// vm name -> *sync.Mutex; serialises catalog installs without
	// keeping the app lock, and so the app list, for a script's length
	installs sync.Map
}

func (s *Server) appLock(name string) *sync.Mutex {
	v, _ := s.apps.locks.LoadOrStore(name, &sync.Mutex{})
	return v.(*sync.Mutex)
}

func (s *Server) appDir(name string) string { return filepath.Join(s.P.VMDir(name), "app") }

func (s *Server) loadAppState(name string) (*appState, error) {
	raw, err := os.ReadFile(filepath.Join(s.appDir(name), "app.json"))
	if errors.Is(err, os.ErrNotExist) {
		return &appState{}, nil
	}
	if err != nil {
		return nil, err
	}
	var st appState
	if err := json.Unmarshal(raw, &st); err != nil {
		return nil, fmt.Errorf("app state of %s: %w", name, err)
	}
	return &st, nil
}

func (s *Server) saveAppState(name string, st *appState) error {
	if err := os.MkdirAll(s.appDir(name), 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(st, "", "  ")
	if err != nil {
		return err
	}
	return fsutil.AtomicWrite(filepath.Join(s.appDir(name), "app.json"), raw, 0o600)
}

// appSecret returns the host copy of the VM's Xpra password, creating it.
func (s *Server) appSecret(name string) (string, string, error) {
	return s.appSecretFile(name, "xpra.secret")
}

// appKeyringSecret is the password of the VM's login keyring when its
// keyring setting is host. It is kept like the Xpra secret: never
// replaced, as the keyring could not be opened without it.
func (s *Server) appKeyringSecret(name string) (string, string, error) {
	return s.appSecretFile(name, "keyring.secret")
}

// appSecretFile returns a random secret kept in the VM's app directory,
// made on first use; a damaged one is an error, never silently replaced.
func (s *Server) appSecretFile(name, file string) (string, string, error) {
	p := filepath.Join(s.appDir(name), file)
	raw, err := os.ReadFile(p)
	if err == nil {
		secret := strings.TrimSpace(string(raw))
		if len(secret) != 64 {
			return "", "", fmt.Errorf("invalid secret in %s; restore it or move it away and retry", p)
		}
		return p, secret, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return "", "", err
	}
	if err := os.MkdirAll(s.appDir(name), 0o700); err != nil {
		return "", "", err
	}
	secret := randHex(32)
	if err := fsutil.AtomicWrite(p, []byte(secret), 0o600); err != nil {
		return "", "", err
	}
	return p, secret, nil
}

// appLatePackages came after the first Xpra install; guests that have the
// rest only add these, and go without one the release lacks or that fails
// to install. The fonts are in golden images too, but VMs baked before
// showed boxes for most scripts and emoji.
var appLatePackages = []struct{ pkg, without string }{
	{"gtk3-nocsd", "GTK apps keep their own title bar"},
	{"xpra-audio-server", "apps have no sound"},
	{"fonts-noto-core", "apps show boxes for scripts other than Latin and CJK"},
	{"fonts-noto-color-emoji", "apps show boxes for emoji"},
}

// appInstallScript installs the Xpra server unless it is there, and with
// late the packages of appLatePackages, which can take minutes. It runs as
// the VM user, who has passwordless sudo.
func appInstallScript(late bool) string {
	const apt = "sudo -n env DEBIAN_FRONTEND=noninteractive apt-get -q -o DPkg::Lock::Timeout=300"
	script := "{ { command -v xpra && command -v xclip && command -v wmctrl && command -v xdotool; } >/dev/null 2>&1 || { sudo -n bash -euo pipefail -c " + shellQuote(image.XpraRepoScript) +
		" && " + apt + " update && " + apt + " install -y --no-install-recommends " + strings.Join(image.XpraPackages, " ") + "; }; }"
	if late {
		for _, l := range appLatePackages {
			script += " && { dpkg -s " + l.pkg + " >/dev/null 2>&1 || " + apt + " install -y --no-install-recommends " + l.pkg + " || { " + apt + " update && " + apt + " install -y --no-install-recommends " + l.pkg + "; } || echo '" + l.pkg + " is unavailable; " + l.without + "' >&2; }"
		}
	}
	// the mask also runs where xpra came preinstalled
	return script + " && { [ \"$(systemctl is-enabled xpra-server.socket 2>/dev/null)\" = masked ] || ! systemctl cat xpra-server.socket >/dev/null 2>&1 || sudo -n sh -c " + shellQuote(image.XpraMaskScript) + "; }"
}

// appGPUNoRenderNode is printed by appGPUScript when TigerVNC lacks
// -rendernode (older than 1.14), so the server falls back to Xvfb in
// software instead of failing every app launch.
const appGPUNoRenderNode = "VIRGL_NO_RENDERNODE"

// appGPUScript readies a VM with a virgl GPU for an Xpra server on
// Xtigervnc, whose DRI3 lets every X client, snaps included, render
// OpenGL on the GPU: it installs TigerVNC unless it is there, falls back
// to Xvfb with appGPUNoRenderNode when TigerVNC lacks -rendernode (before
// 1.14), and gives the VM user the render node. It runs as the VM user
// at every server start.
func appGPUScript(name string) string {
	return aptInstallMissing("Xtigervnc", "tigervnc-standalone-server") + `
# TigerVNC 1.15 prints no version, so the option itself is looked for
if ! Xtigervnc -help 2>&1 | grep -q -- '-rendernode '; then
  v=$(dpkg-query -W -f='${Version}' tigervnc-standalone-server 2>/dev/null | sed 's/[+~-].*//')
  echo "` + appGPUNoRenderNode + `"
  echo "the virgl GPU needs TigerVNC 1.14 or newer in the vm, for DRI3; it has ${v:-another} (Ubuntu 26.04 and Debian 13 have it); apps run on Xvfb in software (turn off the unused virgl GPU with: pvm qemu use --vm ` + name + ` --no-virgl)"
  exit 0
fi
` + appRenderNodeScript
}

// appRenderNodeScript gives the VM user the render node of the virgl GPU
// through an ACL: a render group added now would reach the X servers only
// once the user manager, which linger keeps from boot, restarts. The node
// comes back without the ACL at boot.
var appRenderNodeScript = aptInstallMissing("setfacl", "acl") + `
found=
for n in /dev/dri/renderD*; do
  [ -e "$n" ] || continue
  found=1
  { [ -r "$n" ] && [ -w "$n" ]; } || sudo -n setfacl -m "u:$USER:rw" "$n"
done
if [ -z "$found" ]; then
  echo "the vm has no render node: its virgl GPU did not come up (see dmesg | grep -i virtio_gpu in the vm)" >&2
  exit 1
fi
`

// aptInstallMissing installs pkg unless cmd is there, updating the
// package lists only when the first try fails. It runs as the VM user.
func aptInstallMissing(cmd, pkg string) string {
	return `command -v ` + cmd + ` >/dev/null 2>&1 || ` + aptInstall(pkg)
}

func aptInstall(pkg string) string {
	const apt = "sudo -n env DEBIAN_FRONTEND=noninteractive apt-get -q -o DPkg::Lock::Timeout=300"
	return `{ apt="` + apt + `"; $apt install -y --no-install-recommends ` + pkg + ` || { $apt update && $apt install -y --no-install-recommends ` + pkg + `; }; }`
}

// xpraXServer returns the server script's lines that set xvnc to the Xpra
// option running the display on Xtigervnc (with the virgl GPU's render node
// when gpu is true, or in software mode when gpu is false and Xtigervnc is
// installed, falling back to Xvfb otherwise), plus the environment and option
// that use them; the lines need d, the runtime directory.
//
// When gcc is available, pvm-xinput.c is compiled once and preloaded only into
// Xtigervnc to expose a virtual XInput 2.2 XIDirectTouch touchscreen fed over
// a private datagram socket (PVM_TOUCH_SOCK).
//
// Xvnc needs an RFB listener: a private socket, closed to input and the
// clipboard, on which xpra-start.py keeps a client that does nothing
// (without one TigerVNC ticks its frame clock at 1 Hz, and vsynced OpenGL
// apps drew a frame a second). The screen starts at size, as Xpra picks
// only sizes Xvnc already lists: from 8192x4096, as with Xvfb, the first
// resize to the client failed and the framebuffer stayed that large.
func xpraXServer(display, size string, gpu bool) (script, env, opt string) {
	num := strings.TrimPrefix(display, ":")
	rfb := "$d/vnc-" + num + ".sock"
	tsock := "$d/touch-" + num + ".sock"
	commonOpts := ` -rfbport -1 -rfbunixpath ` + rfb + ` -rfbunixmode 0600 -SecurityTypes None -AcceptKeyEvents=0 -AcceptPointerEvents=0 -AcceptCutText=0 -SendCutText=0 -AcceptSetDesktopSize=0 -nolisten tcp -noreset -auth \$XAUTHORITY -geometry ` + size + ` -depth 24 +extension GLX +extension Composite +extension RANDR +extension RENDER -extension DOUBLE-BUFFER`
	compile := `  tpre=
  if [ -n "${tso:-}" ] && [ -s "$tso" ]; then tpre="env LD_PRELOAD=$tso PVM_TOUCH_SOCK=` + tsock + ` "; fi
`
	env = ` -E "PVM_RFB_HOLD=` + rfb + `" -E "PVM_TOUCH_SOCK=` + tsock + `"`
	opt = ` ${xvnc:+"$xvnc"}`
	if gpu {
		return compile + `  node=$(ls /dev/dri/renderD* | head -n 1)
  rm -f "` + rfb + `" "` + tsock + `"
  xvnc="--xvfb=${tpre}Xtigervnc -rendernode $node` + commonOpts + `"
`, env, opt
	}
	return compile + `  xvnc=
  if command -v Xtigervnc >/dev/null 2>&1; then
    rm -f "` + rfb + `" "` + tsock + `"
    xvnc="--xvfb=${tpre}Xtigervnc` + commonOpts + `"
  fi
`, env, opt
}

// pvmXInputC is preloaded into Xtigervnc to expose a virtual XInput 2.2
// XIDirectTouch touchscreen; see the file.
//
//go:embed xinput/pvm_xinput.c
var pvmXInputC string

// appXInputEnd ends pvm_xinput.c on the server script's stdin.
const appXInputEnd = "# pvm: end of pvm_xinput.c"

// xpraStartPy starts the Xpra server and types text a host input method
// commits; see the file.
//
//go:embed xpra_start.py
var xpraStartPy string

// appServerInput is the stdin of appServerScript: the Xpra secret, the
// keyring password, empty unless the keyring setting needs it,
// keyring.py up to appKeyringEnd, pvm_xinput.c up to appXInputEnd, and
// xpra-start.py.
func appServerInput(secret, keyringPassword string) string {
	return secret + "\n" + keyringPassword + "\n" + keyringPy + "\n" + appKeyringEnd + "\n" + pvmXInputC + "\n" + appXInputEnd + "\n" + xpraStartPy
}

// desktopXpraInput is the stdin of desktopXpraScript: the Xpra secret,
// pvm_xinput.c up to appXInputEnd, and xpra-start.py.
func desktopXpraInput(secret string) string {
	return secret + "\n" + pvmXInputC + "\n" + appXInputEnd + "\n" + xpraStartPy
}

// appKeyringEnd ends keyring.py on the server script's stdin.
const appKeyringEnd = "# pvm: end of keyring.py"

// keyringPy encrypts and unlocks the Secret Service keyring for the apps;
// see the file.
//
//go:embed keyring.py
var keyringPy string

// xpraServerOpts are the options of both Xpra servers, the app server's
// and pvm desktop's.
func xpraServerOpts() []string {
	return []string{
		// the server runs its own PulseAudio; the client decides whether
		// sound and the microphone flow
		"--daemon=no", "--mdns=no", "--pulseaudio=yes", "--speaker=on", "--microphone=on",
		"--webcam=no", "--printing=no", "--notifications=no", "--html=off", "--http-scripts=off",
		// the client decides whether files flow; uploads are never opened
		"--file-transfer=yes", "--open-files=no", "--open-url=no", "--file-size-limit=" + appDropLimit,
		// guest to host only; host content enters the guest through pvm's
		// focus-gated bridge, and the client decides whether it accepts
		"--clipboard=yes", "--clipboard-direction=to-client",
		"--systemd-run=no",
		// latency first: no video encoder (the guest has no AVX under
		// WHPX), fast lossless or near-lossless picture encodings
		"--speed=100", "--min-speed=80", "--quality=80", "--min-quality=50",
		"--encodings=rgb,webp,jpeg,png", "--video-encoders=none",
	}
}

// appServerScript starts the Xpra server unit unless it runs, and waits
// for its display. Its stdin is appServerInput: the passwords, which stay
// off the guest's process list, and the scripts, as the ssh command line
// was cut off at about 8 KB. Linger keeps the user manager, and with it
// the server, alive after the ssh session ends. silence is the VM's
// audio_silence, which the server's audio processes read when a client
// attaches. keyring is off, host or auto (see keyring.py); with host the
// keyring is unlocked on every run, before any app starts, and a keyring
// that cannot be unlocked fails the script. With gpu, the display runs on
// Xtigervnc with the virgl GPU (xvncServer), after appGPUScript.
// Services D-Bus starts for apps (such as xdg-desktop-portal-gtk) need
// DISPLAY, or GTK apps block waiting for a timeout. Chromium selects its
// key store from XDG_CURRENT_DESKTOP; XFCE uses Secret Service so
// Electron safeStorage works. The Xpra server starts its own PulseAudio
// with an isolated PULSE_RUNTIME_PATH (sharing /tmp's autospawn lock
// with the desktop server stalled sound), and KillMode=mixed signals only
// the server so clients see a clean shutdown instead of reconnecting.
// Firefox touch-caret policies and pvm-xinput.c compilation run inside
// `xpra-start.py --pvm-prep` to keep this SSH command script under 6 KB.
func appServerScript(silence, keyring string, gpu bool) string {
	opts := append(xpraServerOpts(), "--dbus-launch=no", "--exit-with-children=no")
	xvnc, xvncEnv, xvncOpt := xpraXServer(appDisplay, "1920x1080", gpu)
	return `set -e
loginctl show-user "$USER" -p Linger 2>/dev/null | grep -qx Linger=yes || sudo -n loginctl enable-linger "$USER"
d="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/pvm"
mkdir -p "$d"
chmod 700 "$d"
IFS= read -r secret
IFS= read -r keyring_pw
(umask 077; printf %s "$secret" > "$d/xpra.secret")
while IFS= read -r line && [ "$line" != '` + appKeyringEnd + `' ]; do printf '%s\n' "$line"; done > "$d/keyring.py"
while IFS= read -r line && [ "$line" != '` + appXInputEnd + `' ]; do printf '%s\n' "$line"; done > "$d/pvm-xinput.c"
cat > "$d/xpra-start.py"
printf %s ` + shellQuote(silence) + ` > "$d/audio-silence"
env="DISPLAY=` + appDisplay + ` XDG_CURRENT_DESKTOP=XFCE"
command -v pulseaudio >/dev/null && env="$env PULSE_SERVER=unix:${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/xpra/` + strings.TrimPrefix(appDisplay, ":") + `/pulse/native"
dbus-update-activation-environment --systemd $env 2>/dev/null || systemctl --user set-environment $env
systemctl --user reset-failed xdg-desktop-portal.service xdg-desktop-portal-gtk.service >/dev/null 2>&1 || true
keyring=` + shellQuote(keyring) + `
` + appKeyringScript() + `tso=$(python3 "$d/xpra-start.py" --pvm-prep "$d" 2>/dev/null || true)
if ! systemctl --user is-active --quiet ` + appServerUnit + `; then
  systemctl --user reset-failed ` + appServerUnit + ` >/dev/null 2>&1 || true
  rm -f "$d/xpra.sock"
` + xvnc + `  systemd-run --user --quiet --collect --unit=` + appServerUnit + ` -p KillMode=mixed -E DISPLAY=` + appDisplay + ` -E "XPRA_AUDIO_COMMAND=python3 $d/xpra-start.py" -E "PULSE_RUNTIME_PATH=$(dirname "$d")/xpra/` + strings.TrimPrefix(appDisplay, ":") + `/pulse"` + xvncEnv + ` -- env -u PULSE_SERVER python3 "$d/xpra-start.py" start ` + appDisplay + ` --bind="$d/xpra.sock,auth=file:filename=$d/xpra.secret"` + xvncOpt + ` ` + strings.Join(opts, " ") + `
fi
up=
for i in $(seq 1 300); do
  if [ -S "$d/xpra.sock" ] && DISPLAY=` + appDisplay + ` xset q >/dev/null 2>&1; then up=1; break; fi
  systemctl --user is-active --quiet ` + appServerUnit + ` || break
  sleep 0.1
done
if [ -z "$up" ]; then
  echo "xpra server did not come up:" >&2
  journalctl --user -u ` + appServerUnit + ` -n 30 --no-pager >&2 || true
  exit 1
fi
` + appSnapAudio(appDisplay)
}

// appKeyringScript unlocks the VM's Secret Service keyring before any app
// starts, unless keyring is off. Without gnome-keyring or python3-gi the
// unlock script cannot run and apps would store keys elsewhere or in
// plain text, so it installs them or stops instead of skipping the unlock.
func appKeyringScript() string {
	return `if [ "$keyring" != off ]; then
  km() { ! command -v gnome-keyring-daemon >/dev/null 2>&1 || ! python3 -c 'import gi' >/dev/null 2>&1; }
  if km && command -v apt-get >/dev/null 2>&1; then
    ` + aptInstall("gnome-keyring python3-gi") + ` || true
  fi
  if km; then
    echo "--keyring $keyring needs gnome-keyring and python3-gi in the vm, and pvm could not install them; install them there or use --keyring off" >&2
    exit 1
  fi
  rc=0
  printf %s "$keyring_pw" | python3 "$d/keyring.py" "$keyring" || rc=$?
  if [ "$rc" = 3 ]; then
    echo "the login keyring in the vm has a password pvm did not set, so pvm leaves it locked and starts no app; keep it with --keyring off, or move ~/.local/share/keyrings/login.keyring away in the vm for pvm to make a new one (the secrets in it are lost)" >&2
    exit 3
  elif [ "$rc" != 0 ]; then
    echo "could not unlock the keyring, so no app starts: apps would fall back to another key and lose their sign-in" >&2
    exit 1
  fi
fi
`
}

// appSnapAudio routes the sound of snap apps through the Xpra server on
// display. Their launcher, as Ubuntu's Firefox's does, points them at the
// session's PulseAudio, whatever PULSE_SERVER says, and that one has only a
// null sink: their sound went nowhere. Tunnels from it to the server's
// PulseAudio, made its default sink and source, carry their sound to the
// host and the host's microphone to them; other apps keep going to the
// server's PulseAudio directly. Streams already playing move to the
// tunnel. A tunnel unloads itself when the server goes away, so this runs
// whenever the server is checked; with the app and the desktop server
// both running, the one checked last gets the sound. Sound is not worth
// failing an app for.
func appSnapAudio(display string) string {
	n := strings.TrimPrefix(display, ":")
	return `r="${XDG_RUNTIME_DIR:-/run/user/$(id -u)}"
xp="$r/xpra/` + n + `/pulse/native"
sp="--server=unix:$r/pulse/native"
if command -v pactl >/dev/null && [ -S "$r/pulse/native" ]; then
  for i in $(seq 1 50); do [ -S "$xp" ] && break; sleep 0.1; done
  mods=$(pactl $sp list short modules 2>/dev/null || true)
  printf '%s\n' "$mods" | grep -q "module-tunnel-sink	server=unix:$xp " ||
    pactl $sp load-module module-tunnel-sink "server=unix:$xp" sink_name=pvm-xpra-` + n + ` >/dev/null 2>&1 || true
  printf '%s\n' "$mods" | grep -q "module-tunnel-source	server=unix:$xp " ||
    pactl $sp load-module module-tunnel-source "server=unix:$xp" source=Xpra-Mic-Source source_name=pvm-xpra-mic-` + n + ` >/dev/null 2>&1 || true
  pactl $sp set-default-sink pvm-xpra-` + n + ` >/dev/null 2>&1 || true
  pactl $sp set-default-source pvm-xpra-mic-` + n + ` >/dev/null 2>&1 || true
  for i in $(pactl $sp list short sink-inputs 2>/dev/null | cut -f1); do
    pactl $sp move-sink-input "$i" pvm-xpra-` + n + ` >/dev/null 2>&1 || true
  done
fi
`
}

// webappProfile writes the shared web app profile: no tab strip, toolbar
// or first-run pages, and links that open a new tab open a new window,
// because tabs are hidden. Popups, marked popup-window by Firefox, keep
// their read-only address bar, so a sign-in window shows where it is.
// The snap's AppArmor profile denies Firefox hidden directories in the
// home, so it could not lock a profile under ~/.local: a second Firefox
// did not find the running one and stopped at "Firefox is already
// running". With the snap the profile lives in the snap's own directory,
// and one made before moves there with its logins.
func webappProfile(reduced bool) string {
	motion := "0"
	if reduced {
		motion = "1"
	}
	return strings.Replace(webappProfileScript, "@MOTION@", motion, 1)
}

// the snap's Firefox keeps its own GTK settings, so the profile says
// whether to reduce motion itself
const webappProfileScript = `profile="$HOME/.local/share/pvm/webapps/profile"
if [ -e /snap/bin/firefox ]; then
  old=$profile
  profile="$HOME/snap/firefox/common/pvm-webapps"
  if [ -d "$old" ] && [ ! -e "$profile" ]; then
    mkdir -p "${profile%/*}"
    mv "$old" "$profile"
  fi
fi
mkdir -p "$profile/chrome"
cat > "$profile/user.js" <<'EOF'
user_pref("toolkit.legacyUserProfileCustomizations.stylesheets", true);
user_pref("browser.sessionstore.resume_from_crash", false);
user_pref("browser.startup.homepage_override.mstone", "ignore");
user_pref("browser.aboutwelcome.enabled", false);
user_pref("browser.shell.checkDefaultBrowser", false);
user_pref("datareporting.policy.dataSubmissionEnabled", false);
user_pref("toolkit.telemetry.reportingpolicy.firstRun", false);
user_pref("app.update.auto", false);
user_pref("browser.preonboarding.enabled", false);
user_pref("termsofuse.bypassNotification", true);
user_pref("datareporting.policy.dataSubmissionPolicyBypassNotification", true);
user_pref("browser.link.open_newwindow", 2);
user_pref("dom.w3c_touch_events.enabled", 1);
user_pref("layout.accessiblecaret.enabled_on_touch", true);
user_pref("layout.accessiblecaret.use_long_tap_injector", true);
user_pref("ui.prefersReducedMotion", @MOTION@);
EOF
cat > "$profile/chrome/userChrome.css" <<'EOF'
#TabsToolbar, #PersonalToolbar { visibility: collapse !important; }
#star-button-box { display: none !important; }
:root:not([popup-window]) #nav-bar { visibility: collapse !important; }
EOF
`

// webappWindows lists the shared Firefox's browser windows.
const webappWindows = `webapp_windows() { wmctrl -lx 2>/dev/null | awk '$3 == "Navigator.` + webappClass + `" {print $1}' | sort; }
`

// webappLaunchScript opens a URL as a new window of the VM's shared
// Firefox, starting it if needed, and prints the window as WINDOW=<id>.
func webappLaunchScript(a *appRecord, reduced bool) string {
	return webappLaunchScriptScaled(a, reduced, 96)
}

func webappLaunchScriptScaled(a *appRecord, reduced bool, guestDPI int) string {
	url := shellQuote(a.URL)
	kiosk := ""
	if a.Kiosk {
		kiosk = `wmctrl -i -r "$win" -b add,fullscreen
`
	}
	dpiMerge := ""
	if guestDPI > 0 && guestDPI != 96 {
		dpiMerge = fmt.Sprintf("printf 'Xft.dpi: %d\\n' | xrdb -merge 2>/dev/null || true\n", guestDPI)
	}
	return `set -e
if ! command -v firefox >/dev/null 2>&1; then
  echo "NOT_INSTALLED"
  exit 3
fi
` + snapPlugsFirst("firefox") + `export DISPLAY=` + appDisplay + ` XAUTHORITY=` + appXauthority + `
` + dpiMerge + webappProfile(reduced) + webappWindows + `before=$(mktemp)
webapp_windows > "$before"
if systemctl --user is-active --quiet ` + webappUnit + `; then
  firefox --profile "$profile" --new-window ` + url + ` >/dev/null 2>&1
else
  systemctl --user reset-failed ` + webappUnit + ` >/dev/null 2>&1 || true
  systemd-run --user --quiet --collect --unit=` + webappUnit + ` ` + appXEnv + ` -- firefox --profile "$profile" --class ` + webappClass + ` --name ` + webappClass + ` ` + url + `
fi
win=
for i in $(seq 1 300); do
  win=$(webapp_windows | grep -vxF -f "$before" | head -1 || true)
  [ -n "$win" ] && break
  sleep 0.1
done
rm -f "$before"
if [ -z "$win" ]; then
  echo "no firefox window appeared:" >&2
  journalctl --user -u ` + webappUnit + ` -n 30 --no-pager >&2 || true
  exit 1
fi
` + kiosk + `echo "WINDOW=$win"
`
}

// appStopScript stops apps: their units, and the windows of web apps.
// The shared Firefox stops once no web app is left.
func appStopScript(stop []appRecord, webappsLeft bool) string {
	var units, wins []string
	for _, a := range stop {
		units = append(units, appUnitPrefix+a.ID)
		if a.Window != "" {
			wins = append(wins, shellQuote(a.Window))
		}
	}
	script := "stop_units() { for u in \"$@\"; do if systemctl --user is-active --quiet \"$u\"; then systemctl --user stop \"$u\"; fi; done; }\n"
	script += "stop_units " + strings.Join(units, " ") + "\n"
	if len(wins) > 0 {
		script += "for w in " + strings.Join(wins, " ") + "; do DISPLAY=" + appDisplay + ` wmctrl -i -c "$w" 2>/dev/null || true; done` + "\n"
	}
	if !webappsLeft {
		script += "stop_units " + webappUnit + "\n"
	}
	return script
}

// appNoCSD sets nocsd to the systemd-run option that preloads
// gtk3-nocsd, so GTK apps leave their title bar and minimize, maximize
// and close buttons to the host window manager, like Firefox does. The
// library is libgtk3-nocsd.so.0 up to version 3 and libgtk-nocsd.so.0
// after; without either, apps keep drawing their own.
const appNoCSD = `nocsd=
for lib in libgtk-nocsd.so.0 libgtk3-nocsd.so.0; do
  if /sbin/ldconfig -p | grep -q "^[[:space:]]*$lib "; then nocsd="-E LD_PRELOAD=$lib"; break; fi
done
`

// appChromium sets chromium when the program is a Chromium build, such
// as Electron apps and Chrome, which ship V8's startup snapshot next to
// the binary, and then gpu and gpuenv to the options and environment of
// the gpu setting. off is --disable-gpu: without a GPU
// Chromium would emulate OpenGL in software and then composite, which is
// slower than its plain software drawing; resizing, scrolling and hover
// lagged. gl is ANGLE on the virgl GPU's OpenGL. virgl offers OpenGL
// 2.1 and Chromium's GPU process needs 3.3, so Mesa claims 3.3 for the
// app alone, as Firefox broke with that claim. ANGLE on the GPU's OpenGL
// ES 3.1 drew windows that reached the X server black.
//
// Without the virgl GPU, gl draws in software instead and prints
// appGPUSoftware, so that the app starts and pvm says why it draws in
// software. A launcher script that execs Chromium is not recognized.
func appChromium(gpu string, virgl bool) string {
	return appChromiumScaled(gpu, virgl, 1)
}

func appChromiumScaled(gpu string, virgl bool, guestScale float64) string {
	need := ""
	if gpu != "off" && !virgl {
		gpu, need = "off", `  echo "`+appGPUSoftware+`"
`
	}
	opts := map[string]string{
		"off": `gpu=--disable-gpu`,
		"gl":  `gpu="--use-gl=angle --use-angle=gl" gpuenv="-E MESA_GL_VERSION_OVERRIDE=3.3COMPAT -E MESA_GLSL_VERSION_OVERRIDE=330"`,
	}[gpu]
	scaleOpt := ""
	if guestScale > 1 {
		scaleOpt = `  gpu="$gpu --force-device-scale-factor=` + strconv.FormatFloat(guestScale, 'f', -1, 64) + `"
`
	}
	return `chromium= gpu= gpuenv=
bin=$(readlink -f "$(command -v "$1")")
if [ -f "${bin%/*}/v8_context_snapshot.bin" ]; then
  chromium=1
` + need + `  ` + opts + `
  gpu="$gpu --touch-events=enabled --touch-selection-strategy=direction --enable-features=TouchTextEditingRedesign"
` + scaleOpt + `fi
`
}

// appGPUSoftware is the line the launch script prints when a Chromium app
// set to draw on the virgl GPU draws in software, as the VM has none.
const appGPUSoftware = "GPU_SOFTWARE"

// appRenderUnpinned is the line the launch script prints when it was to
// limit a Chromium app's renderers and found none.
const appRenderUnpinned = "RENDER_UNPINNED"

// appRenderPin defines pin_render, which puts the zygotes and renderers
// of the app's unit on vCPUs 0 to n-1, every thread of them. Renderers
// fork from the zygotes and inherit it; the browser, GPU and utility
// processes keep every vCPU, and so do programs the app runs, such as
// Claude Desktop's Claude Code. Software drawing on many vCPUs was slower
// under WHPX, where vCPU exits are costly, than on a few.
func appRenderPin(unit string, n int) string {
	return `pin_render() {
  cg=/sys/fs/cgroup$(systemctl --user show -p ControlGroup --value ` + unit + `)
  pinned=
  for p in $(cat "$cg/cgroup.procs" 2>/dev/null); do
    case " $(tr '\0' ' ' < "/proc/$p/cmdline" 2>/dev/null) " in
      *" --type=zygote "*|*" --type=renderer "*) taskset -a -p -c 0-` + strconv.Itoa(n-1) + ` "$p" >/dev/null 2>&1 && pinned=1 ;;
    esac
  done
  [ -n "$pinned" ]
}
`
}

// Lines the launch script prints about the working directory.
const (
	appCwdFallback = "CWD_FALLBACK"
	appCwdMissing  = "NO_WORKSPACE"
)

// appWorkDir sets dir to cwd. A sync workspace may not have every host
// folder yet, so a missing cwd falls back to root and says so on stdout;
// without root the app does not start.
func appWorkDir(cwd, root string) string {
	return `dir=` + shellQuote(cwd) + `
if [ ! -d "$dir" ]; then
  dir=` + shellQuote(root) + `
  if [ ! -d "$dir" ]; then
    echo "` + appCwdMissing + `"
    exit 4
  fi
  echo "` + appCwdFallback + `"
fi
`
}

// appLaunchScript starts app as a user unit on the Xpra display and fails
// if it exits within the first seconds; web apps go to webappLaunchScript.
// A command starts in cwd when one is given.
// A Chromium app's renderers are limited to renderCPUs vCPUs when the VM
// has more; 0 is no limit. gpu is how a Chromium app draws (off or gl),
// and virgl whether the VM has the virgl GPU.
func appScaleSetup(guestScale float64, guestDPI int) (dpiCmd, unitEnv string) {
	if guestDPI > 0 && guestDPI != 96 {
		dpiCmd = fmt.Sprintf("printf 'Xft.dpi: %d\\n' | DISPLAY=%s XAUTHORITY=%s xrdb -merge 2>/dev/null || true\n", guestDPI, appDisplay, appXauthority)
	}
	if guestScale > 1 {
		s := strconv.FormatFloat(guestScale, 'f', -1, 64)
		// Qt multiplies Xft.dpi by QT_SCALE_FACTOR unless QT_FONT_DPI is pinned to 96.
		// GTK3/GTK4 already reads Xft.dpi / Xft/DPI (set above and by Xpra on attach),
		// so fractional scales leave GDK_DPI_SCALE unset to avoid double-scaling fonts;
		// at 2x, GDK_SCALE=2 doubles widgets/icons while GDK_DPI_SCALE=0.5 keeps logical
		// font DPI at 96 (96 * 2 = 192 device DPI).
		if guestScale == 2 {
			unitEnv = " -E GDK_SCALE=2 -E GDK_DPI_SCALE=0.5 -E QT_AUTO_SCREEN_SCALE_FACTOR=0 -E QT_FONT_DPI=96 -E QT_SCALE_FACTOR=2"
		} else {
			unitEnv = " -E QT_AUTO_SCREEN_SCALE_FACTOR=0 -E QT_FONT_DPI=96 -E QT_SCALE_FACTOR=" + s
		}
	}
	return dpiCmd, unitEnv
}

func appLaunchScript(a *appRecord, cwd, root string, renderCPUs int, gpu string, virgl, reduced bool) string {
	return appLaunchScriptScaled(a, cwd, root, renderCPUs, gpu, virgl, reduced, 1, 96)
}

func appLaunchScriptScaled(a *appRecord, cwd, root string, renderCPUs int, gpu string, virgl, reduced bool, guestScale float64, guestDPI int) string {
	if a.Kind == "url" {
		return webappLaunchScriptScaled(a, reduced, guestDPI)
	}
	unit := appUnitPrefix + a.ID
	workDir, workDirOpt := "", ""
	if cwd != "" {
		workDir, workDirOpt = appWorkDir(cwd, root), ` --working-directory="$dir"`
	}
	pin, pinWait, pinAgain := "", "", ""
	if renderCPUs > 0 {
		// the zygotes are pinned as soon as they show, before most
		// renderers fork; a renderer forked before that is pinned after
		pin = appRenderPin(unit, renderCPUs) + `limit=
[ -n "$chromium" ] && [ "$(nproc)" -gt ` + strconv.Itoa(renderCPUs) + ` ] && limit=1
`
		pinWait = `if [ -n "$limit" ]; then
  for i in $(seq 1 50); do pin_render && break; sleep 0.2; done
fi
`
		pinAgain = `if [ -n "$limit" ] && ! pin_render; then echo "` + appRenderUnpinned + `"; fi
`
	}
	words := make([]string, len(a.Argv))
	for i, w := range a.Argv {
		words[i] = shellQuote(w)
	}
	extraDirArg := ""
	if cwd != "" && len(a.Argv) == 1 && path.Base(a.Argv[0]) == "thunar" {
		// Thunar hands off to a running daemon over D-Bus without inheriting cwd.
		extraDirArg = ` "$dir"`
	}
	dpiCmd, scaleEnv := appScaleSetup(guestScale, guestDPI)
	return `set -e
set -- ` + strings.Join(words, " ") + `
if ! command -v "$1" >/dev/null 2>&1; then
  echo "NOT_INSTALLED"
  exit 3
fi
` + dpiCmd + workDir + appNoCSD + appChromiumScaled(gpu, virgl, guestScale) + appMotion(reduced) + pin + `prog=$1
shift
` + snapPlugsFirst("${prog##*/}") + `systemctl --user reset-failed ` + unit + ` >/dev/null 2>&1 || true
before=$(DISPLAY=` + appDisplay + ` wmctrl -l 2>/dev/null | awk '{print $1}')
systemd-run --user --quiet --collect --unit=` + unit + workDirOpt + ` ` + appXEnv + scaleEnv + ` $nocsd $gpuenv -- "$prog" $gpu $motion "$@"` + extraDirArg + `
` + pinWait + `# up to 2 s for a new window. An app that ends without one failed; one
# that hands its window to a running instance, as Thunar does, ends with
# one, and a unit that ended is gone (--collect) with its exit status.
win=
for i in $(seq 1 30); do
  if DISPLAY=` + appDisplay + ` wmctrl -l 2>/dev/null | before="$before" awk 'BEGIN {n = split(ENVIRON["before"], w, "\n"); for (i = 1; i <= n; i++) old[w[i]] = 1} !($1 in old) {f = 1} END {exit !f}'; then
    win=1
    break
  fi
  sleep 0.05
done
if [ -z "$win" ] && ! systemctl --user is-active --quiet ` + unit + `; then
  echo "app exited right away:" >&2
  journalctl --user -u ` + unit + ` -n 30 --no-pager >&2 || true
  exit 1
fi
` + pinAgain
}

// appID derives an id from the command or URL when none is given.
func appID(req *appStartRequest) string {
	base := ""
	if req.URL != "" {
		if u, err := url.Parse(req.URL); err == nil {
			base = strings.TrimPrefix(u.Hostname(), "www.")
		}
	} else if len(req.Argv) > 0 {
		base = path.Base(req.Argv[0])
	}
	var b strings.Builder
	for _, r := range strings.ToLower(base) {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9':
			b.WriteRune(r)
		case b.Len() > 0 && !strings.HasSuffix(b.String(), "-"):
			b.WriteByte('-')
		}
	}
	id := strings.Trim(b.String(), "-")
	if len(id) > 24 {
		id = strings.Trim(id[:24], "-")
	}
	if id == "" {
		id = "app"
	}
	return id
}

func validateAppRequest(req *appStartRequest) error {
	if (req.URL == "") == (len(req.Argv) == 0) {
		return fmt.Errorf("give either a URL or a command")
	}
	if req.URL != "" {
		u, err := url.Parse(req.URL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
			return fmt.Errorf("invalid URL %q: want http:// or https://", req.URL)
		}
	}
	for _, w := range req.Argv {
		if strings.ContainsRune(w, 0) {
			return fmt.Errorf("command arguments must not contain NUL")
		}
	}
	if len(req.Argv) > 0 && req.Argv[0] == "" {
		return fmt.Errorf("empty command")
	}
	if req.ID != "" && !appIDRe.MatchString(req.ID) {
		return fmt.Errorf("invalid app name %q: lowercase letters, digits and -, at most 32", req.ID)
	}
	if req.Kiosk && req.URL == "" {
		return fmt.Errorf("--kiosk applies to URLs only")
	}
	if req.HostScale != 0 && (math.IsNaN(req.HostScale) || math.IsInf(req.HostScale, 0) || req.HostScale < 0.5 || req.HostScale > 4) {
		return fmt.Errorf("invalid host_scale %v", req.HostScale)
	}
	return validateAppCwd(req)
}

// validateAppCwd accepts a workspace's guest root and a directory in it.
// Host folder names end up in cwd, so spaces and non-ASCII are allowed.
func validateAppCwd(req *appStartRequest) error {
	if req.Cwd == "" && req.CwdRoot == "" {
		return nil
	}
	if req.URL != "" {
		return fmt.Errorf("cwd applies to commands only")
	}
	id, ok := strings.CutPrefix(req.CwdRoot, workspace.GuestRoot+"/")
	if !ok || workspace.ValidID(id) != nil {
		return fmt.Errorf("invalid cwd_root %q: want %s/<workspace>", req.CwdRoot, workspace.GuestRoot)
	}
	if req.Cwd != req.CwdRoot && !strings.HasPrefix(req.Cwd, req.CwdRoot+"/") {
		return fmt.Errorf("invalid cwd %q: not inside %s", req.Cwd, req.CwdRoot)
	}
	if req.Cwd != path.Clean(req.Cwd) || strings.ContainsFunc(req.Cwd, unicode.IsControl) {
		return fmt.Errorf("invalid cwd %q: want a clean path without control characters", req.Cwd)
	}
	return nil
}

func (s *Server) appVM(w http.ResponseWriter, name string) (*vm.Spec, bool) {
	spec, err := s.getSpec(name)
	if err != nil {
		writeErr(w, 404, err)
		return nil, false
	}
	if spec.Role == "gateway" || spec.ClusterID == 0 {
		writeErr(w, 400, fmt.Errorf("vm %s is not a cluster vm", name))
		return nil, false
	}
	if st, err := s.instance(spec).Running(); err != nil {
		writeErr(w, 500, err)
		return nil, false
	} else if st == nil {
		writeErr(w, 409, fmt.Errorf("vm %s is not running; run `pvm start %s`", name, name))
		return nil, false
	}
	return spec, true
}

// ensureAppServer installs and starts the VM's Xpra server. virglX reports
// whether the X server runs on Xtigervnc with DRI3 (false when the VM has
// no virgl GPU or its TigerVNC lacks -rendernode).
func (s *Server) ensureAppServer(ctx context.Context, spec *vm.Spec, st *appState) (virglX bool, fallbackNote string, err error) {
	if out, err := s.guestRunCtx(ctx, spec, appInstallScript(false)); err != nil {
		return false, "", fmt.Errorf("install xpra in %s: %v%s", spec.Name, err, indentOutput(out))
	}
	virglX = spec.Virgl
	if spec.Virgl {
		out, err := s.guestRunCtx(ctx, spec, appGPUScript(spec.Name))
		if err != nil {
			return false, "", fmt.Errorf("set up the virgl GPU in %s: %v%s", spec.Name, err, indentOutput(out))
		}
		if hasLine(out, appGPUNoRenderNode) {
			virglX = false
			fallbackNote = fmt.Sprintf("%s draws in software on Xvfb because its TigerVNC is older than 1.14 (turn off the unused virgl GPU with `pvm qemu use --vm %s --no-virgl`)", spec.Name, spec.Name)
		}
	}
	_, secret, err := s.appSecret(spec.Name)
	if err != nil {
		return false, "", err
	}
	keyring, keyringPassword := st.Keyring, ""
	if keyring == "" {
		keyring = "off"
	}
	if keyring != "off" {
		if _, keyringPassword, err = s.appKeyringSecret(spec.Name); err != nil {
			return false, "", err
		}
	}
	out, err := s.guestRunInputCtx(ctx, spec, appServerScript(st.audioSilence(), keyring, virglX), appServerInput(secret, keyringPassword))
	if err != nil {
		return false, "", fmt.Errorf("start xpra server in %s: %v%s", spec.Name, err, indentOutput(out))
	}
	s.syncPasskeyBridge(spec)
	return virglX, fallbackNote, nil
}

// ensureAppForward starts the host listener for the VM's Xpra server.
func (s *Server) ensureAppForward(spec *vm.Spec, port int) (*streamForward, error) {
	s.apps.mu.Lock()
	f := s.apps.fwd[spec.Name]
	s.apps.mu.Unlock()
	if f != nil {
		return f, nil
	}
	target := "xpra:" + strconv.Itoa(spec.GuestUID)
	f, err := s.startStreamForward(spec.Name, target, "127.0.0.1", port)
	if err != nil && port != 0 {
		f, err = s.startStreamForward(spec.Name, target, "127.0.0.1", 0)
	}
	if err != nil {
		return nil, err
	}
	s.apps.mu.Lock()
	if s.apps.fwd == nil {
		s.apps.fwd = make(map[string]*streamForward)
	}
	s.apps.fwd[spec.Name] = f
	s.apps.mu.Unlock()
	return f, nil
}

func (s *Server) stopAppForward(name string) {
	s.apps.mu.Lock()
	f := s.apps.fwd[name]
	delete(s.apps.fwd, name)
	delete(s.apps.pending, name)
	s.apps.mu.Unlock()
	if f != nil {
		f.Close()
	}
}

// closeAppClients stops the VM's Xpra server before the VM goes down. The
// server tells attached clients that it shuts down, and they exit; they
// would otherwise keep reconnecting to a VM that is gone, with a window
// left on the host.
func (s *Server) closeAppClients(spec *vm.Spec) {
	s.stopPasskeyBridge(spec.Name)
	s.closeDesktopXpra(spec)
	s.apps.mu.Lock()
	f := s.apps.fwd[spec.Name]
	s.apps.mu.Unlock()
	if f == nil {
		return
	}
	if run, err := s.instance(spec).Running(); err == nil && run != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if out, err := s.guestRunCtx(ctx, spec, "if systemctl --user is-active --quiet "+appServerUnit+"; then systemctl --user stop "+appServerUnit+"; fi"); err != nil {
			log.Printf("stop xpra server in %s: %v%s", spec.Name, err, indentOutput(out))
		}
	}
	s.stopAppForward(spec.Name)
}

// recoverAppForwards restores the listeners of VMs with apps on their
// recorded ports, so attached clients reconnect after a daemon restart.
func (s *Server) recoverAppForwards(specs []*vm.Spec) {
	for _, spec := range specs {
		s.syncPasskeyBridge(spec)
		st, err := s.loadAppState(spec.Name)
		if err != nil || st.Port == 0 || len(st.Apps) == 0 {
			continue
		}
		if _, err := s.ensureAppForward(spec, st.Port); err != nil {
			log.Printf("app %s: restore listener on %d: %v", spec.Name, st.Port, err)
		}
	}
}

// attachInfo reports whether a client is attached, and with reserve, when
// none is, reserves the start of one for the caller. force reports none.
// An app start does not reserve: pvm app asks for a client before the
// app, and pvm app --no-attach starts none.
func (s *Server) attachInfo(spec *vm.Spec, st *appState, f *streamForward, force, reserve bool) (appAttach, error) {
	pw, _, err := s.appSecret(spec.Name)
	if err != nil {
		return appAttach{}, err
	}
	s.apps.mu.Lock()
	defer s.apps.mu.Unlock()
	connected := !force && (f.active.Load() > 0 || time.Since(s.apps.pending[spec.Name]) < appAttachGrace)
	if !connected && reserve {
		if s.apps.pending == nil {
			s.apps.pending = make(map[string]time.Time)
		}
		s.apps.pending[spec.Name] = time.Now()
	}
	return appAttach{Port: f.port(), PasswordFile: pw, Title: "@title@ [" + spec.Name + "]", Clipboard: st.clipboard(), Drop: st.Drop, Notifications: st.Notifications, Audio: st.audio(), Scale: st.scale(), Touch: st.touch(), Connected: connected}, nil
}

func (s *Server) handleAppStart(w http.ResponseWriter, r *http.Request) {
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.powerHold(spec.Name, holdApp, reasonApp)
	var req appStartRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	if err := validateAppRequest(&req); err != nil {
		writeErr(w, 400, err)
		return
	}
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Minute)
	defer cancel()
	running := s.appUnitsActive(ctx, spec, st.Apps)
	st.Apps = slices.DeleteFunc(st.Apps, func(a appRecord) bool { return running != nil && !running[a.ID] })
	id := req.ID
	if id == "" {
		id = appID(&req)
		for n := 2; slices.ContainsFunc(st.Apps, func(a appRecord) bool { return a.ID == id }); n++ {
			id = fmt.Sprintf("%s-%d", appID(&req), n)
		}
	} else if slices.ContainsFunc(st.Apps, func(a appRecord) bool { return a.ID == id }) {
		writeErr(w, 409, fmt.Errorf("app %s already runs in %s; stop it with `pvm app stop %s %s`", id, spec.Name, spec.Name, id))
		return
	}
	kind := "cmd"
	if req.URL != "" {
		kind = "url"
	}
	rec := appRecord{ID: id, Kind: kind, Argv: req.Argv, URL: req.URL, Kiosk: req.Kiosk, Created: time.Now().UTC()}
	virglX, fallbackNote, err := s.ensureAppServer(ctx, spec, st)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	// record first, so a failure below is rolled back from a known state
	st.Apps = append(st.Apps, rec)
	if err := s.saveAppState(spec.Name, st); err != nil {
		writeErr(w, 500, err)
		return
	}
	rollback := func() {
		st.Apps = slices.DeleteFunc(st.Apps, func(a appRecord) bool { return a.ID == id })
		s.guestRunCtx(context.Background(), spec, appStopScript([]appRecord{rec}, st.hasWebapps()))
		if err := s.saveAppState(spec.Name, st); err != nil {
			log.Printf("app %s/%s: roll back record: %v", spec.Name, id, err)
		}
	}
	hs := req.HostScale
	if hs <= 0 {
		hs = hostdpi.DisplayScale()
	}
	guestScale, guestDPI := hostdpi.GuestScale(hs, st.scale())
	out, err := s.guestRunCtx(ctx, spec, appLaunchScriptScaled(&rec, req.Cwd, req.CwdRoot, st.renderCPUs(), st.gpu(), virglX, s.reducedMotion(spec, st), guestScale, guestDPI))
	if err != nil {
		rollback()
		if hasLine(out, appCwdMissing) {
			writeErr(w, 400, fmt.Errorf("%s is not in %s", req.CwdRoot, spec.Name))
			return
		}
		if strings.Contains(out, "NOT_INSTALLED") {
			prog := rec.Argv
			if kind == "url" {
				prog = []string{"firefox"}
			}
			if id, ok := s.catalogAppFor(prog[0]); ok {
				writeErr(w, 400, fmt.Errorf("%s is not installed in %s; install it with `pvm app install %s %s`", prog[0], spec.Name, spec.Name, id))
				return
			}
			writeErr(w, 400, fmt.Errorf("%s is not installed in %s; install it first, e.g. `pvm exec %s sudo apt-get install -y %s`", prog[0], spec.Name, spec.Name, path.Base(prog[0])))
			return
		}
		if plugs := snapUnconnected(out); len(plugs) > 0 {
			writeErr(w, 400, snapPlugsError(spec.Name, plugs))
			return
		}
		writeErr(w, 500, fmt.Errorf("start %s: %v%s", id, err, indentOutput(out)))
		return
	}
	if kind == "url" {
		win, ok := webappWindow(out)
		if !ok {
			rollback()
			writeErr(w, 500, fmt.Errorf("start %s: no window id in %q", id, strings.TrimSpace(out)))
			return
		}
		rec.Window = win
		st.Apps[len(st.Apps)-1].Window = win
		if err := s.saveAppState(spec.Name, st); err != nil {
			rollback()
			writeErr(w, 500, err)
			return
		}
	}
	f, err := s.ensureAppForward(spec, st.Port)
	if err != nil {
		rollback()
		writeErr(w, 500, err)
		return
	}
	if st.Port != f.port() {
		st.Port = f.port()
		if err := s.saveAppState(spec.Name, st); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	att, err := s.attachInfo(spec, st, f, false, false)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	note := ""
	if hasLine(out, appCwdFallback) {
		note = fmt.Sprintf("%s is not in the vm; starting in %s", req.Cwd, req.CwdRoot)
	}
	if fallbackNote != "" {
		if note != "" {
			note += "; "
		}
		note += fallbackNote
	} else if hasLine(out, appGPUSoftware) {
		gpuNote := fmt.Sprintf("%s draws in software: %s has no virgl GPU", rec.Argv[0], spec.Name)
		if spec.VirglNext {
			gpuNote += " until its next start"
		} else {
			gpuNote += fmt.Sprintf("; give it one from its next start with `pvm qemu use --vm %s --virgl`", spec.Name)
		}
		if note != "" {
			note += "; "
		}
		note += gpuNote
	}
	if hasLine(out, appRenderUnpinned) {
		log.Printf("app %s/%s: no Chromium renderer found to limit to %d vCPUs", spec.Name, id, st.renderCPUs())
	}
	writeJSON(w, 201, appStartResponse{App: appView{VM: spec.Name, appRecord: rec, State: "running"}, Attach: att, Note: note})
}

func hasLine(out, line string) bool {
	return slices.Contains(strings.Split(strings.ReplaceAll(out, "\r", ""), "\n"), line)
}

// appUnitsActive returns which apps run, or nil when it cannot tell: an
// app with its own unit runs while the unit is active, a web app while
// its window exists in the shared Firefox.
func (s *Server) appUnitsActive(ctx context.Context, spec *vm.Spec, apps []appRecord) map[string]bool {
	out, err := s.guestRunCtx(ctx, spec, "systemctl --user list-units --no-legend --plain --state=active '"+appUnitPrefix+"*' 2>/dev/null || true; echo ---; "+webappWindows+"DISPLAY="+appDisplay+" webapp_windows")
	if err != nil {
		return nil
	}
	units, wins, _ := strings.Cut(out, "---")
	active := map[string]bool{}
	for _, l := range strings.Split(units, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if id, ok := strings.CutPrefix(strings.TrimSuffix(f[0], ".service"), appUnitPrefix); ok {
			active[id] = true
		}
	}
	open := strings.Fields(wins)
	for _, a := range apps {
		if a.Window != "" && slices.Contains(open, a.Window) {
			active[a.ID] = true
		}
	}
	return active
}

// webappWindow reads the WINDOW= line of webappLaunchScript.
func webappWindow(out string) (string, bool) {
	for _, l := range strings.Split(out, "\n") {
		if w, ok := strings.CutPrefix(strings.TrimSpace(l), "WINDOW="); ok && strings.HasPrefix(w, "0x") {
			return w, true
		}
	}
	return "", false
}

func (st *appState) hasWebapps() bool {
	return slices.ContainsFunc(st.Apps, func(a appRecord) bool { return a.Kind == "url" })
}

// listApps reports a VM's apps and its installed catalog apps. Exited
// apps are reported once and then dropped from the record. A running VM
// is asked which catalog apps it has, so one installed with the image or
// by hand counts too; a stopped one answers with what was last seen.
func (s *Server) listApps(ctx context.Context, spec *vm.Spec) ([]appView, []string, error) {
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return nil, nil, err
	}
	run, err := s.instance(spec).Running()
	up := err == nil && run != nil
	changed := false
	if up {
		if out, err := s.guestRunCtx(ctx, spec, catalogProbe(s.listCatalogApps())); err == nil {
			if found := catalogFound(out); !slices.Equal(found, st.Installed) {
				st.Installed, changed = found, true
			}
		}
	}
	save := func() error {
		if !changed {
			return nil
		}
		return s.saveAppState(spec.Name, st)
	}
	if len(st.Apps) == 0 {
		return nil, st.Installed, save()
	}
	var active map[string]bool
	if up {
		active = s.appUnitsActive(ctx, spec, st.Apps)
	} else {
		active = map[string]bool{}
	}
	views := make([]appView, 0, len(st.Apps))
	for _, a := range st.Apps {
		state := "unknown"
		if active != nil {
			state = "exited"
			if active[a.ID] {
				state = "running"
			}
		}
		views = append(views, appView{VM: spec.Name, appRecord: a, State: state})
	}
	if active != nil {
		kept := slices.DeleteFunc(slices.Clone(st.Apps), func(a appRecord) bool { return !active[a.ID] })
		if len(kept) != len(st.Apps) {
			st.Apps, changed = kept, true
		}
	}
	return views, st.Installed, save()
}

// appListResponse is the answer of the app list routes. Installed maps a
// VM to its installed catalog apps; a VM without any is absent.
type appListResponse struct {
	Apps      []appView           `json:"apps"`
	Installed map[string][]string `json:"installed"`
}

func (s *Server) handleAppList(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var specs []*vm.Spec
	if name != "" {
		spec, err := s.getSpec(name)
		if err != nil {
			writeErr(w, 404, err)
			return
		}
		specs = []*vm.Spec{spec}
	} else {
		// a corrupt spec elsewhere must not hide the apps of the others
		all, err := vm.ListAll(s.P)
		if err != nil {
			log.Printf("app list: %v", err)
		}
		for _, spec := range all {
			if spec.Role != "gateway" {
				specs = append(specs, spec)
			}
		}
		slices.SortFunc(specs, func(a, b *vm.Spec) int { return strings.Compare(a.Name, b.Name) })
	}
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	out := appListResponse{Apps: []appView{}, Installed: map[string][]string{}}
	for _, spec := range specs {
		v, installed, err := s.listApps(ctx, spec)
		if err != nil {
			writeErr(w, 500, err)
			return
		}
		out.Apps = append(out.Apps, v...)
		if len(installed) > 0 {
			out.Installed[spec.Name] = installed
		}
	}
	writeJSON(w, 200, out)
}

func (s *Server) handleAppStop(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	spec, err := s.getSpec(name)
	if err != nil {
		writeErr(w, 404, err)
		return
	}
	id := r.PathValue("id")
	lock := s.appLock(name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	var stop []string
	var stopRecs []appRecord
	for _, a := range st.Apps {
		if id == "" || a.ID == id {
			stop = append(stop, a.ID)
			stopRecs = append(stopRecs, a)
		}
	}
	if id != "" && len(stop) == 0 {
		writeErr(w, 404, fmt.Errorf("no app %s in %s", id, name))
		return
	}
	run, err := s.instance(spec).Running()
	vmUp := err == nil && run != nil
	ctx, cancel := context.WithTimeout(r.Context(), time.Minute)
	defer cancel()
	st.Apps = slices.DeleteFunc(st.Apps, func(a appRecord) bool { return slices.Contains(stop, a.ID) })
	if vmUp && len(stop) > 0 {
		if out, err := s.guestRunCtx(ctx, spec, appStopScript(stopRecs, st.hasWebapps())); err != nil {
			writeErr(w, 500, fmt.Errorf("stop apps in %s: %v%s", name, err, indentOutput(out)))
			return
		}
	}
	if err := s.saveAppState(name, st); err != nil {
		writeErr(w, 500, err)
		return
	}
	s.syncPasskeyBridge(spec)
	if len(st.Apps) == 0 {
		// the last app is gone: the server and its client go too
		if vmUp {
			if out, err := s.guestRunCtx(ctx, spec, "if systemctl --user is-active --quiet "+appServerUnit+"; then systemctl --user stop "+appServerUnit+"; fi"); err != nil {
				writeErr(w, 500, fmt.Errorf("stop xpra server in %s: %v%s", name, err, indentOutput(out)))
				return
			}
		}
		s.stopAppForward(name)
	}
	writeJSON(w, 200, map[string]any{"stopped": stop})
}

func (s *Server) handleAppAttach(w http.ResponseWriter, r *http.Request) {
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	s.powerHold(spec.Name, holdApp, reasonApp)
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	// serve: pvm app, before it starts an app, so that a new client
	// starts while the app does; with a client connected, there is
	// nothing to do
	serve := r.URL.Query().Get("serve") == "1"
	if serve && s.appAttached(spec.Name) {
		writeJSON(w, 200, appAttach{Connected: true})
		return
	}
	if len(st.Apps) == 0 && !serve {
		writeErr(w, 404, fmt.Errorf("no apps run in %s; start one with `pvm app %s -- <command>`", spec.Name, spec.Name))
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 2*time.Minute)
	defer cancel()
	if _, _, err := s.ensureAppServer(ctx, spec, st); err != nil {
		writeErr(w, 500, err)
		return
	}
	f, err := s.ensureAppForward(spec, st.Port)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	if st.Port != f.port() {
		st.Port = f.port()
		if err := s.saveAppState(spec.Name, st); err != nil {
			writeErr(w, 500, err)
			return
		}
	}
	att, err := s.attachInfo(spec, st, f, r.URL.Query().Get("force") == "1", true)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	writeJSON(w, 200, att)
}

type appConfigUpdate struct {
	Clipboard     string   `json:"clipboard,omitempty"`
	Drop          *bool    `json:"drop,omitempty"`
	Notifications *bool    `json:"notifications,omitempty"`
	Audio         string   `json:"audio,omitempty"`
	AudioSilence  string   `json:"audio_silence,omitempty"`
	RenderCPUs    *int     `json:"render_cpus,omitempty"`
	Scale         *float64 `json:"scale,omitempty"`
	Keyring       string   `json:"keyring,omitempty"`
	Passkeys      string   `json:"passkeys,omitempty"`
	GPU           string   `json:"gpu,omitempty"`
	Motion        string   `json:"motion,omitempty"`
	Touch         string   `json:"touch,omitempty"`
}

func (req appConfigUpdate) empty() bool {
	return req.Clipboard == "" &&
		req.Drop == nil &&
		req.Notifications == nil &&
		req.Audio == "" &&
		req.AudioSilence == "" &&
		req.RenderCPUs == nil &&
		req.Scale == nil &&
		req.Keyring == "" &&
		req.Passkeys == "" &&
		req.GPU == "" &&
		req.Motion == "" &&
		req.Touch == ""
}

func (req appConfigUpdate) validate() error {
	if req.Clipboard != "" && !slices.Contains(clipboardModes, req.Clipboard) {
		return fmt.Errorf("--clipboard must be one of %s", strings.Join(clipboardModes, ", "))
	}
	if req.Audio != "" && !slices.Contains(audioModes, req.Audio) {
		return fmt.Errorf("--audio must be one of %s", strings.Join(audioModes, ", "))
	}
	if req.AudioSilence != "" && !slices.Contains(audioSilenceModes, req.AudioSilence) {
		return fmt.Errorf("--audio-silence must be one of %s", strings.Join(audioSilenceModes, ", "))
	}
	if req.RenderCPUs != nil && (*req.RenderCPUs < 0 || *req.RenderCPUs > maxRenderCPUs) {
		return fmt.Errorf("--render-cpus must be 0 (no limit) to %d", maxRenderCPUs)
	}
	if req.Scale != nil && !slices.Contains(appScales, *req.Scale) {
		return fmt.Errorf("--scale must be %s", scaleList())
	}
	if req.Keyring != "" && !slices.Contains(keyringModes, req.Keyring) {
		return fmt.Errorf("--keyring must be one of %s", strings.Join(keyringModes, ", "))
	}
	if req.Passkeys != "" && !slices.Contains(passkeyModes, req.Passkeys) {
		return fmt.Errorf("--passkeys must be one of %s", strings.Join(passkeyModes, ", "))
	}
	if req.GPU != "" && !slices.Contains(gpuModes, req.GPU) {
		return fmt.Errorf("--gpu must be one of %s", strings.Join(gpuModes, ", "))
	}
	if req.Motion != "" && !slices.Contains(motionModes, req.Motion) {
		return fmt.Errorf("--motion must be one of %s", strings.Join(motionModes, ", "))
	}
	if req.Touch != "" && !slices.Contains(touchModes, req.Touch) {
		return fmt.Errorf("--touch must be one of %s", strings.Join(touchModes, ", "))
	}
	return nil
}

// handleAppConfig sets a VM's app policy. A running client keeps the old
// one until it is attached again.
func (s *Server) handleAppConfig(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	var req appConfigUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeErr(w, 400, fmt.Errorf("bad request: %v", err))
		return
	}
	out, code, err := s.applyAppConfig(r.Context(), name, req)
	if err != nil {
		writeErr(w, code, err)
		return
	}
	writeJSON(w, 200, out)
}

func (s *Server) applyAppConfig(ctx context.Context, name string, req appConfigUpdate) (map[string]any, int, error) {
	spec, err := s.getSpec(name)
	if err != nil {
		return nil, 404, err
	}
	if err := req.validate(); err != nil {
		return nil, 400, err
	}
	lock := s.appLock(name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(name)
	if err != nil {
		return nil, 500, err
	}
	oldScale := st.scale()
	if req.Clipboard != "" {
		st.Clipboard = req.Clipboard
		if st.Clipboard == "off" {
			st.Clipboard = ""
		}
	}
	if req.Drop != nil {
		st.Drop = *req.Drop
	}
	if req.Notifications != nil {
		st.Notifications = *req.Notifications
	}
	if req.Audio != "" {
		st.Audio = req.Audio
		if st.Audio == "out" {
			st.Audio = ""
		}
	}
	if req.AudioSilence != "" {
		st.AudioSilence = req.AudioSilence
		if st.AudioSilence == "skip" {
			st.AudioSilence = ""
		}
	}
	if req.RenderCPUs != nil {
		n := *req.RenderCPUs
		st.RenderCPUs = &n
		if n == defaultRenderCPUs {
			st.RenderCPUs = nil
		}
	}
	if req.Scale != nil {
		st.Scale = *req.Scale
		if st.Scale == 1 {
			st.Scale = 0
		}
	}
	if req.Keyring != "" {
		// off is kept too: a decided VM is never moved to host
		st.Keyring = req.Keyring
	}
	if req.Passkeys != "" {
		st.Passkeys = req.Passkeys
		if st.Passkeys == "off" {
			st.Passkeys = ""
		}
	}
	if req.GPU != "" {
		st.GPU = req.GPU
		if st.GPU == "off" {
			st.GPU = ""
		}
	}
	if req.Motion != "" {
		st.Motion = req.Motion
		if st.Motion == "default" {
			st.Motion = ""
		}
	}
	if req.Touch != "" {
		st.Touch = req.Touch
		if st.Touch == "scroll" {
			st.Touch = ""
		}
	}
	if err := s.saveAppState(name, st); err != nil {
		return nil, 500, err
	}
	s.syncPasskeyBridge(spec)
	out := st.policy()
	for k, v := range s.motionView(spec, st) {
		out[k] = v
	}
	for k, v := range s.virglView(spec) {
		out[k] = v
	}
	out["running_apps"] = s.recordedRunningApps(spec, st)
	// the CLI attaches a connected client again, which takes the new
	// settings; before that, the windows are sized for the new scale
	attached := s.appAttached(name)
	out["attached"] = attached
	out["desktop_attached"] = s.desktopXpraAttached(name)
	if attached && st.scale() != oldScale {
		rctx, cancel := context.WithTimeout(ctx, 30*time.Second)
		defer cancel()
		if msg, err := s.guestRunCtx(rctx, spec, appRescaleScript(oldScale/st.scale())); err != nil {
			out["rescale_error"] = strings.TrimSpace(err.Error() + " " + msg)
		}
	}
	return out, 200, nil
}

// handleAppConfigGet reports a VM's app policy.
func (s *Server) handleAppConfigGet(w http.ResponseWriter, r *http.Request) {
	name := r.PathValue("name")
	if _, err := s.getSpec(name); err != nil {
		writeErr(w, 404, err)
		return
	}
	lock := s.appLock(name)
	lock.Lock()
	defer lock.Unlock()
	st, err := s.loadAppState(name)
	if err != nil {
		writeErr(w, 500, err)
		return
	}
	out := st.policy()
	spec, _ := s.getSpec(name)
	for k, v := range s.motionView(spec, st) {
		out[k] = v
	}
	for k, v := range s.virglView(spec) {
		out[k] = v
	}
	out["running_apps"] = s.recordedRunningApps(spec, st)
	writeJSON(w, 200, out)
}

// clipTarget turns the API's clip:<kind> into the guest's
// clip:<uid>:<kind>, refused unless the VM lets the host clipboard in, and
// clipout:files, which copies files from the guest clipboard, into
// clipout:<uid>:files, refused unless the VM's clipboard may reach the
// host.
func (s *Server) clipTarget(spec *vm.Spec, target string) (string, int, error) {
	if target == "notify" || target == "notify:desktop" {
		st, err := s.loadAppState(spec.Name)
		if err != nil {
			return "", 500, err
		}
		if !st.Notifications {
			return "", 403, fmt.Errorf("notifications are off for %s; allow them with `pvm app config %s --notifications on`", spec.Name, spec.Name)
		}
		suffix := ""
		if strings.HasSuffix(target, ":desktop") {
			suffix = ":desktop"
		}
		return "notify:" + strconv.Itoa(spec.GuestUID) + suffix, 0, nil
	}
	if target == "drop:files" || target == "drop:files:desktop" {
		st, err := s.loadAppState(spec.Name)
		if err != nil {
			return "", 500, err
		}
		if !st.Drop {
			return "", 403, fmt.Errorf("file drops are off for %s; allow them with `pvm app config %s --drop on`", spec.Name, spec.Name)
		}
		return "drop:" + strconv.Itoa(spec.GuestUID) + ":files", 0, nil
	}
	if target == "clipout:files" || target == "clipout:files:desktop" {
		st, err := s.loadAppState(spec.Name)
		if err != nil {
			return "", 500, err
		}
		if !st.clipToHost() {
			return "", 403, fmt.Errorf("the clipboard of %s may not reach the host; allow it with `pvm app config %s --clipboard to-host`", spec.Name, spec.Name)
		}
		return "clipout:" + strconv.Itoa(spec.GuestUID) + strings.TrimPrefix(target, "clipout"), 0, nil
	}
	kind, ok := strings.CutPrefix(target, "clip:")
	if !ok {
		return target, 0, nil
	}
	kind, desktop := strings.CutSuffix(kind, ":desktop")
	suffix := ""
	if desktop {
		suffix = ":desktop"
	}
	if kind != "text" && kind != "png" && kind != "files" {
		return "", 400, fmt.Errorf("unknown clipboard kind %q", kind)
	}
	st, err := s.loadAppState(spec.Name)
	if err != nil {
		return "", 500, err
	}
	if !st.clipToGuest() {
		return "", 403, fmt.Errorf("the host clipboard may not enter %s; allow it with `pvm app config %s --clipboard to-guest`", spec.Name, spec.Name)
	}
	return "clip:" + strconv.Itoa(spec.GuestUID) + ":" + kind + suffix, 0, nil
}

// appPrepareFrame is one line of the prepare stream: output, or the end.
type appPrepareFrame struct {
	Out  string `json:"out,omitempty"`
	Done bool   `json:"done,omitempty"`
	// Installed is set on the last frame when this call installed Xpra.
	Installed bool   `json:"installed,omitempty"`
	Error     string `json:"error,omitempty"`
}

// handleAppPrepare installs Xpra in the VM unless it is there, streaming
// the installer's output as it runs; it takes minutes on first use.
func (s *Server) handleAppPrepare(w http.ResponseWriter, r *http.Request) {
	spec, ok := s.appVM(w, r.PathValue("name"))
	if !ok {
		return
	}
	lock := s.appLock(spec.Name)
	lock.Lock()
	defer lock.Unlock()
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Minute)
	defer cancel()
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	rc := http.NewResponseController(w)
	enc := json.NewEncoder(w)
	var mu sync.Mutex
	send := func(f appPrepareFrame) {
		mu.Lock()
		defer mu.Unlock()
		if enc.Encode(f) == nil {
			rc.Flush()
		}
	}
	installed, err := s.prepareAppSupport(ctx, spec, func(l string) { send(appPrepareFrame{Out: l}) })
	if err != nil {
		send(appPrepareFrame{Done: true, Error: err.Error()})
		return
	}
	send(appPrepareFrame{Done: true, Installed: installed})
}

// prepareAppSupport installs Xpra and the late packages unless they are
// there, passing the installer's output to out line by line. It reports
// whether it installed anything.
func (s *Server) prepareAppSupport(ctx context.Context, spec *vm.Spec, out func(string)) (bool, error) {
	if _, err := s.guestRunCtx(ctx, spec, appInstalledCheck()); err == nil {
		return false, nil
	}
	if err := s.sshStreamCtx(ctx, spec, appInstallScript(true), lineWriter(out)); err != nil {
		return false, fmt.Errorf("install xpra in %s: %v", spec.Name, err)
	}
	return true, nil
}

// appInstalledCheck exits 0 when the VM needs no install step. A late
// package the release does not carry does not count.
func appInstalledCheck() string {
	check := `command -v xpra >/dev/null && command -v xclip >/dev/null && command -v wmctrl >/dev/null && command -v xdotool >/dev/null && { [ "$(systemctl is-enabled xpra-server.socket 2>/dev/null)" = masked ] || ! systemctl cat xpra-server.socket >/dev/null 2>&1; }`
	for _, l := range appLatePackages {
		check += " && { dpkg -s " + l.pkg + " >/dev/null 2>&1 || ! apt-cache show " + l.pkg + " >/dev/null 2>&1; }"
	}
	return check
}

// lineWriter calls fn for every complete line written, and for the rest
// on Close. Carriage returns from progress bars end a line too.
type lineWriterT struct {
	mu  sync.Mutex
	buf []byte
	fn  func(string)
}

func lineWriter(fn func(string)) *lineWriterT { return &lineWriterT{fn: fn} }

func (lw *lineWriterT) Write(p []byte) (int, error) {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	lw.buf = append(lw.buf, p...)
	for {
		i := strings.IndexAny(string(lw.buf), "\r\n")
		if i < 0 {
			break
		}
		if l := strings.TrimSpace(string(lw.buf[:i])); l != "" {
			lw.fn(l)
		}
		lw.buf = lw.buf[i+1:]
	}
	return len(p), nil
}

func (lw *lineWriterT) Close() error {
	lw.mu.Lock()
	defer lw.mu.Unlock()
	if l := strings.TrimSpace(string(lw.buf)); l != "" {
		lw.fn(l)
	}
	lw.buf = nil
	return nil
}

// virglView is what --gpu gl needs: whether the VM has the virgl GPU,
// gets or drops it at its next start, and whether its build and image
// support one (left out when the build cannot be resolved).
func (s *Server) virglView(spec *vm.Spec) map[string]any {
	out := map[string]any{"virgl": spec.Virgl, "virgl_next": spec.VirglNext, "virgl_off_next": spec.VirglOffNext}
	if tc, _, err := s.qemuFor(spec); err == nil {
		out["virgl_ok"] = checkVirglRequest(true, tc) == nil && image.SupportsVirgl(spec.Image)
	}
	return out
}

func (s *Server) recordedRunningApps(spec *vm.Spec, st *appState) int {
	if spec == nil || len(st.Apps) == 0 {
		return 0
	}
	if rst, err := s.instance(spec).Running(); err != nil || rst == nil {
		return 0
	}
	return len(st.Apps)
}

// appSnapUnconnected marks a content plug of the app's snap that is not
// connected, as "<marker> <snap>:<plug> [<default provider>]". A snap
// that lacks one, such as Firefox without the Mesa snap behind its
// gpu-2604 plug, exits at once without a word of its own.
const appSnapUnconnected = "SNAP_UNCONNECTED"

// snapPlugsFirst stops before an app starts when its snap has an
// unconnected content plug: such a snap may live a few seconds before it
// exits, past the check for an app that exited right away.
func snapPlugsFirst(snap string) string {
	return `plugs=$(
` + snapPlugCheck(snap) + `)
if [ -n "$plugs" ]; then
  echo "$plugs"
  exit 5
fi
`
}

// snapPlugCheck prints a line for each unconnected content plug of the
// snap named by the shell word snap, when it is a snap.
func snapPlugCheck(snap string) string {
	return `snap=` + snap + `
if command -v snap >/dev/null 2>&1 && snap list "$snap" >/dev/null 2>&1; then
  for plug in $(snap connections "$snap" 2>/dev/null | awk -v s="$snap:" '$1 ~ /^content/ && index($2, s) == 1 && $3 == "-" {print $2}'); do
    prov=$(python3 -c 'import sys, yaml
d = yaml.safe_load(open(sys.argv[1])) or {}
p = (d.get("plugs") or {}).get(sys.argv[2]) or {}
print(str(p.get("default-provider") or "").split(":")[0] if isinstance(p, dict) else "")' "/snap/$snap/current/meta/snap.yaml" "${plug#*:}" 2>/dev/null || true)
    echo "` + appSnapUnconnected + ` $plug $prov"
  done
fi
`
}

type snapPlug struct{ plug, provider string }

// snapUnconnected reads the lines of snapPlugCheck.
func snapUnconnected(out string) []snapPlug {
	var plugs []snapPlug
	for _, line := range strings.Split(out, "\n") {
		f := strings.Fields(line)
		if len(f) < 2 || f[0] != appSnapUnconnected {
			continue
		}
		p := snapPlug{plug: f[1]}
		if len(f) > 2 {
			p.provider = f[2]
		}
		plugs = append(plugs, p)
	}
	return plugs
}

// snapPlugsError names the unconnected plugs and the commands that
// connect them.
func snapPlugsError(vmName string, plugs []snapPlug) error {
	var names, cmds []string
	for _, p := range plugs {
		names = append(names, p.plug)
		if p.provider == "" {
			cmds = append(cmds, "sudo snap connect "+p.plug)
			continue
		}
		cmds = append(cmds, "sudo snap install "+p.provider, "sudo snap connect "+p.plug+" "+p.provider)
	}
	return fmt.Errorf("the app cannot start: its snap needs %s, which is not connected; connect it with `pvm ssh %s '%s'`", strings.Join(names, ", "), vmName, strings.Join(cmds, "; "))
}

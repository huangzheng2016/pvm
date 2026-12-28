package daemon

import (
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"github.com/huangzheng2016/pvm/internal/vm"
)

func TestValidateAppRequest(t *testing.T) {
	for _, bad := range []appStartRequest{
		{},
		{URL: "https://example.com", Argv: []string{"gedit"}},
		{URL: "file:///etc/passwd"},
		{URL: "javascript:alert(1)"},
		{Argv: []string{""}},
		{Argv: []string{"gedit", "a\x00b"}},
		{Argv: []string{"gedit"}, ID: "Bad_Name"},
		{Argv: []string{"gedit"}, Kiosk: true},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web"},
		{Argv: []string{"gedit"}, CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/home/u", CwdRoot: "/home/u"},
		{Argv: []string{"gedit"}, Cwd: "/workspace", CwdRoot: "/workspace"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/Web", CwdRoot: "/workspace/Web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/a", CwdRoot: "/workspace/web/a"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/../api", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/..", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/./a", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web//a", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web2", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/api", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "workspace/web", CwdRoot: "workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/a\nb", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/a\x00b", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/a\x1bb", CwdRoot: "/workspace/web"},
		{URL: "https://example.com", Cwd: "/workspace/web", CwdRoot: "/workspace/web"},
	} {
		if err := validateAppRequest(&bad); err == nil {
			t.Errorf("accepted %+v", bad)
		}
	}
	for _, ok := range []appStartRequest{
		{Argv: []string{"gedit", "--new-window"}},
		{URL: "https://mail.example.com/inbox", Kiosk: true, ID: "mail"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web", CwdRoot: "/workspace/web"},
		{Argv: []string{"gedit"}, Cwd: "/workspace/web/it's a dir/文档/..a", CwdRoot: "/workspace/web"},
	} {
		if err := validateAppRequest(&ok); err != nil {
			t.Errorf("refused %+v: %v", ok, err)
		}
	}
}

func TestAppID(t *testing.T) {
	for in, want := range map[*appStartRequest]string{
		{Argv: []string{"/usr/bin/gnome-text-editor"}}:      "gnome-text-editor",
		{URL: "https://www.example.com/a?b"}:                "example-com",
		{Argv: []string{"LibreOffice"}}:                     "libreoffice",
		{Argv: []string{"..."}}:                             "app",
		{URL: "https://a-very-long-subdomain.example.com/"}: "a-very-long-subdomain-ex",
	} {
		if got := appID(in); got != want || !appIDRe.MatchString(got) {
			t.Errorf("appID(%+v) = %q, want %q", in, got, want)
		}
	}
}

// Arguments reach the guest shell quoted, whatever they contain.
func TestAppScriptsParse(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	scripts := map[string]string{
		"install":    appInstallScript(true),
		"server":     appServerScript("skip", "host", false),
		"server gpu": appServerScript("skip", "host", true),
		"no keyring": appServerScript("skip", "off", false),
		"cmd":        appLaunchScript(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit", "it's a file; rm -rf ~", "$(id)"}}, "", "", 0, "off", false, false),
		"cwd":        appLaunchScript(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}, "/workspace/web/it's a dir; $(id)", "/workspace/web", 0, "off", false, false),
		"pin":        appLaunchScript(&appRecord{ID: "claude", Kind: "cmd", Argv: []string{"claude-desktop"}}, "", "", 2, "off", false, false),
		"url":        appLaunchScript(&appRecord{ID: "mail", Kind: "url", URL: "https://example.com/?a=1&b='2'", Kiosk: true}, "", "", 0, "off", false, false),
		"gpu":        appGPUScript("dev1"),
		"stop":       appStopScript([]appRecord{{ID: "gedit"}, {ID: "mail", Kind: "url", Window: "0x00c00003"}}, false),
		"rescale":    appRescaleScript(1.25 / 1.5),
		"desktop":    desktopXpraScript("1920x1080", "skip", false),
		"desk gpu":   desktopXpraScript("1920x1080", "skip", true),
	}
	for name, s := range scripts {
		if out, err := exec.Command(sh, "-n", "-c", s).CombinedOutput(); err != nil {
			t.Errorf("%s script: %v: %s", name, err, out)
		}
		// they travel as the ssh command line, which was cut off at
		// about 8 KB
		if len(s) > 6000 {
			t.Errorf("%s script is %d bytes; send the long part on stdin", name, len(s))
		}
	}
	// the audio processes read the setting when a client attaches, and
	// start through xpra-start.py
	if !strings.Contains(appServerScript("skip", "off", false), `env="DISPLAY=:100 XDG_CURRENT_DESKTOP=XFCE"`) {
		t.Error("server script does not name the desktop for apps")
	}
	if send := appServerScript("send", "off", false); !strings.Contains(send, `printf %s 'send' > "$d/audio-silence"`) || !strings.Contains(send, `-E "XPRA_AUDIO_COMMAND=python3 $d/xpra-start.py"`) {
		t.Errorf("server script does not pass the audio silence setting:\n%s", send)
	}
	if !strings.Contains(scripts["server"], `python3 "$d/xpra-start.py" start `+appDisplay+` --bind=`) {
		t.Errorf("server script does not start the server on %s:\n%s", appDisplay, scripts["server"])
	}
	// a stop signals only the server, which says goodbye to its clients
	// snap apps play into the session's PulseAudio, tunnelled to the server's
	for name, n := range map[string]string{"server": "100", "desktop": "101"} {
		if s := scripts[name]; !strings.Contains(s, `xp="$r/xpra/`+n+`/pulse/native"`) || !strings.Contains(s, "set-default-sink pvm-xpra-"+n+" ") {
			t.Errorf("%s script does not tunnel the session's sound to display :%s:\n%s", name, n, s)
		}
		// each server's PulseAudio has its own autospawn lock
		if s := scripts[name]; !strings.Contains(s, `-E "PULSE_RUNTIME_PATH=$(dirname "$d")/xpra/`+n+`/pulse"`) {
			t.Errorf("%s script shares PulseAudio's runtime directory:\n%s", name, s)
		}
	}
	if !strings.Contains(scripts["server"], "--unit="+appServerUnit+" -p KillMode=mixed ") {
		t.Errorf("a stop signals the X server with the Xpra server:\n%s", scripts["server"])
	}
	// the keyring is unlocked with the password from stdin, and a keyring
	// that cannot be unlocked stops the script; off leaves it alone
	for _, want := range []string{`keyring='host'`, `printf %s "$keyring_pw" | python3 "$d/keyring.py" "$keyring" || rc=$?`, "exit 3", "exit 1"} {
		if !strings.Contains(scripts["server"], want) {
			t.Errorf("server script lacks %q", want)
		}
	}
	if !strings.Contains(scripts["no keyring"], `keyring='off'`) {
		t.Errorf("server script with the keyring off:\n%s", scripts["no keyring"])
	}
	if strings.Contains(keyringPy, "\n"+appKeyringEnd+"\n") {
		t.Error("keyring.py contains the line that ends it on stdin")
	}
	// a snap app has its own home and finds the display's cookie only
	// through XAUTHORITY
	for _, name := range []string{"cmd", "url"} {
		if !strings.Contains(scripts[name], ` -E DISPLAY=`+appDisplay+` -E XAUTHORITY="$HOME/.Xauthority" `) {
			t.Errorf("%s script does not pass the X cookie:\n%s", name, scripts[name])
		}
	}
	if !strings.Contains(scripts["url"], `export DISPLAY=`+appDisplay+` XAUTHORITY="$HOME/.Xauthority"`) {
		t.Errorf("url script runs firefox without the X cookie:\n%s", scripts["url"])
	}
	if !strings.Contains(scripts["cmd"], `'it'"'"'s a file; rm -rf ~'`) || !strings.Contains(scripts["cmd"], `'$(id)'`) {
		t.Errorf("cmd arguments not quoted:\n%s", scripts["cmd"])
	}
	if strings.Contains(scripts["cmd"], "--working-directory") {
		t.Errorf("cmd without a cwd sets a working directory:\n%s", scripts["cmd"])
	}
	if !strings.Contains(scripts["cwd"], `dir='/workspace/web/it'"'"'s a dir; $(id)'`) || !strings.Contains(scripts["cwd"], ` --working-directory="$dir" `) {
		t.Errorf("cwd not quoted or not passed:\n%s", scripts["cwd"])
	}
	// GTK apps leave their title bar to the host when gtk3-nocsd is there
	if !strings.Contains(scripts["cmd"], `$nocsd $gpuenv -- "$prog" $gpu $motion "$@"`) || !strings.Contains(scripts["cmd"], "v8_context_snapshot.bin") || !strings.Contains(scripts["install"], "install -y --no-install-recommends gtk3-nocsd") {
		t.Errorf("gtk3-nocsd not installed or preloaded: %s | %s", scripts["install"], scripts["cmd"])
	}
	// motion: GTK's settings.ini key for every app, and Chromium's flag
	// and Firefox's pref only when reducing
	reduced := appLaunchScript(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}, "", "", 0, "off", false, true)
	if !strings.Contains(reduced, "gtk-enable-animations=false") || !strings.Contains(reduced, `motion='--force-prefers-reduced-motion'`) || !strings.Contains(reduced, "for v in 3.0 4.0") {
		t.Errorf("reduced motion script:\n%s", reduced)
	}
	if !strings.Contains(scripts["cmd"], "gtk-enable-animations=true") || strings.Contains(scripts["cmd"], "--force-prefers-reduced-motion") {
		t.Errorf("full motion script:\n%s", scripts["cmd"])
	}
	if !strings.Contains(scripts["url"], `user_pref("ui.prefersReducedMotion", 0);`) ||
		!strings.Contains(appLaunchScript(&appRecord{ID: "mail", Kind: "url", URL: "https://example.com/"}, "", "", 0, "off", false, true), `user_pref("ui.prefersReducedMotion", 1);`) {
		t.Error("the web app profile does not carry the motion setting")
	}
	// a Chromium app's zygotes and renderers go on vCPUs 0-1, every
	// thread, and only when the VM has more; without a limit nothing is
	// pinned
	for _, want := range []string{`taskset -a -p -c 0-1 "$p"`, `*" --type=zygote "*|*" --type=renderer "*)`, `[ "$(nproc)" -gt 2 ]`, `[ -n "$chromium" ]`, appRenderUnpinned} {
		if !strings.Contains(scripts["pin"], want) {
			t.Errorf("pin launch lacks %q:\n%s", want, scripts["pin"])
		}
	}
	if strings.Contains(scripts["cmd"], "taskset") {
		t.Errorf("cmd without a limit pins:\n%s", scripts["cmd"])
	}
	// every web app shares one profile; a running Firefox gets a new window
	url := scripts["url"]
	// the snap's Firefox may not use hidden directories in the home
	for _, want := range []string{`/pvm/webapps/profile"`, `profile="$HOME/snap/firefox/common/pvm-webapps"`, `mv "$old" "$profile"`, `--new-window 'https://example.com/?a=1&b='"'"'2'"'"''`, "--class " + webappClass, "add,fullscreen", `echo "WINDOW=$win"`} {
		if !strings.Contains(url, want) {
			t.Errorf("url launch lacks %q:\n%s", want, url)
		}
	}
	if strings.Contains(url, "--no-remote") || strings.Contains(url, "--new-instance") {
		t.Errorf("url launch must reuse the shared Firefox:\n%s", url)
	}
	stop := scripts["stop"]
	if !strings.Contains(stop, appUnitPrefix+"gedit") || !strings.Contains(stop, `wmctrl -i -c "$w"`) || !strings.Contains(stop, "'0x00c00003'") || !strings.Contains(stop, "stop_units "+webappUnit) {
		t.Errorf("stop script:\n%s", stop)
	}
	if !strings.Contains(stop, "is-active --quiet") {
		t.Errorf("stop script must tolerate units that never started:\n%s", stop)
	}
	if strings.Contains(appStopScript([]appRecord{{ID: "mail", Kind: "url", Window: "0x1"}}, true), "stop "+webappUnit) {
		t.Error("the shared Firefox must keep running while other web apps use it")
	}
}

// fakeAppBin is a PATH directory where systemd-run records its options
// in opts and the command after "--" in argv, one word per line.
func fakeAppBin(t *testing.T) (bin, opts, argv string) {
	t.Helper()
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	// the launch script writes GTK settings under $HOME
	t.Setenv("HOME", t.TempDir())
	bin = t.TempDir()
	opts, argv = filepath.Join(bin, "opts"), filepath.Join(bin, "argv")
	writeScript(t, filepath.Join(bin, "systemd-run"), `: > "`+opts+`"; while [ "$1" != "--" ]; do printf '%s\n' "$1" >> "`+opts+`"; shift; done; shift; printf '%s\n' "$@" > "`+argv+`"`)
	writeScript(t, filepath.Join(bin, "systemctl"), "exit 0")
	writeScript(t, filepath.Join(bin, "sleep"), "exit 0")
	writeScript(t, filepath.Join(bin, "plain"), "exit 0")
	return bin, opts, argv
}

func writeScript(t *testing.T, path, body string) {
	t.Helper()
	needsShell(t)
	if err := os.WriteFile(path, []byte("#!/bin/sh\n"+body+"\n"), 0o755); err != nil {
		t.Fatal(err)
	}
}

// The launch script keeps every argument and adds --disable-gpu only to
// programs that ship Chromium's V8 snapshot beside them.
func TestAppLaunchDisablesGPUForChromium(t *testing.T) {
	bin, _, argv := fakeAppBin(t)
	write := func(path, body string) { writeScript(t, path, body) }
	app := t.TempDir()
	write(filepath.Join(app, "electron"), "exit 0")
	if err := os.WriteFile(filepath.Join(app, "v8_context_snapshot.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(app, "electron"), filepath.Join(bin, "electron")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		prog string
		want []string
	}{
		{"plain", []string{"plain", "a b", "$(id)"}},
		{"electron", []string{"electron", "--disable-gpu", "--touch-events=enabled", "--touch-selection-strategy=direction", "--enable-features=TouchTextEditingRedesign", "a b", "$(id)"}},
	} {
		script := appLaunchScript(&appRecord{ID: "x", Kind: "cmd", Argv: []string{tc.prog, "a b", "$(id)"}}, "", "", 0, "off", false, false)
		c := exec.Command("sh", "-c", script)
		c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		if out, err := c.CombinedOutput(); err != nil {
			t.Fatalf("%s: %v: %s", tc.prog, err, out)
		}
		raw, err := os.ReadFile(argv)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		got[0] = filepath.Base(got[0])
		if strings.Join(got, "|") != strings.Join(tc.want, "|") {
			t.Errorf("%s: argv = %q, want %q", tc.prog, got, tc.want)
		}
	}
}

// A command starts in its workspace folder, in the workspace root when
// the folder is missing in the VM, and not at all without the root.
func TestAppLaunchWorkingDirectory(t *testing.T) {
	bin, opts, _ := fakeAppBin(t)
	root := filepath.Join(t.TempDir(), "web")
	dir := filepath.Join(root, `it's a "dir"; $(id)`)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	gone := filepath.Join(root, "not synced")
	for _, tc := range []struct {
		name, cwd, root string
		wantDir         string // "" = no --working-directory
		wantOut         string
		wantExit        int
	}{
		{"no cwd", "", "", "", "", 0},
		{"root", root, root, root, "", 0},
		{"folder", dir, root, dir, "", 0},
		{"missing folder", gone, root, root, appCwdFallback, 0},
		{"missing root", gone, gone, "", appCwdMissing, 4},
	} {
		os.Remove(opts)
		c := exec.Command("sh", "-c", appLaunchScript(&appRecord{ID: "x", Kind: "cmd", Argv: []string{"plain"}}, tc.cwd, tc.root, 0, "off", false, false))
		c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		out, err := c.Output()
		if c.ProcessState.ExitCode() != tc.wantExit {
			t.Fatalf("%s: exit %d (%v), want %d: %s", tc.name, c.ProcessState.ExitCode(), err, tc.wantExit, out)
		}
		if got := strings.TrimSpace(string(out)); got != tc.wantOut || hasLine(string(out), appCwdFallback) != (tc.wantOut == appCwdFallback) {
			t.Errorf("%s: stdout = %q, want %q", tc.name, got, tc.wantOut)
		}
		raw, err := os.ReadFile(opts)
		if tc.wantExit != 0 {
			if err == nil {
				t.Errorf("%s: the app was started: %s", tc.name, raw)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, o := range strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n") {
			if d, ok := strings.CutPrefix(o, "--working-directory="); ok {
				got = append(got, d)
			}
		}
		if (tc.wantDir == "" && got != nil) || (tc.wantDir != "" && (len(got) != 1 || got[0] != tc.wantDir)) {
			t.Errorf("%s: working directory = %q, want %q; options:\n%s", tc.name, got, tc.wantDir, raw)
		}
	}
}

func TestWebappWindow(t *testing.T) {
	if w, ok := webappWindow("noise\nWINDOW=0x00c0001d\n"); !ok || w != "0x00c0001d" {
		t.Errorf("window = %q, %v", w, ok)
	}
	for _, bad := range []string{"", "WINDOW=", "WINDOW=12345", "WINDOW=$(id)"} {
		if _, ok := webappWindow(bad); ok {
			t.Errorf("accepted %q", bad)
		}
	}
}

// The host clipboard enters a VM only when its policy allows it, and the
// guest target is bound to the VM user.
func TestClipTargetFollowsPolicy(t *testing.T) {
	spec := &vm.Spec{Name: "dev1", User: "u", GuestUID: 1000}
	s := newAuditTestServer(t, spec)
	for _, mode := range []string{"", "to-host"} {
		if err := s.saveAppState("dev1", &appState{Clipboard: mode}); err != nil {
			t.Fatal(err)
		}
		if _, code, err := s.clipTarget(spec, "clip:text"); err == nil || code != 403 {
			t.Errorf("policy %q: clip target allowed (code %d)", mode, code)
		}
	}
	for _, mode := range []string{"to-guest", "both"} {
		if err := s.saveAppState("dev1", &appState{Clipboard: mode}); err != nil {
			t.Fatal(err)
		}
		got, _, err := s.clipTarget(spec, "clip:png")
		if err != nil || got != "clip:1000:png" {
			t.Errorf("policy %q: target %q, %v", mode, got, err)
		}
	}
	// files from the guest clipboard need the other direction
	for mode, allowed := range map[string]bool{"": false, "to-guest": false, "to-host": true, "both": true} {
		if err := s.saveAppState("dev1", &appState{Clipboard: mode}); err != nil {
			t.Fatal(err)
		}
		got, code, err := s.clipTarget(spec, "clipout:files")
		if allowed != (err == nil) || (allowed && got != "clipout:1000:files") || (!allowed && code != 403) {
			t.Errorf("policy %q: clipout target %q, code %d, %v", mode, got, code, err)
		}
	}
	// pvm desktop --modern's display
	if err := s.saveAppState("dev1", &appState{Clipboard: "both"}); err != nil {
		t.Fatal(err)
	}
	for in, want := range map[string]string{"clip:text:desktop": "clip:1000:text:desktop", "clipout:files:desktop": "clipout:1000:files:desktop"} {
		if got, _, err := s.clipTarget(spec, in); err != nil || got != want {
			t.Errorf("%s: target %q, %v; want %q", in, got, err, want)
		}
	}
	if _, code, _ := s.clipTarget(spec, "clip:../../x"); code != 400 {
		t.Errorf("bad clipboard kind accepted (code %d)", code)
	}
	if got, _, err := s.clipTarget(spec, "echo"); err != nil || got != "echo" {
		t.Errorf("other targets must pass through: %q, %v", got, err)
	}
	// drop:files requires Drop=true
	if err := s.saveAppState("dev1", &appState{Drop: false}); err != nil {
		t.Fatal(err)
	}
	if _, code, err := s.clipTarget(spec, "drop:files"); err == nil || code != 403 {
		t.Errorf("drop:files allowed with Drop=false (code %d)", code)
	}
	if err := s.saveAppState("dev1", &appState{Drop: true}); err != nil {
		t.Fatal(err)
	}
	if got, _, err := s.clipTarget(spec, "drop:files"); err != nil || got != "drop:1000:files" {
		t.Errorf("drop:files with Drop=true = %q, %v", got, err)
	}
}

// The app config routes name the defaults, which the state file leaves out.
func TestAppConfigRoutes(t *testing.T) {
	s := newAuditTestServer(t, &vm.Spec{Name: "dev1", User: "u"})
	call := func(method, body string) string {
		t.Helper()
		rr := httptest.NewRecorder()
		s.handler().ServeHTTP(rr, httptest.NewRequest(method, "/v1/vms/dev1/apps/config", strings.NewReader(body)))
		if rr.Code != 200 {
			t.Fatalf("%s %s: %d %s", method, body, rr.Code, rr.Body.String())
		}
		return strings.TrimSpace(rr.Body.String())
	}
	if got, want := call("GET", ""), `{"audio":"out","audio_silence":"skip","clipboard":"off","drop":false,"gpu":"off","keyring":"off","motion":"default","motion_mode":"system","notifications":false,"passkeys":"off","render_cpus":2,"running_apps":0,"scale":1,"touch":"scroll","virgl":false,"virgl_next":false,"virgl_off_next":false}`; got != want {
		t.Errorf("a vm without app state: %s, want %s", got, want)
	}
	// PUT also says whether a client, or pvm desktop's, is attached, to
	// attach it again; with none, a new scale moves no window
	set := call("PUT", `{"clipboard":"both","drop":true,"notifications":true,"audio":"off","audio_silence":"send","render_cpus":0,"scale":1.25,"keyring":"host","passkeys":"host","gpu":"gl"}`)
	if got := call("GET", ""); set != `{"attached":false,"audio":"off","audio_silence":"send","clipboard":"both","desktop_attached":false,"drop":true,"gpu":"gl","keyring":"host","motion":"default","motion_mode":"system","notifications":true,"passkeys":"host","render_cpus":0,"running_apps":0,"scale":1.25,"touch":"scroll","virgl":false,"virgl_next":false,"virgl_off_next":false}` || got != `{"audio":"off","audio_silence":"send","clipboard":"both","drop":true,"gpu":"gl","keyring":"host","motion":"default","motion_mode":"system","notifications":true,"passkeys":"host","render_cpus":0,"running_apps":0,"scale":1.25,"touch":"scroll","virgl":false,"virgl_next":false,"virgl_off_next":false}` {
		t.Errorf("after the change: GET %s, PUT answered %s", got, set)
	}
	if got := call("PUT", `{"render_cpus":4}`); got != `{"attached":false,"audio":"off","audio_silence":"send","clipboard":"both","desktop_attached":false,"drop":true,"gpu":"gl","keyring":"host","motion":"default","motion_mode":"system","notifications":true,"passkeys":"host","render_cpus":4,"running_apps":0,"scale":1.25,"touch":"scroll","virgl":false,"virgl_next":false,"virgl_off_next":false}` {
		t.Errorf("render cpus 4: %s", got)
	}
	if got := call("PUT", `{"motion":"reduce"}`); !strings.Contains(got, `"motion":"reduce","motion_mode":"reduce"`) {
		t.Errorf("motion reduce: %s", got)
	}
	if got := call("PUT", `{"motion":"default"}`); !strings.Contains(got, `"motion":"default","motion_mode":"system"`) {
		t.Errorf("motion default: %s", got)
	}
	// the defaults are not stored
	if got := call("PUT", `{"notifications":false,"passkeys":"off","audio_silence":"skip","scale":1,"gpu":"off"}`); !strings.Contains(got, `"notifications":false`) || !strings.Contains(got, `"passkeys":"off"`) || !strings.Contains(got, `"audio_silence":"skip"`) || !strings.Contains(got, `"scale":1,`) || !strings.Contains(got, `"gpu":"off"`) {
		t.Errorf("notifications false, passkeys off, audio silence skip, scale 1, gpu off: %s", got)
	}
	if st, err := s.loadAppState("dev1"); err != nil || st.Notifications || st.Passkeys != "" || st.AudioSilence != "" || st.Scale != 0 || st.GPU != "" {
		t.Errorf("stored notifications %v, passkeys %q, audio silence %q, scale %v, gpu %q, %v; want the defaults left out", st.Notifications, st.Passkeys, st.AudioSilence, st.Scale, st.GPU, err)
	}
	if got := call("PUT", `{"scale":2}`); !strings.Contains(got, `"scale":2,`) {
		t.Errorf("scale 2: %s", got)
	}
	// off is kept, unlike the other defaults: an undecided VM may still be
	// moved to host, a decided one never
	call("PUT", `{"keyring":"off"}`)
	if st, err := s.loadAppState("dev1"); err != nil || st.Keyring != "off" {
		t.Errorf("stored keyring %q, %v; want off kept", st.Keyring, err)
	}
	for body, flag := range map[string]string{`{"render_cpus":-1}`: "--render-cpus", `{"render_cpus":257}`: "--render-cpus", `{"audio_silence":"loud"}`: "--audio-silence", `{"scale":1.75}`: "--scale must be 1, 1.25, 1.5 or 2", `{"scale":0}`: "--scale", `{"scale":"2"}`: "bad request", `{"keyring":"plain"}`: "--keyring must be one of off, host", `{"passkeys":"usb"}`: "--passkeys must be one of off, host", `{"gpu":"vulkan"}`: "--gpu must be one of off, gl", `{"motion":"slow"}`: "--motion must be one of default, system, reduce, full"} {
		rr := httptest.NewRecorder()
		s.handler().ServeHTTP(rr, httptest.NewRequest("PUT", "/v1/vms/dev1/apps/config", strings.NewReader(body)))
		if rr.Code != 400 || !strings.Contains(rr.Body.String(), flag) {
			t.Errorf("%s: %d %s", body, rr.Code, rr.Body.String())
		}
	}
	rr := httptest.NewRecorder()
	s.handler().ServeHTTP(rr, httptest.NewRequest("GET", "/v1/vms/dev2/apps/config", nil))
	if rr.Code != 404 {
		t.Errorf("an unknown vm: %d %s", rr.Code, rr.Body.String())
	}
}

// The Xpra secret and the keyring password are made once, kept, and never
// replaced when damaged: a new keyring password would lock the keyring
// for good.
func TestAppSecretPersistsAndRejectsCorruption(t *testing.T) {
	s := newAuditTestServer(t, &vm.Spec{Name: "dev1", User: "u"})
	_, xpra, _ := s.appSecret("dev1")
	_, keyring, _ := s.appKeyringSecret("dev1")
	if xpra == "" || xpra == keyring {
		t.Errorf("secrets %q and %q; want two", xpra, keyring)
	}
	for file, get := range map[string]func(string) (string, string, error){"xpra.secret": s.appSecret, "keyring.secret": s.appKeyringSecret} {
		_, secret, err := get("dev1")
		if err != nil {
			t.Fatal(err)
		}
		_, again, err := get("dev1")
		if err != nil || again != secret {
			t.Fatalf("%s: valid secret changed: %v", file, err)
		}
		path := filepath.Join(s.appDir("dev1"), file)
		if err := os.WriteFile(path, []byte("broken"), 0o600); err != nil {
			t.Fatal(err)
		}
		if _, _, err := get("dev1"); err == nil {
			t.Fatalf("%s: corrupt secret was silently replaced", file)
		}
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if string(data) != "broken" {
			t.Fatalf("%s: corrupt secret was overwritten: %q", file, data)
		}
	}
}

// The server script takes the secrets and both scripts from one stdin,
// each whole.
func TestAppServerInputSplits(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("needs a POSIX shell")
	}
	script := appServerScript("skip", "host", false)
	i, j := strings.Index(script, "IFS= read -r secret"), strings.Index(script, `cat > "$d/xpra-start.py"`)
	if i < 0 || j < i {
		t.Fatalf("server script reads its stdin differently:\n%s", script)
	}
	d := t.TempDir()
	c := exec.Command("sh", "-c", script[i:j]+`cat > "$d/xpra-start.py"`+"\nprintf '%s|%s' \"$secret\" \"$keyring_pw\"")
	c.Env = append(os.Environ(), "d="+d)
	c.Stdin = strings.NewReader(appServerInput("SECRET", "PASSWORD"))
	out, err := c.CombinedOutput()
	if err != nil || string(out) != "SECRET|PASSWORD" {
		t.Fatalf("secrets %q, %v", out, err)
	}
	for file, want := range map[string]string{"keyring.py": keyringPy, "pvm-xinput.c": pvmXInputC, "xpra-start.py": xpraStartPy} {
		got, err := os.ReadFile(filepath.Join(d, file))
		if err != nil || strings.TrimRight(string(got), "\n") != strings.TrimRight(want, "\n") {
			t.Errorf("%s arrived as %d bytes of %d: %v", file, len(got), len(want), err)
		}
	}
}

func TestStreamTargetAcceptsMacOSGuestUID(t *testing.T) {
	if !validStreamTarget("xpra:501") {
		t.Fatal("macOS guest uid 501 rejected")
	}
	if validStreamTarget("xpra:0") {
		t.Fatal("root uid accepted")
	}
	if !validStreamTarget("xpradesk:501") || validStreamTarget("xpradesk:0") || validStreamTarget("xpradesk:x") {
		t.Fatal("desktop xpra targets not checked like the app's")
	}
	for _, target := range []string{"clip:text:desktop", "clipout:files:desktop"} {
		if !validStreamTarget(target) {
			t.Errorf("%s rejected", target)
		}
	}
	if validStreamTarget("clip:text:desktop:desktop") {
		t.Error("a doubled desktop suffix accepted")
	}
}

func TestLineWriterSplitsLinesAndProgress(t *testing.T) {
	var got []string
	lw := lineWriter(func(l string) { got = append(got, l) })
	lw.Write([]byte("Get:1 a\nGet:2 b\r\nProgress 10%\rProgress 20%\r"))
	lw.Write([]byte("Setting up x"))
	lw.Write([]byte("pra\n\n  \ntail"))
	lw.Close()
	want := []string{"Get:1 a", "Get:2 b", "Progress 10%", "Progress 20%", "Setting up xpra", "tail"}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Fatalf("lines = %q, want %q", got, want)
	}
}

// A Chromium app draws as the gpu setting says, with its options and
// environment on its unit alone; other apps start as they are. Drawing on
// the virgl GPU in a VM without one fails with appNeedsVirgl, for
// Chromium apps only.
func TestAppLaunchChromiumGPU(t *testing.T) {
	bin, opts, argv := fakeAppBin(t)
	app := t.TempDir()
	writeScript(t, filepath.Join(app, "electron"), "exit 0")
	if err := os.WriteFile(filepath.Join(app, "v8_context_snapshot.bin"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(app, "electron"), filepath.Join(bin, "electron")); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		prog, gpu string
		virgl     bool
		argv, env []string
		software  bool // prints appGPUSoftware
	}{
		{"plain", "gl", true, []string{"plain", "a"}, nil, false},
		{"plain", "gl", false, []string{"plain", "a"}, nil, false},
		{"electron", "off", false, []string{"electron", "--disable-gpu", "--touch-events=enabled", "--touch-selection-strategy=direction", "--enable-features=TouchTextEditingRedesign", "a"}, nil, false},
		{"electron", "off", true, []string{"electron", "--disable-gpu", "--touch-events=enabled", "--touch-selection-strategy=direction", "--enable-features=TouchTextEditingRedesign", "a"}, nil, false},
		{"electron", "gl", true, []string{"electron", "--use-gl=angle", "--use-angle=gl", "--touch-events=enabled", "--touch-selection-strategy=direction", "--enable-features=TouchTextEditingRedesign", "a"}, []string{"MESA_GL_VERSION_OVERRIDE=3.3COMPAT", "MESA_GLSL_VERSION_OVERRIDE=330"}, false},
		// without the virgl GPU, gl draws in software and says so
		{"electron", "gl", false, []string{"electron", "--disable-gpu", "--touch-events=enabled", "--touch-selection-strategy=direction", "--enable-features=TouchTextEditingRedesign", "a"}, nil, true},
	} {
		name := tc.prog + "/" + tc.gpu
		os.Remove(argv)
		os.Remove(opts)
		script := appLaunchScript(&appRecord{ID: "x", Kind: "cmd", Argv: []string{tc.prog, "a"}}, "", "", 0, tc.gpu, tc.virgl, false)
		c := exec.Command("sh", "-c", script)
		c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		out, err := c.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v: %s", name, err, out)
		}
		if hasLine(string(out), appGPUSoftware) != tc.software {
			t.Errorf("%s virgl %v: output %q, want %s %v", name, tc.virgl, out, appGPUSoftware, tc.software)
		}
		raw, err := os.ReadFile(argv)
		if err != nil {
			t.Fatal(err)
		}
		got := strings.Split(strings.TrimSuffix(string(raw), "\n"), "\n")
		got[0] = filepath.Base(got[0])
		if strings.Join(got, "|") != strings.Join(tc.argv, "|") {
			t.Errorf("%s: argv = %q, want %q", name, got, tc.argv)
		}
		rawOpts, err := os.ReadFile(opts)
		if err != nil {
			t.Fatal(err)
		}
		var env []string
		lines := strings.Split(string(rawOpts), "\n")
		for i, l := range lines {
			if l == "-E" && i+1 < len(lines) && !strings.HasPrefix(lines[i+1], "DISPLAY=") && !strings.HasPrefix(lines[i+1], "XAUTHORITY=") && !strings.HasPrefix(lines[i+1], "MOZ_USE_XINPUT2=") && !strings.HasPrefix(lines[i+1], "LD_PRELOAD=") {
				env = append(env, lines[i+1])
			}
		}
		if strings.Join(env, "|") != strings.Join(tc.env, "|") {
			t.Errorf("%s: env = %q, want %q", name, env, tc.env)
		}
	}
}

// With a virgl GPU the servers run on Xtigervnc with the render node; without,
// they still run on Xtigervnc (without -rendernode) when it is installed, or
// leave xvnc empty for Xvfb otherwise. In both Xtigervnc cases, the private
// RFB socket and touch datagram socket are passed via PVM_RFB_HOLD and
// PVM_TOUCH_SOCK.
func TestXpraXServer(t *testing.T) {
	for _, tc := range []struct {
		name, script, sock, tsock, size string
	}{
		{"app", appServerScript("skip", "off", true), "$d/vnc-100.sock", "$d/touch-100.sock", "1920x1080"},
		{"desktop", desktopXpraScript("1600x900", "skip", true), "$d/vnc-101.sock", "$d/touch-101.sock", "1600x900"},
	} {
		for _, want := range []string{
			`xvnc="--xvfb=${tpre}Xtigervnc -rendernode $node -rfbport -1 -rfbunixpath ` + tc.sock + ` -rfbunixmode 0600 -SecurityTypes None -AcceptKeyEvents=0 -AcceptPointerEvents=0 -AcceptCutText=0 -SendCutText=0 -AcceptSetDesktopSize=0 -nolisten tcp `,
			`-auth \$XAUTHORITY -geometry ` + tc.size + ` `,
			`rm -f "` + tc.sock + `" "` + tc.tsock + `"`,
			`-E "PVM_RFB_HOLD=` + tc.sock + `" -E "PVM_TOUCH_SOCK=` + tc.tsock + `" -- env`,
			`.sock,auth=file:filename=$d/xpra.secret" ${xvnc:+"$xvnc"} `,
			`python3 "$d/xpra-start.py" --pvm-prep "$d"`,
		} {
			if !strings.Contains(tc.script, want) {
				t.Errorf("%s script lacks %q", tc.name, want)
			}
		}
	}
	for _, want := range []string{"--pvm-prep", "policies.json", "layout.accessiblecaret.use_long_tap_injector", `"gcc"`} {
		if !strings.Contains(xpraStartPy, want) {
			t.Errorf("xpraStartPy lacks %q", want)
		}
	}
	if !strings.Contains(appXEnv, "MOZ_USE_XINPUT2=1") || !strings.Contains(desktopXpraScript("1600x900", "skip", true), "MOZ_USE_XINPUT2=1") {
		t.Errorf("appXEnv or desktopXpraScript lacks MOZ_USE_XINPUT2=1")
	}
	for name, s := range map[string]string{"app": appServerScript("skip", "off", false), "desktop": desktopXpraScript("1600x900", "skip", false)} {
		if strings.Contains(s, "-rendernode") {
			t.Errorf("%s script without a GPU passes -rendernode", name)
		}
		if !strings.Contains(s, "if command -v Xtigervnc >/dev/null 2>&1; then") {
			t.Errorf("%s script without a GPU does not guard Xtigervnc with availability check", name)
		}
	}
	// the option is one word, and Xpra expands XAUTHORITY
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	script, _, _ := xpraXServer(appDisplay, "1920x1080", true)
	out, err := exec.Command(sh, "-c", "d=/run/user/1000/pvm\n"+script+`printf '%s\n' "$xvnc"`).Output()
	if err != nil {
		t.Fatal(err)
	}
	if got := strings.TrimSpace(string(out)); !strings.Contains(got, " -auth $XAUTHORITY ") || !strings.Contains(got, " -rfbunixpath /run/user/1000/pvm/vnc-100.sock ") || strings.Count(got, "\n") != 0 {
		t.Errorf("xvnc = %q", got)
	}
}

// The GPU script falls back to Xvfb with VIRGL_NO_RENDERNODE when
// TigerVNC lacks -rendernode; a newer one goes on to the render node.
func TestAppGPUScriptTigerVNCVersion(t *testing.T) {
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	if _, err := os.Stat("/dev/dri"); err == nil {
		t.Skip("the host has /dev/dri")
	}
	for _, tc := range []struct {
		name, help, version, want string
		wantErr                   bool
	}{
		{"1.13", "-rfbport port   TCP port for RFB protocol", "1.13.1+dfsg-2build2", "needs TigerVNC 1.14 or newer in the vm, for DRI3; it has 1.13.1 ", false},
		{"no dpkg", "-rfbport port   TCP port for RFB protocol", "", "it has another ", false},
		{"1.15", "-rendernode PATH       DRM render node to use for DRI3", "1.15.0+dfsg-2build1", "has no render node", true},
	} {
		bin := t.TempDir()
		writeScript(t, filepath.Join(bin, "Xtigervnc"), `echo "use: X [:<display>] [option]" >&2; echo "`+tc.help+`" >&2`)
		writeScript(t, filepath.Join(bin, "setfacl"), "exit 0")
		dpkg := "exit 1"
		if tc.version != "" {
			dpkg = `printf %s "` + tc.version + `"`
		}
		writeScript(t, filepath.Join(bin, "dpkg-query"), dpkg)
		c := exec.Command(sh, "-c", appGPUScript("dev1"))
		c.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
		out, err := c.CombinedOutput()
		if (err != nil) != tc.wantErr {
			t.Fatalf("%s: err = %v, wantErr %v (out=%q)", tc.name, err, tc.wantErr, out)
		}
		if !strings.Contains(string(out), tc.want) {
			t.Errorf("%s: output %q lacks %q", tc.name, out, tc.want)
		}
		if !tc.wantErr {
			if !hasLine(string(out), appGPUNoRenderNode) {
				t.Errorf("%s: output %q lacks %s", tc.name, out, appGPUNoRenderNode)
			}
			if !strings.Contains(string(out), "pvm qemu use --vm dev1 --no-virgl") {
				t.Errorf("%s: output %q names no next step", tc.name, out)
			}
		}
	}
}

// An app whose snap misses a content plug, as Firefox without gpu-2604,
// is named with the commands that connect it.
func TestSnapPlugCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("runs a shell script")
	}
	bin := t.TempDir()
	fake := `#!/bin/sh
case "$1" in
list) [ "$2" = firefox ] ;;
connections) printf '%s\n' \
  'Interface          Plug                    Slot                Notes' \
  'content            firefox:gpu-2604        -                   -' \
  'content[gnome]     firefox:gnome-46-2404   gnome-46-2404:gnome -' \
  'desktop            firefox:desktop         :desktop            -' \
  'content            other:gpu-2604          -                   -' ;;
esac
`
	if err := os.WriteFile(filepath.Join(bin, "snap"), []byte(fake), 0o755); err != nil {
		t.Fatal(err)
	}
	run := func(snap string) string {
		cmd := exec.Command("sh", "-c", "set -e\n"+snapPlugCheck(snap))
		cmd.Env = append(os.Environ(), "PATH="+bin+":"+os.Getenv("PATH"))
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("%s: %v\n%s", snap, err, out)
		}
		return string(out)
	}
	out := run("firefox")
	plugs := snapUnconnected("noise\n" + out)
	if len(plugs) != 1 || plugs[0].plug != "firefox:gpu-2604" {
		t.Fatalf("plugs = %+v from %q", plugs, out)
	}
	if out := run("gedit"); out != "" {
		t.Fatalf("not a snap: %q", out)
	}
	err := snapPlugsError("dev1", []snapPlug{{"firefox:gpu-2604", "mesa-2604"}})
	want := "connect it with `pvm ssh dev1 'sudo snap install mesa-2604; sudo snap connect firefox:gpu-2604 mesa-2604'`"
	if !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %v", err)
	}
	if got := snapUnconnected(appSnapUnconnected + " firefox:gpu-2604 mesa-2604\n"); len(got) != 1 || got[0].provider != "mesa-2604" {
		t.Fatalf("provider = %+v", got)
	}
}

// The server script installs gnome-keyring and python3-gi when --keyring
// is not off and either is missing, and stops with an error when it cannot.
func TestAppKeyringDependencies(t *testing.T) {
	server := appServerScript("skip", "host", false)
	for _, want := range []string{
		`command -v gnome-keyring-daemon`,
		`python3 -c 'import gi'`,
		`install -y --no-install-recommends gnome-keyring python3-gi`,
		`and pvm could not install them`,
	} {
		if !strings.Contains(server, want) {
			t.Errorf("server script lacks %q", want)
		}
	}
	if strings.Contains(appServerScript("skip", "off", false), `if [ "$keyring" != off ] && command -v gnome-keyring-daemon`) {
		t.Error("server script still skips the keyring silently when gnome-keyring-daemon is missing")
	}
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Skip("no sh")
	}
	for _, tc := range []struct {
		name                 string
		mode                 string
		haveDaemon, haveGI   bool
		haveApt, aptSucceeds bool
		wantCode             int
		wantApt, wantUnlock  bool
		wantErr              string
	}{
		{name: "off", mode: "off", wantCode: 0},
		{name: "installed", mode: "host", haveDaemon: true, haveGI: true, wantCode: 0, wantUnlock: true},
		{name: "installs both", mode: "host", haveApt: true, aptSucceeds: true, wantCode: 0, wantApt: true, wantUnlock: true},
		{name: "installs missing gi", mode: "host", haveDaemon: true, haveApt: true, aptSucceeds: true, wantCode: 0, wantApt: true, wantUnlock: true},
		{name: "no apt", mode: "host", haveApt: false, wantCode: 1, wantErr: "needs gnome-keyring and python3-gi"},
		{name: "apt fails", mode: "host", haveApt: true, aptSucceeds: false, wantCode: 1, wantApt: true, wantErr: "could not install them"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			bin := t.TempDir()
			state := filepath.Join(bin, "state")
			log := filepath.Join(bin, "log")
			dFlag, gFlag := "0", "0"
			if tc.haveDaemon {
				dFlag = "1"
				writeScript(t, filepath.Join(bin, "gnome-keyring-daemon"), "exit 0")
			}
			if tc.haveGI {
				gFlag = "1"
			}
			os.WriteFile(state, []byte(dFlag+" "+gFlag+"\n"), 0o600)
			writeScript(t, filepath.Join(bin, "python3"), `if [ "$1" = "-c" ]; then [ "$(cut -d' ' -f2 "`+state+`")" = 1 ]; exit $?; fi
echo "unlock $2" >> "`+log+`"`)
			if tc.haveApt {
				aptBody := `echo "apt $*" >> "` + log + `"`
				if tc.aptSucceeds {
					aptBody += `
for arg in "$@"; do
  if [ "$arg" = "install" ]; then
    printf '1 1\n' > "` + state + `"
    cat > "` + filepath.Join(bin, "gnome-keyring-daemon") + `" <<'EOF'
#!/bin/sh
exit 0
EOF
    chmod 755 "` + filepath.Join(bin, "gnome-keyring-daemon") + `"
  fi
done`
				} else {
					aptBody += "\nexit 1"
				}
				writeScript(t, filepath.Join(bin, "apt-get"), aptBody)
				writeScript(t, filepath.Join(bin, "sudo"), `while [ "$1" = "-n" ] || [ "$1" = "env" ] || [ "${1#*=}" != "$1" ]; do shift; done; exec "$@"`)
			}
			d := t.TempDir()
			os.WriteFile(filepath.Join(d, "keyring.py"), []byte("# stub\n"), 0o600)
			cmd := exec.Command(sh, "-c", "set -e\nd="+shellQuote(d)+"\nkeyring="+shellQuote(tc.mode)+"\nkeyring_pw=pw\n"+appKeyringScript())
			cmd.Env = append(os.Environ(), "PATH="+bin+":/usr/bin:/bin")
			out, err := cmd.CombinedOutput()
			code := 0
			if ee, ok := err.(*exec.ExitError); ok {
				code = ee.ExitCode()
			} else if err != nil {
				t.Fatalf("run: %v", err)
			}
			if code != tc.wantCode {
				t.Fatalf("exit = %d, want %d; output:\n%s", code, tc.wantCode, out)
			}
			logged, _ := os.ReadFile(log)
			gotApt := strings.Contains(string(logged), "apt ")
			gotUnlock := strings.Contains(string(logged), "unlock ")
			if gotApt != tc.wantApt || gotUnlock != tc.wantUnlock {
				t.Errorf("apt=%v (want %v), unlock=%v (want %v); log=%q", gotApt, tc.wantApt, gotUnlock, tc.wantUnlock, logged)
			}
			if tc.wantErr != "" && !strings.Contains(string(out), tc.wantErr) {
				t.Errorf("output %q lacks %q", out, tc.wantErr)
			}
		})
	}
}

func TestAppLaunchScriptGuestScale(t *testing.T) {
	base := appLaunchScriptScaled(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}, "", "", 0, "off", false, false, 1, 96)
	for _, unwanted := range []string{"xrdb -merge", "GDK_DPI_SCALE", "GDK_SCALE", "QT_SCALE_FACTOR", "QT_FONT_DPI", "--force-device-scale-factor"} {
		if strings.Contains(base, unwanted) {
			t.Errorf("1x launch script unexpectedly contains %q", unwanted)
		}
	}

	s125 := appLaunchScriptScaled(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}, "", "", 0, "off", false, false, 1.25, 120)
	for _, want := range []string{
		"Xft.dpi: 120",
		"xrdb -merge",
		"-E QT_AUTO_SCREEN_SCALE_FACTOR=0",
		"-E QT_FONT_DPI=96",
		"-E QT_SCALE_FACTOR=1.25",
		"--force-device-scale-factor=1.25",
	} {
		if !strings.Contains(s125, want) {
			t.Errorf("1.25x launch script lacks %q", want)
		}
	}
	for _, unwanted := range []string{"GDK_DPI_SCALE", "GDK_SCALE"} {
		if strings.Contains(s125, unwanted) {
			t.Errorf("1.25x launch script should not set %q (Xft.dpi already scales GTK)", unwanted)
		}
	}

	s200 := appLaunchScriptScaled(&appRecord{ID: "gedit", Kind: "cmd", Argv: []string{"gedit"}}, "", "", 0, "off", false, false, 2, 192)
	for _, want := range []string{
		"Xft.dpi: 192",
		"-E GDK_SCALE=2",
		"-E GDK_DPI_SCALE=0.5",
		"-E QT_AUTO_SCREEN_SCALE_FACTOR=0",
		"-E QT_FONT_DPI=96",
		"-E QT_SCALE_FACTOR=2",
		"--force-device-scale-factor=2",
	} {
		if !strings.Contains(s200, want) {
			t.Errorf("2x launch script lacks %q", want)
		}
	}

	web125 := appLaunchScriptScaled(&appRecord{ID: "mail", Kind: "url", URL: "https://example.com/"}, "", "", 0, "off", false, false, 1.25, 120)
	if !strings.Contains(web125, "Xft.dpi: 120") || !strings.Contains(web125, "xrdb -merge") {
		t.Errorf("1.25x webapp script lacks Xft.dpi xrdb merge")
	}
}

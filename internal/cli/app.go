package cli

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/huangzheng2016/pvm/internal/apps"
	"github.com/huangzheng2016/pvm/internal/config"
	"github.com/huangzheng2016/pvm/internal/daemon"
	"github.com/huangzheng2016/pvm/internal/hostdpi"
	"github.com/huangzheng2016/pvm/internal/image"
	"github.com/huangzheng2016/pvm/internal/paths"
	"github.com/huangzheng2016/pvm/internal/progress"
	"github.com/huangzheng2016/pvm/internal/qemu"
)

const appUsage = `[<vm>] <url> [--name ID] [--kiosk] [--no-attach] [--yes]
       pvm app [<vm>] [--name ID] [--no-attach] [--yes] -- <command> [args...]
       pvm app ls [<vm>]
       pvm app catalog
       pvm app install [<vm>] <id>... [--yes]
       pvm app upgrade [<vm>] [<id>... | --all] [-y|--yes] [--json]
       pvm app uninstall [<vm>] <id>... [-y|--yes] [--json]
       pvm app source ls | add <name> <url> --key <key-or-file> | rm <name> | sync [<name>]
       pvm app plugin ls | install <id|file|url> [--key <key-or-file>] [--allow-unsigned] [--override] | rm <id> | keygen | pack | sign | verify
       pvm app stop [<vm>] [<id> | --all]
       pvm app attach [<vm>] [--yes]
       pvm app config [<vm>] [--clipboard off|to-guest|to-host|both] [--drop on|off] [--notifications on|off] [--audio off|out|both] [--audio-silence skip|send] [--render-cpus N] [--gpu off|gl] [--scale 1|1.25|1.5|2] [--keyring off|host] [--passkeys off|host] [--motion default|system|reduce|full] [--touch scroll|mouse|off]`

type appView struct {
	VM    string   `json:"vm"`
	ID    string   `json:"id"`
	Kind  string   `json:"kind"`
	Argv  []string `json:"argv"`
	URL   string   `json:"url"`
	Kiosk bool     `json:"kiosk"`
	State string   `json:"state"`
}

type appAttach struct {
	Port         int     `json:"port"`
	PasswordFile string  `json:"password_file"`
	Title        string  `json:"title"`
	Clipboard     string  `json:"clipboard"`
	Drop          bool    `json:"drop"`
	Notifications bool    `json:"notifications"`
	Audio         string  `json:"audio"`
	Scale        float64 `json:"scale"`
	Touch        string  `json:"touch"`
	Connected    bool    `json:"connected"`
	// Desktop is set for pvm desktop's server: the clipboard bridge then
	// serves the desktop's display.
	Desktop bool `json:"desktop"`
}

func CmdApp(args []string) int {
	if len(args) == 0 {
		return fatalf("usage: pvm app %s", appUsage)
	}
	p, err := mustPaths()
	if err != nil {
		return fatalf("%v", err)
	}
	switch args[0] {
	case "ls", "list":
		if len(args) > 2 {
			return fatalf("usage: pvm app ls [<vm>]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		path := "/v1/apps"
		if len(args) == 2 {
			path = "/v1/vms/" + args[1] + "/apps"
		}
		var out struct {
			Apps      []appView           `json:"apps"`
			Installed map[string][]string `json:"installed"`
		}
		if err := c.Get(path, &out); err != nil {
			return fatalf("%v", err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "VM\tID\tSTATE\tRUNS")
		for _, a := range out.Apps {
			runs := a.URL
			if a.Kind == "cmd" {
				runs = strings.Join(a.Argv, " ")
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\n", a.VM, a.ID, a.State, runs)
		}
		tw.Flush()
		if len(out.Installed) > 0 {
			fmt.Println()
			fmt.Fprintln(tw, "VM\tINSTALLED")
			for _, vm := range slices.Sorted(maps.Keys(out.Installed)) {
				fmt.Fprintf(tw, "%s\t%s\n", vm, strings.Join(out.Installed[vm], ", "))
			}
			tw.Flush()
		}
		return 0
	case "catalog":
		if len(args) > 1 {
			return fatalf("usage: pvm app catalog")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		var catalog []catalogApp
		if err := c.Get("/v1/apps/catalog", &catalog); err != nil {
			return fatalf("%v", err)
		}
		tw := tabwriter.NewWriter(os.Stdout, 0, 2, 2, ' ', 0)
		fmt.Fprintln(tw, "ID\tNAME\tSOURCE\tWINDOW\tDESCRIPTION")
		for _, a := range catalog {
			window := "no"
			if a.Window {
				window = "yes"
			}
			fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\n", a.ID, a.Name, a.Source, window, a.Description)
		}
		tw.Flush()
		return 0
	case "install":
		return cmdAppInstall(p, args[1:])
	case "upgrade":
		return cmdAppUpgrade(p, args[1:])
	case "uninstall":
		return cmdAppUninstall(p, args[1:])
	case "source":
		return cmdAppSource(p, args[1:])
	case "plugin":
		return cmdAppPlugin(p, args[1:])
	case "stop":
		fs := newFlagSet("app stop", "[<vm>] [<id> | --all]")
		all := fs.Bool("all", false, "stop every app in the vm")
		if err := fs.Parse(partitionFlags(args[1:])); err != nil {
			return 2
		}
		if fs.NArg() > 2 || (fs.NArg() == 0 && !*all) || (fs.NArg() == 2 && *all) {
			return fatalf("usage: pvm app stop [<vm>] <id> | pvm app stop [<vm>] --all")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		vmName, id := "", ""
		switch fs.NArg() {
		case 2:
			vmName, id = fs.Arg(0), fs.Arg(1)
		case 1:
			// one word is the vm with --all, otherwise the app id
			if *all {
				vmName = fs.Arg(0)
			} else {
				id = fs.Arg(0)
			}
		}
		if vmName, _, _, err = resolveVM(c, p, vmName); err != nil {
			return fatalf("%v", err)
		}
		path := "/v1/vms/" + vmName + "/apps"
		if id != "" {
			path += "/" + id
		}
		var out struct {
			Stopped []string `json:"stopped"`
		}
		if err := c.Delete(path, &out); err != nil {
			return fatalf("%v", err)
		}
		if len(out.Stopped) == 0 {
			fmt.Printf("no apps were running in %s\n", vmName)
		} else {
			fmt.Printf("stopped %s in %s\n", strings.Join(out.Stopped, ", "), vmName)
		}
		return 0
	case "attach":
		fs := newFlagSet("app attach", "[<vm>] [--yes]")
		yes := fs.Bool("yes", false, "start a stopped vm without asking")
		if err := fs.Parse(partitionFlags(args[1:])); err != nil {
			return 2
		}
		if fs.NArg() > 1 {
			return fatalf("usage: pvm app attach [<vm>] [--yes]")
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		vmName, _, _, err := resolveVM(c, p, fs.Arg(0))
		if err != nil {
			return fatalf("%v", err)
		}
		if err := vmUp(c, vmName, *yes); err != nil {
			return fatalf("%v", err)
		}
		var att appAttach
		if err := prepareApp(c, vmName); err != nil {
			return fatalf("%v", err)
		}
		if err := c.Post("/v1/vms/"+vmName+"/apps/attach?force=1", nil, &att); err != nil {
			return fatalf("%v", err)
		}
		if err := startXpraClient(vmName, att); err != nil {
			return fatalf("%v", err)
		}
		fmt.Printf("xpra client started for %s\n", vmName)
		return 0
	case "config":
		const usage = "[<vm>] [--clipboard off|to-guest|to-host|both] [--drop on|off] [--notifications on|off] [--audio off|out|both] [--audio-silence skip|send] [--render-cpus N] [--gpu off|gl] [--scale 1|1.25|1.5|2] [--keyring off|host] [--passkeys off|host] [--motion default|system|reduce|full] [--touch scroll|mouse|off]"
		fs := newFlagSet("app config", usage)
		clip := fs.String("clipboard", "", "off, to-guest (host to vm), to-host (vm to host) or both")
		drop := fs.String("drop", "", "on: files dropped on the vm's windows upload into ~/Downloads in the vm")
		notifications := fs.String("notifications", "", "on: desktop notifications from apps in the vm appear on this host, prefixed with the vm name; or off")
		audio := fs.String("audio", "", "out (vm sound on the host speakers), both (also the host microphone into the vm) or off")
		silence := fs.String("audio-silence", "", "skip (default: no sound is sent while the vm plays none, which saves cpu) or send")
		renderCPUs := fs.Int("render-cpus", -1, "vCPUs the renderers of Chromium and Electron apps may use (default 2; 0: no limit)")
		gpu := fs.String("gpu", "", "how Chromium and Electron apps draw: off (default: in software, which reaches the host at more frames a second) or gl (on the vm's virgl GPU, which takes less cpu)")
		keyring := fs.String("keyring", "", "off (default: pvm leaves the vm's keyring alone) or host (the login keyring is encrypted with a password kept on this host and unlocked before apps start)")
		passkeys := fs.String("passkeys", "", "off (default) or host (per-vm encrypted passkey vault on this host, exposed as a virtual FIDO2 token with host user verification)")
		motion := fs.String("motion", "", "whether apps in the vm animate: system (follow this host's setting), reduce, full, or default (reduce on the compatible cpu of windows, else system)")
		touch := fs.String("touch", "", "touchscreen input on Windows hosts: scroll (default: native XInput 2.2 multitouch for 1:1 scrolling, pinch-zoom, selection handles and long-press menus, with gesture fallback on Xvfb), mouse (finger acts as left mouse button), or off (ignore finger touch)")
		scale := fs.String("scale", "", "client window enlargement: 1 (default: apps scale crisply inside the vm to match a HiDPI host), or 1.25, 1.5, 2 (client enlarges fewer pixels, faster and softer)")
		if err := fs.Parse(flagsFirst(fs, args[1:])); err != nil {
			return 2
		}
		if fs.NArg() > 1 || (*drop != "" && *drop != "on" && *drop != "off") || (*notifications != "" && *notifications != "on" && *notifications != "off") {
			return fatalf("usage: pvm app config %s", usage)
		}
		body := map[string]any{}
		if *clip != "" {
			body["clipboard"] = *clip
		}
		if *drop != "" {
			body["drop"] = *drop == "on"
		}
		if *notifications != "" {
			body["notifications"] = *notifications == "on"
		}
		if *audio != "" {
			body["audio"] = *audio
		}
		if *silence != "" {
			body["audio_silence"] = *silence
		}
		if *renderCPUs >= 0 {
			body["render_cpus"] = *renderCPUs
		} else if *renderCPUs != -1 {
			return fatalf("--render-cpus must be 0 (no limit) or more")
		}
		if *scale != "" {
			v, err := strconv.ParseFloat(*scale, 64)
			if err != nil {
				return fatalf("--scale must be 1, 1.25, 1.5 or 2")
			}
			body["scale"] = v
		}
		if *keyring != "" {
			body["keyring"] = *keyring
		}
		if *passkeys != "" {
			body["passkeys"] = *passkeys
		}
		if *gpu != "" {
			body["gpu"] = *gpu
		}
		if *motion != "" {
			body["motion"] = *motion
		}
		if *touch != "" {
			body["touch"] = *touch
		}
		c, err := ensureDaemon(p)
		if err != nil {
			return fatalf("%v", err)
		}
		vmName, _, _, err := resolveVM(c, p, fs.Arg(0))
		if err != nil {
			return fatalf("%v", err)
		}
		var out struct {
			Clipboard     string  `json:"clipboard"`
			Drop          bool    `json:"drop"`
			Notifications bool    `json:"notifications"`
			Audio         string  `json:"audio"`
			AudioSilence string  `json:"audio_silence"`
			RenderCPUs   int     `json:"render_cpus"`
			Scale        float64 `json:"scale"`
			Keyring      string  `json:"keyring"`
			Passkeys     string  `json:"passkeys"`
			GPU          string  `json:"gpu"`
			Motion       string  `json:"motion"`
			MotionMode   string  `json:"motion_mode"`
			Touch        string  `json:"touch"`
			Virgl        bool    `json:"virgl"`
			VirglNext    bool    `json:"virgl_next"`
			VirglOffNext bool    `json:"virgl_off_next"`
			VirglOK      bool    `json:"virgl_ok"`
			RunningApps  int     `json:"running_apps"`
			// Attached is a client connected to the vm; RescaleError says
			// why its windows were not sized for a new scale.
			Attached     bool   `json:"attached"`
			RescaleError string `json:"rescale_error"`
			// DesktopAttached is a client of pvm desktop --modern.
			DesktopAttached bool `json:"desktop_attached"`
		}
		if err := c.Put("/v1/vms/"+vmName+"/apps/config", body, &out); err != nil {
			return fatalf("%v", err)
		}
		dropS := "off"
		if out.Drop {
			dropS = "on"
		}
		notifS := "off"
		if out.Notifications {
			notifS = "on"
		}
		renderS := "no limit"
		if out.RenderCPUs > 0 {
			renderS = strconv.Itoa(out.RenderCPUs)
		}
		motionS := out.Motion
		if out.Motion == "default" {
			motionS += " (" + out.MotionMode + ")"
		}
		fmt.Printf("%s: clipboard %s, drop %s, notifications %s, audio %s, audio silence %s, render cpus %s, gpu %s, scale %s, keyring %s, passkeys %s, motion %s, touch %s\n", vmName, out.Clipboard, dropS, notifS, out.Audio, out.AudioSilence, renderS, out.GPU, strconv.FormatFloat(out.Scale, 'f', -1, 64), out.Keyring, out.Passkeys, motionS, out.Touch)
		if out.Clipboard == "to-guest" || out.Clipboard == "both" {
			fmt.Println("host clipboard content enters the vm when one of its windows comes to the front, and when you copy while it is there")
		}
		if out.Audio == "both" {
			fmt.Println("the host's default microphone records into the vm while a client is attached")
		}
		if out.Drop {
			fmt.Println("files dropped on its windows upload into ~/Downloads in the vm; files the vm sends need your confirmation")
		}
		if out.Notifications {
			fmt.Printf("notifications from apps in %s appear on this host, prefixed with [%s]\n", vmName, vmName)
		}
		appChanged := false
		if _, ok := body["render_cpus"]; ok {
			fmt.Println("render cpus apply to apps started from now on")
			appChanged = true
			delete(body, "render_cpus")
		}
		if _, ok := body["gpu"]; ok {
			fmt.Println("the gpu setting applies to Chromium and Electron apps started from now on")
			appChanged = true
			if out.GPU == "gl" && (!out.Virgl || out.VirglOffNext) {
				if code := offerVirgl(p, vmName, out.VirglNext, out.VirglOK); code != 0 {
					return code
				}
			}
			delete(body, "gpu")
		}
		if _, ok := body["motion"]; ok {
			fmt.Println("the motion setting applies to apps started from now on")
			appChanged = true
			delete(body, "motion")
		}
		if appChanged && out.RunningApps > 0 {
			fmt.Printf("open apps in %s keep their previous setting until stopped and started again\n", vmName)
		}
		if _, ok := body["keyring"]; ok {
			if out.Keyring == "host" {
				fmt.Println("the login keyring in the vm gets a password kept on this host, and is unlocked before apps start, from the next app start or attach on")
			} else {
				fmt.Println("pvm no longer unlocks the keyring in the vm: once the vm restarts, apps that kept secrets in it, such as Claude Desktop, ask for its password or must sign in again")
			}
			delete(body, "keyring")
		}
		if _, ok := body["passkeys"]; ok {
			if out.Passkeys == "host" {
				fmt.Printf("passkeys for %s are stored in an encrypted vault on this host and require host verification on every registration and sign-in\n", vmName)
			} else {
				fmt.Printf("virtual passkey device disabled for %s; existing passkeys remain stored on this host\n", vmName)
			}
			delete(body, "passkeys")
		}
		if len(body) == 0 {
			return 0
		}
		// the rest is the client's: a connected one is attached again
		if out.DesktopAttached {
			var att appAttach
			if err := c.Post("/v1/vms/"+vmName+"/desktop/xpra?force=1", nil, &att); err != nil {
				return fatalf("the setting is saved, but opening the desktop again failed: %v; run pvm desktop %s", err, vmName)
			}
			if err := startXpraClient(vmName, att); err != nil {
				return fatalf("the setting is saved, but opening the desktop again failed: %v; run pvm desktop %s", err, vmName)
			}
			fmt.Printf("opened the desktop of %s again, so it applies there now\n", vmName)
		}
		if !out.Attached {
			if !out.DesktopAttached {
				fmt.Printf("it applies the next time its windows are attached: pvm app attach %s\n", vmName)
			}
			return 0
		}
		if out.RescaleError != "" {
			fmt.Fprintf(os.Stderr, "its windows were not resized for the new scale: %s\n", out.RescaleError)
		}
		var att appAttach
		if err := c.Post("/v1/vms/"+vmName+"/apps/attach?force=1", nil, &att); err != nil {
			return fatalf("the setting is saved, but attaching the windows again failed: %v; run pvm app attach %s", err, vmName)
		}
		if err := startXpraClient(vmName, att); err != nil {
			return fatalf("the setting is saved, but attaching the windows again failed: %v; run pvm app attach %s", err, vmName)
		}
		fmt.Printf("attached the windows of %s again, so it applies now\n", vmName)
		return 0
	case "__clipboard":
		return cmdAppClipboardBridge(p, args[1:])
	case "__drop":
		return cmdAppDrop(p, args[1:])
	case "__notify":
		return cmdAppNotify(p, args[1:])
	}
	return cmdAppStart(p, args)
}

func cmdAppStart(p *paths.Paths, args []string) int {
	var cmd []string
	if i := indexOf(args, "--"); i >= 0 {
		args, cmd = args[:i], args[i+1:]
	}
	fs := newFlagSet("app", appUsage)
	name := fs.String("name", "", "app id (default: derived from the command or URL)")
	kiosk := fs.Bool("kiosk", false, "open the URL full screen")
	noAttach := fs.Bool("no-attach", false, "start the app without opening a host window")
	yes := fs.Bool("yes", false, "start a stopped vm without asking")
	if err := fs.Parse(flagsFirst(fs, args)); err != nil {
		return 2
	}
	pos := fs.Args()
	body := map[string]any{"id": *name, "kiosk": *kiosk, "host_scale": hostdpi.DisplayScale()}
	vmName := ""
	switch {
	case len(pos) <= 1 && len(cmd) > 0:
		body["argv"] = cmd
		if len(pos) == 1 {
			vmName = pos[0]
		}
	case (len(pos) == 1 || len(pos) == 2) && len(cmd) == 0:
		target := pos[len(pos)-1]
		u, err := url.Parse(target)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			if len(pos) == 1 {
				return fatalf("%q is not a URL; to run a command use: pvm app -- %s", target, target)
			}
			return fatalf("%q is not a URL; to run a command use: pvm app %s -- %s", target, pos[0], target)
		}
		body["url"] = target
		if len(pos) == 2 {
			vmName = pos[0]
		}
	default:
		return fatalf("usage: pvm app %s", appUsage)
	}
	client := ""
	versionOK := make(chan error, 1)
	if !*noAttach {
		// fail before starting anything in the guest; the version check
		// runs meanwhile
		var err error
		if client, err = locateXpraClient(); err != nil {
			return fatalf("%v", err)
		}
		go func() { versionOK <- xpraVersionOK(client) }()
	} else {
		versionOK <- nil
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return fatalf("%v", err)
	}
	vmName, ws, rel, err := resolveVM(c, p, vmName)
	if err != nil {
		return fatalf("%v", err)
	}
	// web apps share one Firefox, which has its working directory already
	if dir, ok := guestDir(ws, rel); ok && len(cmd) > 0 {
		body["cwd"], body["cwd_root"] = dir, ws.GuestPath
	}
	if err := vmUp(c, vmName, *yes); err != nil {
		return fatalf("%v", err)
	}
	if err := prepareApp(c, vmName); err != nil {
		return fatalf("%v", err)
	}
	if err := <-versionOK; err != nil {
		return fatalf("%v", err)
	}
	// a client that has to start does so while the app starts: each
	// took seconds
	clientStarted := false
	clientErr := make(chan error, 1)
	if !*noAttach {
		var att appAttach
		if err := c.Post("/v1/vms/"+vmName+"/apps/attach?serve=1", nil, &att); err != nil {
			return fatalf("%v", err)
		}
		if !att.Connected {
			clientStarted = true
			go func() { clientErr <- startXpraClientAt(vmName, client, att) }()
		}
	}
	if !clientStarted {
		clientErr <- nil
	}
	fmt.Fprintf(os.Stderr, "starting in %s...\n", vmName)
	var out struct {
		App    appView   `json:"app"`
		Attach appAttach `json:"attach"`
		Note   string    `json:"note"`
	}
	if err := c.Post("/v1/vms/"+vmName+"/apps", body, &out); err != nil {
		if clientStarted {
			closeIdleAppServer(c, vmName, clientErr)
		}
		return fatalf("%v", err)
	}
	if err := <-clientErr; err != nil {
		return fatalf("%v; the app runs, retry with `pvm app attach %s`", err, vmName)
	}
	if out.Note != "" {
		fmt.Fprintf(os.Stderr, "pvm: %s\n", out.Note)
	}
	fmt.Printf("started %s in %s\n", out.App.ID, vmName)
	switch {
	case *noAttach:
		fmt.Printf("open its window with: pvm app attach %s\n", vmName)
	case clientStarted && out.Attach.Connected:
		fmt.Println("xpra client started; its window opens shortly")
	case out.Attach.Connected:
		fmt.Println("its window opens in the running xpra client")
	default:
		if err := startXpraClientAt(vmName, client, out.Attach); err != nil {
			return fatalf("%v; the app runs, retry with `pvm app attach %s`", err, vmName)
		}
		fmt.Println("xpra client started; its window opens shortly")
	}
	return 0
}

// closeIdleAppServer stops the Xpra server, and so the client started for
// an app that then failed, unless other apps run there; such a client has
// no window to close.
func closeIdleAppServer(c *daemon.Client, vm string, clientErr <-chan error) {
	<-clientErr
	var list struct {
		Apps []appView `json:"apps"`
	}
	if err := c.Get("/v1/vms/"+vm+"/apps", &list); err != nil || len(list.Apps) > 0 {
		return
	}
	if err := c.Delete("/v1/vms/"+vm+"/apps", nil); err != nil {
		fmt.Fprintf(os.Stderr, "pvm: close the xpra client: %v; run `pvm app stop %s --all`\n", err, vm)
	}
}

// flagsFirst moves flags before positionals so flag.Parse sees them; a
// value flag takes the next word, a bool flag does not.
func flagsFirst(fs *flag.FlagSet, args []string) []string {
	var flags, pos []string
	for i := 0; i < len(args); i++ {
		a := args[i]
		if !strings.HasPrefix(a, "-") || a == "-" {
			pos = append(pos, a)
			continue
		}
		flags = append(flags, a)
		name, _, hasValue := strings.Cut(strings.TrimLeft(a, "-"), "=")
		f := fs.Lookup(name)
		if hasValue || f == nil {
			continue
		}
		if b, ok := f.Value.(interface{ IsBoolFlag() bool }); ok && b.IsBoolFlag() {
			continue
		}
		if i+1 < len(args) {
			flags = append(flags, args[i+1])
			i++
		}
	}
	return append(append(flags, "--"), pos...)
}

func indexOf(args []string, s string) int {
	for i, a := range args {
		if a == s {
			return i
		}
	}
	return -1
}

// findXpraClient returns the host Xpra client: PVM_XPRA, the copy the
// Windows installer puts next to pvm, or a system install.
func findXpraClient() (string, error) {
	p, err := locateXpraClient()
	if err != nil {
		return "", err
	}
	return p, xpraVersionOK(p)
}

// locateXpraClient finds the client without checking its version, which
// runs it and so takes most of a second.
func locateXpraClient() (string, error) {
	if p := os.Getenv("PVM_XPRA"); p != "" {
		if _, err := os.Stat(p); err != nil {
			return "", fmt.Errorf("PVM_XPRA: %w", err)
		}
		return p, nil
	}
	var cands []string
	switch runtime.GOOS {
	case "windows":
		if exe, err := os.Executable(); err == nil {
			cands = append(cands, filepath.Join(filepath.Dir(exe), "xpra", "Xpra.exe"))
		}
		for _, env := range []string{"ProgramFiles", "ProgramW6432"} {
			if d := os.Getenv(env); d != "" {
				cands = append(cands, filepath.Join(d, "Xpra", "Xpra.exe"))
			}
		}
	case "darwin":
		cands = append(cands, "/Applications/Xpra.app/Contents/MacOS/Xpra")
	default:
		if p, err := exec.LookPath("xpra"); err == nil {
			cands = append(cands, p)
		}
	}
	for _, p := range cands {
		if _, err := os.Stat(p); err == nil {
			return p, nil
		}
	}
	return "", fmt.Errorf("no Xpra %s.x client found; %s (or set PVM_XPRA to its path)", image.XpraVersion, xpraInstallHint(runtime.GOOS))
}

func xpraInstallHint(goos string) string {
	switch goos {
	case "darwin":
		return "install the Xpra " + image.XpraVersion + ".x .dmg from https://xpra.org/dists/macos/ as /Applications/Xpra.app; Homebrew's cask may carry a newer release line that does not match the guest"
	case "windows":
		return "run the pvm installer again to install the Xpra " + image.XpraVersion + ".x client it carries"
	default:
		return "install the " + image.XpraVersion + ".x client from the xpra.org repository and pin it to " + image.XpraVersion + ".x, as its newest packages are a later release line (see `pvm skill`)"
	}
}

func xpraVersionHint(goos string) string {
	switch goos {
	case "darwin":
		return "install the Xpra " + image.XpraVersion + ".x .dmg from https://xpra.org/dists/macos/ as /Applications/Xpra.app"
	case "windows":
		return "run the pvm installer matching this pvm version to install its Xpra " + image.XpraVersion + ".x client"
	default:
		return "pin the xpra packages to " + image.XpraVersion + ".* in /etc/apt/preferences.d; see `pvm skill`"
	}
}

// xpraVersionOK requires the client's release line to match the guest's.
func xpraVersionOK(client string) error {
	bin := client
	if runtime.GOOS == "windows" {
		// Xpra.exe is a GUI program; the console twin prints the version
		if cmd := filepath.Join(filepath.Dir(client), "Xpra_cmd.exe"); fileExists(cmd) {
			bin = cmd
		}
	}
	return xpraClientVersionOK(bin, client, runtime.GOOS)
}

func xpraClientVersionOK(bin, client, goos string) error {
	c := exec.Command(bin, "--version")
	out, err := c.Output()
	if err != nil {
		return fmt.Errorf("%s --version: %v", bin, err)
	}
	v := strings.TrimSpace(string(out))
	if i := strings.LastIndex(v, "\n"); i >= 0 {
		v = v[i+1:]
	}
	if !strings.HasPrefix(v, "xpra v"+image.XpraVersion+".") {
		return fmt.Errorf("%s is %q, which is incompatible; pvm app needs Xpra %s.x on host and guest (%s)", client, v, image.XpraVersion, xpraVersionHint(goos))
	}
	return nil
}

func fileExists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func startXpraClient(vm string, att appAttach) error {
	client, err := findXpraClient()
	if err != nil {
		return err
	}
	return startXpraClientAt(vm, client, att)
}

// xpraWindowMetadata is the Windows Xpra 6.5 client's own metadata list
// minus "decorations": windows that ask for no frame through
// _MOTIF_WM_HINTS, as Electron apps do, still get the host's title bar and
// buttons.
const xpraWindowMetadata = "title,icon-title,pid,iconic,size-constraints,class-instance,client-machine," +
	"transient-for,window-type,fullscreen,maximized,skip-taskbar,skip-pager,has-alpha,override-redirect," +
	"tray,modal,role,opacity,xid,group-leader,opaque-region,command,workspace,above,below,sticky," +
	"set-initial-position,requested-position,content-type,content-types,parent,relative-position,actions"

// startXpraClientAt starts the client detached; it outlives the CLI.
// Xpra's own clipboard only carries guest text and images to the host;
// host content goes in through the clipboard bridge, which sends it only
// while one of the VM's windows is in front, and the bridge also carries
// files the guest copies.
// xpraClientEnv is what the Xpra client's environment adds on goos at
// the window scale, with drop enabling file transfer and touch selecting
// touchscreen handling on Windows.
func xpraClientEnv(goos string, scale float64, drop bool, touch string) []string {
	var env []string
	if goos == "windows" {
		mode := touch
		if mode == "" {
			mode = "scroll"
		}
		env = append(env, "XPRA_METADATA_SUPPORTED="+xpraWindowMetadata, "PVM_TOUCH="+mode)
	}
	if scale > 1 {
		// the client enlarges a window it takes for text, such as gedit's,
		// with a bicubic filter at a scale like 1.25, on the CPU over the
		// whole window at every update: its frame acks took about 110 ms
		// for a dragged selection, and the server paces updates by them.
		// Bilinear, which other windows get already, took about 30.
		env = append(env, "XPRA_SCALING_FILTER=bilinear")
	}
	if goos == "darwin" && !drop {
		// without file transfer, the 6.5 macOS menu fails while building
		// its Server menu on an attribute only file transfer sets
		env = append(env, "XPRA_SHOW_UPLOAD_MENU=0")
	}
	return env
}

func startXpraClientAt(vm, client string, att appAttach) error {
	toGuest := att.Clipboard == "to-guest" || att.Clipboard == "both"
	toHost := att.Clipboard == "to-host" || att.Clipboard == "both"
	if toGuest && !clipboardBridgeSupported {
		return fmt.Errorf("the host clipboard cannot enter the vm from this host yet; use `pvm app config %s --clipboard to-host`", vm)
	}
	clip := []string{"--clipboard=no"}
	if att.Clipboard == "to-host" || att.Clipboard == "both" {
		clip = []string{"--clipboard=yes", "--clipboard-direction=to-client"}
	}
	args := append([]string{
		"attach", fmt.Sprintf("tcp://127.0.0.1:%d/", att.Port),
		"--password-file=" + att.PasswordFile,
		"--title=" + att.Title,
	}, clip...)
	// file transfer flows both ways in Xpra; ask lets dropped files upload
	// and makes the user confirm each file the guest sends
	files := "--file-transfer=no"
	if att.Drop {
		files = "--file-transfer=ask"
	}
	args = append(args, files,
		"--open-files=no", "--open-url=no",
		"--printing=no", "--webcam=no",
		"--notifications=no", "--tray=no", "--splash=no", "--reconnect=yes",
		// the client's defaults win over the server's: keep encoding fast
		"--min-speed=80", "--min-quality=50",
		// the server sends pictures only; testing the video decoders
		// took the Windows client 4 of its 8 s to start
		"--video-decoders=none",
	)
	// the host's default output and input devices
	switch att.Audio {
	case "both":
		args = append(args, "--speaker=on", "--microphone=on")
	case "out":
		args = append(args, "--speaker=on", "--microphone=no")
	default:
		args = append(args, "--speaker=no", "--microphone=no")
	}
	// the server's windows and DPI shrink by the scale and the client
	// enlarges them again; Xpra's own default is no scaling
	if att.Scale > 1 {
		args = append(args, "--desktop-scaling="+strconv.FormatFloat(att.Scale, 'f', -1, 64))
	}
	if runtime.GOOS == "windows" {
		// OpenGL painting on Windows slows the client's frame acks, and the
		// server paces updates by them: a full-window animation ran at 22
		// fps with it and 50 fps without, at a few percent of one core
		args = append(args, "--opengl=no")
		if p, err := paths.Default(); err == nil {
			if cfg, err := config.Load(p.ConfigFile()); err == nil {
				if err := qemu.SyncExeHostGPU(client, cfg.EffectiveHostGPU()); err != nil {
					fmt.Fprintf(os.Stderr, "pvm: set host GPU preference for %s: %v\n", client, err)
				}
			}
		}
	}
	c := exec.Command(client, args...)
	env := xpraClientEnv(runtime.GOOS, att.Scale, att.Drop, att.Touch)
	if att.Drop {
		if self, err := os.Executable(); err == nil && self != "" {
			env = append(env, "PVM_DROP_VM="+vm, "PVM_DROP_BIN="+self)
		}
	}
	if len(env) > 0 {
		c.Env = append(os.Environ(), env...)
	}
	logPath := filepath.Join(filepath.Dir(att.PasswordFile), "client.log")
	if f, err := os.OpenFile(logPath, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
		c.Stdout, c.Stderr = f, f
		defer f.Close()
	}
	if runtime.GOOS == "windows" {
		// the GUI client writes no console output, only its own log
		logPath = filepath.Join(os.Getenv("LOCALAPPDATA"), "Xpra", "Xpra.log")
	}
	detachClient(c)
	if err := c.Start(); err != nil {
		return fmt.Errorf("start xpra client: %w", err)
	}
	// an immediate exit means bad arguments or a refused connection
	done := make(chan error, 1)
	go func() { done <- c.Wait() }()
	select {
	case err := <-done:
		return fmt.Errorf("xpra client exited right away (%v); see %s", err, logPath)
	case <-time.After(3 * time.Second):
	}
	if clipboardBridgeSupported && (toGuest || toHost) {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		bargs := []string{"app", "__clipboard", vm, strconv.Itoa(c.Process.Pid), filepath.Dir(client), att.Clipboard}
		if att.Desktop {
			bargs = append(bargs, "desktop")
		}
		b := exec.Command(self, bargs...)
		logName := "clipboard.log"
		if att.Desktop {
			logName = "clipboard-desktop.log"
		}
		if f, err := os.OpenFile(filepath.Join(filepath.Dir(att.PasswordFile), logName), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
			b.Stdout, b.Stderr = f, f
			defer f.Close()
		}
		detachClient(b)
		if err := b.Start(); err != nil {
			return fmt.Errorf("start clipboard bridge: %w", err)
		}
		b.Process.Release()
	}
	if att.Notifications {
		self, err := os.Executable()
		if err != nil {
			return err
		}
		nargs := []string{"app", "__notify", vm, strconv.Itoa(c.Process.Pid)}
		if att.Desktop {
			nargs = append(nargs, "desktop")
		}
		nb := exec.Command(self, nargs...)
		logName := "notify.log"
		if att.Desktop {
			logName = "notify-desktop.log"
		}
		if f, err := os.OpenFile(filepath.Join(filepath.Dir(att.PasswordFile), logName), os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600); err == nil {
			nb.Stdout, nb.Stderr = f, f
			defer f.Close()
		}
		detachClient(nb)
		if err := nb.Start(); err != nil {
			return fmt.Errorf("start notification bridge: %w", err)
		}
		nb.Process.Release()
	}
	if att.Clipboard == "off" {
		// otherwise copy and paste just do nothing, with no hint why
		fmt.Fprintf(os.Stderr, "clipboard is off for %s; turn it on with `pvm app config %s --clipboard both` and reattach\n", vm, vm)
	}
	return nil
}

// cmdAppClipboardBridge runs until the Xpra client exits; see
// runClipboardBridge.
func cmdAppClipboardBridge(p *paths.Paths, args []string) int {
	if len(args) != 4 && (len(args) != 5 || args[4] != "desktop") {
		return fatalf("usage: pvm app __clipboard <vm> <client-pid> <client-dir> <clipboard-mode> [desktop]")
	}
	// the desktop's Xpra server has a display of its own
	suffix := ""
	if len(args) == 5 {
		suffix = ":desktop"
	}
	pid, err := strconv.Atoi(args[1])
	if err != nil {
		return fatalf("bad pid %q", args[1])
	}
	c := daemon.NewClient(p)
	open := func(kind string) (io.ReadWriteCloser, error) {
		return c.Upgrade("/v1/vms/" + args[0] + "/stream?target=clip:" + kind + suffix)
	}
	mode := args[3]
	b := clipBridge{
		toGuest: mode == "to-guest" || mode == "both",
		toHost:  mode == "to-host" || mode == "both",
		send:    func(cc clipContent) error { return sendClipboard(open, cc) },
		openFiles: func() (io.ReadWriteCloser, error) {
			return c.Upgrade("/v1/vms/" + args[0] + "/stream?target=clipout:files" + suffix)
		},
		stage: filepath.Join(p.VMDir(args[0]), "app", "clipboard"),
	}
	if err := runClipboardBridge(args[0], pid, args[2], b); err != nil {
		return fatalf("%v", err)
	}
	return 0
}

// cmdAppDrop uploads host files and folders dropped on a VM window into
// ~/Downloads in the VM over pvm.stream.
func cmdAppDrop(p *paths.Paths, args []string) int {
	if len(args) < 2 {
		return fatalf("usage: pvm app __drop <vm> <path>...")
	}
	vmName := args[0]
	dropPaths := args[1:]
	if err := checkClipFiles(dropPaths); err != nil {
		return fatalf("%v", err)
	}
	c := daemon.NewClient(p)
	s, err := c.Upgrade("/v1/vms/" + vmName + "/stream?target=drop:files")
	if err != nil {
		return fatalf("open drop stream for %s: %v", vmName, err)
	}
	defer s.Close()
	if err := writeClipFiles(s, dropPaths); err != nil {
		return fatalf("send dropped files to %s: %v", vmName, err)
	}
	if cw, ok := s.(interface{ CloseWrite() error }); ok {
		_ = cw.CloseWrite()
	}
	if _, err := io.Copy(io.Discard, s); err != nil {
		return fatalf("finish drop to %s: %v", vmName, err)
	}
	return 0
}

type catalogApp struct {
	ID          string `json:"id"`
	Name        string `json:"name"`
	Description string `json:"description"`
	Source      string `json:"source"`
	Window      bool   `json:"window"`
}

const appInstallUsage = "usage: pvm app install [<vm>] <id>... [--yes]"

// splitInstallArgs separates the optional VM from the app ids: the first
// word is the VM unless it is a catalog id.
func splitInstallArgs(args []string, catalog []catalogApp) (string, []catalogApp, error) {
	find := func(id string) (catalogApp, bool) {
		i := slices.IndexFunc(catalog, func(a catalogApp) bool { return a.ID == id })
		if i < 0 {
			return catalogApp{}, false
		}
		return catalog[i], true
	}
	if len(args) == 0 {
		return "", nil, fmt.Errorf("%s", appInstallUsage)
	}
	vm := ""
	if _, ok := find(args[0]); !ok && len(args) > 1 {
		vm, args = args[0], args[1:]
	}
	var list []catalogApp
	for _, id := range args {
		a, ok := find(id)
		if !ok {
			return "", nil, fmt.Errorf("unknown app %q; see `pvm app catalog`", id)
		}
		list = append(list, a)
	}
	return vm, list, nil
}

func cmdAppInstall(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("app install", "[<vm>] <id>... [--yes] [--json]")
	yes := fs.Bool("yes", false, "start a stopped vm without asking")
	if err := fs.Parse(partitionFlags(args)); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		return failErr(fmt.Errorf("%s", appInstallUsage))
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return failErr(err)
	}
	var catalog []catalogApp
	if err := c.Get("/v1/apps/catalog", &catalog); err != nil {
		return failErr(err)
	}
	vmName, list, err := splitInstallArgs(fs.Args(), catalog)
	if err != nil {
		// Fall back to VM receipts when a host plugin was removed after installing into a VM.
		rawArgs := fs.Args()
		candidateVM := ""
		candidateIDs := rawArgs
		if len(rawArgs) > 1 && !slices.ContainsFunc(catalog, func(a catalogApp) bool { return a.ID == rawArgs[0] }) {
			candidateVM, candidateIDs = rawArgs[0], rawArgs[1:]
		}
		resolvedVM, _, _, rerr := resolveVM(c, p, candidateVM)
		if rerr != nil {
			return failErr(err)
		}
		var installed []apps.VMAppInfo
		if gerr := c.Get("/v1/vms/"+resolvedVM+"/apps/installed", &installed); gerr != nil {
			return failErr(err)
		}
		for _, inst := range installed {
			if !slices.ContainsFunc(catalog, func(a catalogApp) bool { return a.ID == inst.ID }) {
				catalog = append(catalog, catalogApp{ID: inst.ID, Name: inst.Name, Window: inst.Window})
			}
		}
		vmName, list, err = splitInstallArgs(fs.Args(), catalog)
		if err != nil {
			_ = candidateIDs
			return failErr(err)
		}
		vmName = resolvedVM
	}
	if vmName, _, _, err = resolveVM(c, p, vmName); err != nil {
		return failErr(err)
	}
	if err := vmUp(c, vmName, *yes); err != nil {
		return failErr(err)
	}

	needXpra := false
	for _, a := range list {
		if a.Window {
			needXpra = true
			break
		}
	}
	var specs []progress.StepSpec
	if needXpra {
		specs = append(specs, progress.StepSpec{ID: "xpra", Label: "Xpra app support", HistoryKey: "app_install:xpra"})
	}
	for _, a := range list {
		label := a.Name
		if label == "" {
			label = a.ID
		}
		specs = append(specs, progress.StepSpec{ID: a.ID, Label: label})
	}
	renderer := NewProgressRenderer("Install apps in "+vmName, jsonOutput)
	hist := progress.NewHistory(p.StepTimes(), p.StepTimesLock())
	tr := progress.NewTracker("app_install", vmName, specs, hist, renderer.Emit)
	for _, a := range list {
		tr.SetNested(a.ID, apps.Steps(a.ID))
	}

	prepared := false
	var installed []string
	// One request per app keeps each under the client's 20-minute response limit.
	for i, a := range list {
		if a.Window && !prepared {
			tr.Start("xpra", "checking app support")
			instXpra, err := prepareAppWithTracker(c, vmName, tr)
			if err != nil {
				msg := err.Error()
				if rest := list[i:]; len(rest) > 0 {
					ids := make([]string, len(rest))
					for j, b := range rest {
						ids[j] = b.ID
					}
					msg += "; not attempted: " + strings.Join(ids, ", ")
				}
				tr.Fail("xpra", progress.ErrInfo{Code: "app_prepare_failed", Message: msg, FailedStep: "xpra"})
				return 1
			}
			if instXpra {
				tr.Done("xpra", "installed", true)
			} else {
				tr.Done("xpra", "already installed", false)
			}
			prepared = true
		}

		tr.Start(a.ID, "")
		if err := installAppWithTracker(c, vmName, a.ID, tr); err != nil {
			msg := err.Error()
			if rest := list[i+1:]; len(rest) > 0 {
				ids := make([]string, len(rest))
				for j, b := range rest {
					ids[j] = b.ID
				}
				msg += "; not attempted: " + strings.Join(ids, ", ")
			}
			failPath := tr.ActiveStep()
			if failPath == "" {
				failPath = a.ID
			}
			tr.Fail(failPath, progress.ErrInfo{Code: "app_install_failed", Message: msg, FailedStep: failPath})
			return 1
		}
		tr.Done(a.ID, "installed", false)
		installed = append(installed, a.ID)
		if !jsonOutput {
			fmt.Printf("installed %s in %s\n", a.ID, vmName)
		}
	}
	tr.Complete("completed", map[string]any{"vm": vmName, "installed": installed})
	return 0
}

func prepareAppWithTracker(c *daemon.Client, vm string, tr *progress.Tracker) (bool, error) {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/prepare", nil)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var f struct {
			Out       string `json:"out"`
			Done      bool   `json:"done"`
			Installed bool   `json:"installed"`
			Error     string `json:"error"`
		}
		if err := dec.Decode(&f); err != nil {
			return false, fmt.Errorf("install xpra in %s: %w", vm, err)
		}
		if f.Out != "" {
			tr.Log("xpra", f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return false, errors.New(f.Error)
			}
			return f.Installed, nil
		}
	}
}

func installAppWithTracker(c *daemon.Client, vm, id string, tr *progress.Tracker) error {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/install?events=1&skip_prepare=1", map[string]any{"ids": []string{id}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	for {
		var raw json.RawMessage
		if err := dec.Decode(&raw); err != nil {
			if errors.Is(err, io.EOF) {
				return nil
			}
			return fmt.Errorf("install %s in %s: %w", id, vm, err)
		}
		var ev progress.Event
		if json.Unmarshal(raw, &ev) == nil && ev.Type != "" {
			switch ev.Type {
			case progress.EventProgress:
				tr.MergeSteps(ev.Steps, ev.StepID)
			case progress.EventLog:
				tr.Log(ev.StepID, ev.Line)
			case progress.EventError:
				if len(ev.Steps) > 0 {
					tr.MergeSteps(ev.Steps, ev.StepID)
				}
				if ev.Error != nil && ev.Error.Message != "" {
					return errors.New(ev.Error.Message)
				}
				return fmt.Errorf("install %s in %s failed", id, vm)
			case progress.EventResult:
				if len(ev.Steps) > 0 {
					tr.MergeSteps(ev.Steps, ev.StepID)
				}
				return nil
			}
			continue
		}
		// Legacy appInstallFrame (older daemon or test fixture).
		var f struct {
			Out   string `json:"out"`
			Done  bool   `json:"done"`
			Error string `json:"error"`
		}
		if err := json.Unmarshal(raw, &f); err != nil {
			return fmt.Errorf("install %s in %s: %w", id, vm, err)
		}
		if f.Out != "" {
			tr.Log(id, f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return errors.New(f.Error)
			}
			return nil
		}
	}
}

// installApp installs one catalog app in the VM, showing the install
// script's output as it runs.
func installApp(c *daemon.Client, vm, id string) error {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/install", map[string]any{"ids": []string{id}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	fmt.Fprintf(os.Stderr, "installing %s in %s...\n", id, vm)
	dec := json.NewDecoder(resp.Body)
	for {
		var f struct {
			Out   string `json:"out"`
			Done  bool   `json:"done"`
			Error string `json:"error"`
		}
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("install %s in %s: %w", id, vm, err)
		}
		if f.Out != "" {
			fmt.Fprintf(os.Stderr, "        | %s\n", f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return fmt.Errorf("%s", f.Error)
			}
			return nil
		}
	}
}

// uninstallApp removes one catalog app in the VM, streaming script output.
func uninstallApp(c *daemon.Client, vm, id string) error {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/uninstall", map[string]any{"ids": []string{id}})
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if !jsonOutput {
		fmt.Fprintf(os.Stderr, "uninstalling %s from %s...\n", id, vm)
	}
	dec := json.NewDecoder(resp.Body)
	for {
		var f struct {
			Out   string `json:"out"`
			Done  bool   `json:"done"`
			Error string `json:"error"`
		}
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("uninstall %s from %s: %w", id, vm, err)
		}
		if f.Out != "" && !jsonOutput {
			fmt.Fprintf(os.Stderr, "        | %s\n", f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return fmt.Errorf("%s", f.Error)
			}
			return nil
		}
	}
}

func cmdAppUninstall(p *paths.Paths, args []string) int {
	args = scanJSONFlag(args)
	fs := newFlagSet("app uninstall", "[<vm>] <id>... [-y|--yes] [--json]")
	yes := fs.Bool("y", false, "start a stopped vm without asking")
	yesLong := fs.Bool("yes", false, "start a stopped vm without asking")
	if err := fs.Parse(partitionFlags(args)); err != nil {
		return 2
	}
	if fs.NArg() == 0 {
		return failErr(fmt.Errorf("usage: pvm app uninstall [<vm>] <id>... [-y|--yes] [--json]"))
	}
	c, err := ensureDaemon(p)
	if err != nil {
		return failErr(err)
	}
	var catalog []catalogApp
	if err := c.Get("/v1/apps/catalog", &catalog); err != nil {
		return failErr(err)
	}
	vmName, list, err := splitInstallArgs(fs.Args(), catalog)
	if err != nil {
		// Fall back to VM receipts when a host plugin was removed after installing into a VM.
		rawArgs := fs.Args()
		candidateVM := ""
		candidateIDs := rawArgs
		if len(rawArgs) > 1 && !slices.ContainsFunc(catalog, func(a catalogApp) bool { return a.ID == rawArgs[0] }) {
			candidateVM, candidateIDs = rawArgs[0], rawArgs[1:]
		}
		resolvedVM, _, _, rerr := resolveVM(c, p, candidateVM)
		if rerr != nil {
			return failErr(err)
		}
		var installed []apps.VMAppInfo
		if gerr := c.Get("/v1/vms/"+resolvedVM+"/apps/installed", &installed); gerr != nil {
			return failErr(err)
		}
		for _, inst := range installed {
			if !slices.ContainsFunc(catalog, func(a catalogApp) bool { return a.ID == inst.ID }) {
				catalog = append(catalog, catalogApp{ID: inst.ID, Name: inst.Name, Window: inst.Window})
			}
		}
		vmName, list, err = splitInstallArgs(fs.Args(), catalog)
		if err != nil {
			_ = candidateIDs
			return failErr(err)
		}
		vmName = resolvedVM
	}
	if vmName, _, _, err = resolveVM(c, p, vmName); err != nil {
		return failErr(err)
	}
	if err := vmUp(c, vmName, *yes || *yesLong); err != nil {
		return failErr(err)
	}
	var removed []string
	for _, a := range list {
		if err := uninstallApp(c, vmName, a.ID); err != nil {
			return failErr(err)
		}
		removed = append(removed, a.ID)
	}
	if jsonOutput {
		return failErr(writeJSONOut(map[string]any{"status": "completed", "data": map[string]any{"vm": vmName, "uninstalled": removed}}))
	}
	fmt.Printf("uninstalled %s from %s\n", strings.Join(removed, ", "), vmName)
	return 0
}

// prepareApp installs Xpra in the VM on first use, showing the
// installer's output as it runs.
func prepareApp(c *daemon.Client, vm string) error {
	resp, err := c.PostStream("/v1/vms/"+vm+"/apps/prepare", nil)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	dec := json.NewDecoder(resp.Body)
	started := false
	for {
		var f struct {
			Out       string `json:"out"`
			Done      bool   `json:"done"`
			Installed bool   `json:"installed"`
			Error     string `json:"error"`
		}
		if err := dec.Decode(&f); err != nil {
			return fmt.Errorf("install xpra in %s: %w", vm, err)
		}
		if f.Out != "" {
			if !started {
				fmt.Fprintf(os.Stderr, "installing app support in %s (xpra, sound, fonts; a few minutes)...\n", vm)
				started = true
			}
			fmt.Fprintf(os.Stderr, "        | %s\n", f.Out)
		}
		if f.Done {
			if f.Error != "" {
				return fmt.Errorf("%s", f.Error)
			}
			if f.Installed {
				fmt.Fprintf(os.Stderr, "app support installed in %s\n", vm)
			}
			return nil
		}
	}
}

// offerVirgl handles --gpu gl on a VM without the virgl GPU: those apps
// draw in software until it has one. At a terminal it asks to give the VM
// the GPU from its next start, which also ends its RAM snapshots;
// elsewhere it names the command.
func offerVirgl(p *paths.Paths, vm string, next, ok bool) int {
	switch {
	case next:
		fmt.Printf("%s gets the virgl GPU at its next start; until then those apps draw in software\n", vm)
		return 0
	case !ok:
		fmt.Printf("%s cannot use the virgl GPU with its current QEMU build or image (needs a VIRGL build and Ubuntu 26.04 / Debian 13 with TigerVNC 1.14+), so those apps draw in software\n", vm)
		return 0
	case !stdinIsTTY():
		fmt.Printf("%s has no virgl GPU, so those apps draw in software; give it one from its next start with `pvm qemu use --vm %s --virgl`\n", vm, vm)
		return 0
	}
	if !confirmAction(os.Stdin, os.Stdout, vm+" has no virgl GPU, so those apps draw in software. Give it one from its next start? A VM with a virgl GPU has no RAM snapshots") {
		fmt.Println("those apps draw in software")
		return 0
	}
	return qemuUseVM(p, vm, "", true, false)
}

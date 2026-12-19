//go:build linux

package cli

import (
	"bufio"
	"bytes"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

const clipboardBridgeSupported = true

const (
	maxLinuxClipText  = 1 << 20
	maxLinuxClipImage = 16 << 20
)

// linuxSession reports whether an X server is reachable (directly or
// through XWayland) and whether the session is Wayland.
func linuxSession(getenv func(string) string) (x11, wayland bool) {
	x11 = getenv("DISPLAY") != ""
	wayland = getenv("XDG_SESSION_TYPE") == "wayland" || getenv("WAYLAND_DISPLAY") != ""
	return x11, wayland
}

// x11ClientFocused reports whether the active X11 window belongs to the
// Xpra client; window titles differ between apps and pvm desktop.
func x11ClientFocused(clientPID int) bool {
	out, err := exec.Command("xdotool", "getactivewindow", "getwindowpid").Output()
	if err != nil {
		return false
	}
	pid, err := strconv.Atoi(strings.TrimSpace(string(out)))
	return err == nil && pid == clientPID
}

// x11ClipTargets orders the advertised X11 clipboard targets by what the
// bridge sends: copied files first (some file managers and clipboard
// tools add an image/png thumbnail of a copied image file), then a PNG
// image, then text ("" reads xclip's default UTF8_STRING, keeping trailing
// newlines). A browser copying an image offers a remote text/uri-list
// beside image/png; when the URI list holds no local files,
// x11ReadClipboard falls through to the next target.
func x11ClipTargets(advertised []string) []string {
	has := func(want string) bool {
		for _, t := range advertised {
			if strings.TrimSpace(t) == want {
				return true
			}
		}
		return false
	}
	var out []string
	for _, t := range []string{"x-special/gnome-copied-files", "text/uri-list", "image/png"} {
		if has(t) {
			out = append(out, t)
		}
	}
	for _, t := range []string{"UTF8_STRING", "text/plain;charset=utf-8", "text/plain", "STRING", "TEXT"} {
		if has(t) {
			out = append(out, "")
			break
		}
	}
	return out
}

func x11ClipOutput(limit int64, args ...string) ([]byte, error) {
	cmd := exec.Command("xclip", append([]string{"-selection", "clipboard"}, args...)...)
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	data, rerr := io.ReadAll(io.LimitReader(out, limit+1))
	err = cmd.Wait()
	if rerr != nil || err != nil {
		return nil, fmt.Errorf("xclip %s: %v", strings.Join(args, " "), err)
	}
	if int64(len(data)) > limit {
		return nil, fmt.Errorf("clipboard is larger than %d MB", limit>>20)
	}
	return data, nil
}

func x11ReadClipboard() (clipContent, bool) {
	raw, err := x11ClipOutput(maxLinuxClipText, "-t", "TARGETS", "-o")
	if err != nil {
		return clipContent{}, false
	}
	for _, t := range x11ClipTargets(strings.Split(string(raw), "\n")) {
		switch t {
		case "x-special/gnome-copied-files":
			if b, err := x11ClipOutput(maxLinuxClipText, "-t", t, "-o"); err == nil {
				if paths, err := parseGnomeCopiedFiles(string(b)); err == nil {
					return clipContent{kind: "files", paths: paths}, true
				}
			}
		case "text/uri-list":
			if b, err := x11ClipOutput(maxLinuxClipText, "-t", t, "-o"); err == nil {
				if paths, err := parseURIList(string(b)); err == nil {
					return clipContent{kind: "files", paths: paths}, true
				}
			}
		case "image/png":
			if b, err := x11ClipOutput(maxLinuxClipImage, "-t", t, "-o"); err == nil && len(b) > 0 {
				return clipContent{kind: "png", data: b}, true
			}
		case "":
			if b, err := x11ClipOutput(maxLinuxClipText, "-o"); err == nil && len(b) > 0 {
				return clipContent{kind: "text", data: b}, true
			}
		}
	}
	return clipContent{}, false
}

// parseGnomeCopiedFiles parses x-special/gnome-copied-files ("copy" or
// "cut" followed by file URIs) into local paths.
func parseGnomeCopiedFiles(data string) ([]string, error) {
	first, rest, _ := strings.Cut(data, "\n")
	switch strings.TrimSpace(first) {
	case "copy", "cut":
	default:
		return nil, fmt.Errorf("not a gnome copied-files list")
	}
	return parseURIList(rest)
}

// parseURIList parses text/uri-list into local file paths, refusing
// non-file schemes, non-local hosts and lists without any file URI.
func parseURIList(data string) ([]string, error) {
	var paths []string
	for _, line := range strings.Split(data, "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		p, err := fileURIPath(line)
		if err != nil {
			return nil, err
		}
		paths = append(paths, p)
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no file URIs")
	}
	return paths, nil
}

func fileURIPath(raw string) (string, error) {
	u, err := url.Parse(raw)
	if err != nil {
		return "", err
	}
	if u.Scheme != "file" || (u.Host != "" && u.Host != "localhost") {
		return "", fmt.Errorf("not a local file URI: %s", raw)
	}
	p := path.Clean(u.Path)
	if !path.IsAbs(p) || p == "/" || strings.ContainsRune(p, 0) {
		return "", fmt.Errorf("bad file URI path: %s", raw)
	}
	return p, nil
}

func formatURIList(paths []string) string {
	var b strings.Builder
	for _, p := range paths {
		abs, err := filepath.Abs(p)
		if err != nil {
			abs = p
		}
		b.WriteString((&url.URL{Scheme: "file", Path: filepath.ToSlash(abs)}).String())
		b.WriteString("\r\n")
	}
	return b.String()
}

// x11SetClipboardFiles owns the host X11 CLIPBOARD selection with both
// x-special/gnome-copied-files (for file managers pasting folders/files) and
// text/uri-list (for browsers/Electron), falling back to xclip when python3
// is unavailable.
const linuxX11ClipFilesPy = `
import ctypes, os, sys
from urllib.parse import quote
SELECTION_CLEAR, SELECTION_REQUEST, XA_ATOM, PROP_MODE_REPLACE = 29, 30, 4, 0
class SelectionRequest(ctypes.Structure):
    _fields_ = [("type", ctypes.c_int), ("serial", ctypes.c_ulong), ("send_event", ctypes.c_int),
                ("display", ctypes.c_void_p), ("owner", ctypes.c_ulong), ("requestor", ctypes.c_ulong),
                ("selection", ctypes.c_ulong), ("target", ctypes.c_ulong), ("property", ctypes.c_ulong),
                ("time", ctypes.c_ulong)]
class SelectionNotify(ctypes.Structure):
    _fields_ = [("type", ctypes.c_int), ("serial", ctypes.c_ulong), ("send_event", ctypes.c_int),
                ("display", ctypes.c_void_p), ("requestor", ctypes.c_ulong), ("selection", ctypes.c_ulong),
                ("target", ctypes.c_ulong), ("property", ctypes.c_ulong), ("time", ctypes.c_ulong)]
class XEvent(ctypes.Union):
    _fields_ = [("type", ctypes.c_int), ("request", SelectionRequest), ("notify", SelectionNotify),
                ("pad", ctypes.c_long * 24)]
paths = [os.path.abspath(p) for p in sys.argv[1:]]
uris = ["file://" + quote(p) for p in paths]
x = ctypes.CDLL("libX11.so.6")
x.XOpenDisplay.restype = ctypes.c_void_p
x.XOpenDisplay.argtypes = [ctypes.c_char_p]
x.XInternAtom.restype = ctypes.c_ulong
x.XInternAtom.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int]
x.XDefaultRootWindow.restype = ctypes.c_ulong
x.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
x.XCreateSimpleWindow.restype = ctypes.c_ulong
x.XCreateSimpleWindow.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_int, ctypes.c_uint,
                                  ctypes.c_uint, ctypes.c_uint, ctypes.c_ulong, ctypes.c_ulong]
x.XSetSelectionOwner.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_ulong]
x.XGetSelectionOwner.restype = ctypes.c_ulong
x.XGetSelectionOwner.argtypes = [ctypes.c_void_p, ctypes.c_ulong]
x.XNextEvent.argtypes = [ctypes.c_void_p, ctypes.POINTER(XEvent)]
x.XChangeProperty.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_int,
                              ctypes.c_int, ctypes.c_void_p, ctypes.c_int]
x.XSendEvent.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_long, ctypes.POINTER(XEvent)]
x.XFlush.argtypes = [ctypes.c_void_p]
dpy = x.XOpenDisplay(None)
if not dpy:
    sys.exit(1)
atom = lambda n: x.XInternAtom(dpy, n.encode(), 0)
clipboard, targets_atom = atom("CLIPBOARD"), atom("TARGETS")
gnome = ("copy\n" + "\n".join(uris)).encode()
offers = {
    atom("x-special/gnome-copied-files"): gnome,
    atom("x-special/mate-copied-files"): gnome,
    atom("text/uri-list"): ("".join(u + "\r\n" for u in uris)).encode(),
}
win = x.XCreateSimpleWindow(dpy, x.XDefaultRootWindow(dpy), 0, 0, 1, 1, 0, 0, 0)
x.XSetSelectionOwner(dpy, clipboard, win, 0)
if x.XGetSelectionOwner(dpy, clipboard) != win:
    sys.exit(1)
x.XFlush(dpy)
if os.fork() > 0:
    os._exit(0)
os.setsid()
null = os.open(os.devnull, os.O_RDWR)
for fd in (0, 1, 2):
    os.dup2(null, fd)
ev = XEvent()
while True:
    x.XNextEvent(dpy, ctypes.byref(ev))
    if ev.type == SELECTION_CLEAR:
        break
    if ev.type != SELECTION_REQUEST:
        continue
    req = ev.request
    prop = req.property or req.target
    if req.target == targets_atom:
        ids = [targets_atom] + list(offers)
        arr = (ctypes.c_ulong * len(ids))(*ids)
        x.XChangeProperty(dpy, req.requestor, prop, XA_ATOM, 32, PROP_MODE_REPLACE, arr, len(ids))
    elif req.target in offers:
        data = offers[req.target]
        x.XChangeProperty(dpy, req.requestor, prop, req.target, 8, PROP_MODE_REPLACE, data, len(data))
    else:
        prop = 0
    reply = XEvent()
    reply.notify = SelectionNotify(type=31, send_event=1, display=dpy, requestor=req.requestor,
                                   selection=req.selection, target=req.target, property=prop, time=req.time)
    x.XSendEvent(dpy, req.requestor, 0, 0, ctypes.byref(reply))
    x.XFlush(dpy)
`

func x11SetClipboardFiles(paths []string) error {
	if py, err := exec.LookPath("python3"); err == nil {
		args := append([]string{"-c", linuxX11ClipFilesPy}, paths...)
		cmd := exec.Command(py, args...)
		cmd.Stderr = os.Stderr
		if err := cmd.Run(); err == nil {
			return nil
		}
	}
	return x11SetClipboard("text/uri-list", []byte(formatURIList(paths)))
}

// x11SetClipboard owns the host selection with data as mime. xclip forks
// once it holds the selection and answers paste requests until another
// owner takes it; Stderr is an *os.File so Wait reaps only the parent
// instead of blocking on a pipe the background child inherited.
func x11SetClipboard(mime string, data []byte) error {
	cmd := exec.Command("xclip", "-selection", "clipboard", "-t", mime, "-i", "-silent")
	cmd.Stdin = bytes.NewReader(data)
	cmd.Stderr = os.Stderr
	return cmd.Run()
}

// linuxFetchVMFiles unpacks the files on the VM's clipboard into a new
// folder under b.stage and puts their URIs on the host clipboard, unless
// they are the ones under key have. It returns what it put there and the
// files' key, or "" for nothing.
func linuxFetchVMFiles(b clipBridge, have string) (clipContent, string, error) {
	s, err := b.openFiles()
	if err != nil {
		return clipContent{}, "", err
	}
	defer s.Close()
	r := bufio.NewReader(s)
	line, err := r.ReadString('\n')
	if err != nil {
		return clipContent{}, "", fmt.Errorf("read file list: %w", err)
	}
	key := strings.TrimSpace(line)
	if key == "" || key == have {
		_, _ = s.Write([]byte("n"))
		return clipContent{}, "", nil
	}
	if _, err := s.Write([]byte("y")); err != nil {
		return clipContent{}, "", err
	}
	if err := os.MkdirAll(b.stage, 0o700); err != nil {
		return clipContent{}, "", err
	}
	dir, err := os.MkdirTemp(b.stage, "")
	if err != nil {
		return clipContent{}, "", err
	}
	tops, err := extractClipFiles(r, dir, os.Stderr)
	if err == nil && len(tops) == 0 {
		err = fmt.Errorf("no files arrived")
	}
	if err == nil {
		err = x11SetClipboardFiles(tops)
	}
	if err != nil {
		os.RemoveAll(dir)
		return clipContent{}, "", err
	}
	if old, err := os.ReadDir(b.stage); err == nil {
		for _, e := range old {
			if filepath.Join(b.stage, e.Name()) != dir {
				os.RemoveAll(filepath.Join(b.stage, e.Name()))
			}
		}
	}
	return clipContent{kind: "files", paths: tops}, key, nil
}

func runClipboardBridge(vm string, clientPID int, _ string, b clipBridge) error {
	x11, wayland := linuxSession(os.Getenv)
	if !x11 {
		if !wayland {
			return fmt.Errorf("no X11 display (DISPLAY) or Wayland session found for clipboard sync")
		}
		fmt.Fprintf(os.Stderr, "pvm: Wayland without XWayland (DISPLAY is unset) blocks reading unfocused clipboards and querying the focused window; clipboard sync with %s is limited to what Xpra brings from the guest\n", vm)
		return waitForClient(clientPID)
	}
	var missing []string
	for _, tool := range []string{"xclip", "xdotool"} {
		if _, err := exec.LookPath(tool); err != nil {
			missing = append(missing, tool)
		}
	}
	if len(missing) > 0 {
		return fmt.Errorf("install %s for clipboard sync on X11 (e.g. sudo apt install %s)", strings.Join(missing, " and "), strings.Join(missing, " "))
	}
	return runX11ClipboardBridge(vm, clientPID, b)
}

func waitForClient(pid int) error {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for range ticker.C {
		if err := syscall.Kill(pid, 0); err != nil {
			return nil
		}
	}
	return nil
}

// runX11ClipboardBridge follows focus and the host clipboard until the
// Xpra client exits. Host content goes to the guest when one of the
// client's windows gains focus; changes while it keeps focus came from
// the guest through Xpra (or from this bridge) and are not sent back.
func runX11ClipboardBridge(vm string, clientPID int, b clipBridge) error {
	alive := time.NewTicker(time.Second)
	defer alive.Stop()
	poll := time.NewTicker(300 * time.Millisecond)
	defer poll.Stop()
	var focused, haveLast bool
	var lastSum, fromVM, sent [32]byte
	fetched := ""
	for {
		select {
		case <-alive.C:
			if err := syscall.Kill(clientPID, 0); err != nil {
				return nil
			}
			continue
		case <-poll.C:
		}
		if err := syscall.Kill(clientPID, 0); err != nil {
			return nil
		}
		nowFocused := x11ClientFocused(clientPID)
		var cur clipContent
		var curSum [32]byte
		hasCur := false
		if nowFocused && (b.toGuest || b.toHost) {
			if c, ok := x11ReadClipboard(); ok {
				cur, curSum, hasCur = c, c.sum(), true
			}
		}
		changed := focused && nowFocused && hasCur && (!haveLast || curSum != lastSum)
		if changed {
			fromVM = curSum
		}
		if b.toGuest && nowFocused && hasCur && (!focused || changed) && (!haveLast || curSum != fromVM) {
			if curSum != sent {
				if err := b.send(cur); err != nil {
					fmt.Fprintf(os.Stderr, "clipboard to %s: %v\n", vm, err)
				} else {
					sent = curSum
				}
			}
		}
		if b.toHost && focused && (!nowFocused || changed) {
			c, key, err := linuxFetchVMFiles(b, fetched)
			if err != nil {
				fmt.Fprintf(os.Stderr, "files from %s: %v\n", vm, err)
			} else if key != "" {
				fetched = key
				cur, curSum, hasCur = c, c.sum(), true
				fromVM = curSum
			} else if changed && cur.kind == "png" && curSum != sent {
				// xclip keeps serving the guest's image after Xpra exits
				if err := x11SetClipboard("image/png", cur.data); err != nil {
					fmt.Fprintf(os.Stderr, "image from %s: %v\n", vm, err)
				}
			}
		}
		if hasCur {
			lastSum, haveLast = curSum, true
		}
		focused = nowFocused
	}
}

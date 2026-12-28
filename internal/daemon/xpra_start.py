# pvm starts the Xpra server through this file, which changes eight
# things in it before it runs, and one in its audio processes.
#
# Text a host input method commits, such as Chinese from Microsoft Pinyin,
# arrives as a key press with keycode 0, the character as its string and
# a name such as U+FF08. The server only presses keycodes its keymap has,
# so it dropped most of them, and read some names as the X keysym of the
# same number: U+FF08, a full-width parenthesis, pressed BackSpace.
# Xpra runs ibus-daemon for the display and the apps use it, so pvm adds
# an ibus engine that lets every key through and commits such text into
# the focused app as a whole: no keycode is borrowed, and the modifiers
# still held, such as Shift for a full-width parenthesis, do not touch it.
# An app without ibus gets the text typed with xdotool, which needs one
# empty keycode to borrow for each character; 254 (XF86WWAN) is cleared
# for it, as the full keymap leaves none.
#
# The engine also hears where the focused app's text cursor is, and sends
# it to the client as the window metadata "pvm-caret": the client pvm
# ships places the host input method's window there. It also sends
# "pvm-ime" (focused, seq) so the Windows client can open the touch
# keyboard after a finger tap lands in an editable text field. Other
# clients keep those keys unused. Chromium, and so Electron apps such as
# Claude Desktop,
# tells ibus where its cursor is only while it handles a key, and the keys
# of a host input method never reach it: after a left click, a text field
# taking the focus and committed text, the server presses Control, which
# the engine eats, so that the app tells it. Any key but Control, Alt or
# Meta counts in Chromium as keyboard use, after which an element a page
# focuses itself on a click gets its focus ring.
#
# A maximum window size larger than any screen is dropped: the Windows
# client applied it and removed the window's maximize button, and GTK
# gives Firefox 16366x16337.
#
# A fullscreen window has no frame. The server gave every window the
# frame of the client's windows (_NET_FRAME_EXTENTS such as 7, 7, 30, 7)
# and kept it in fullscreen, so Firefox laid out its page 14 px wider
# and 37 px taller than the window: a fullscreen video was cut off
# at the right and bottom, its controls with it. The window models need
# the X display, so they are patched as the server imports them.
#
# The X screen has the client's monitors. Xvfb and Xvnc have one output,
# so the screen was one monitor as large as all of the host's together: a
# menu near the edge of the lower one ran into the area that no host
# monitor shows, and apps centred new windows across both. The monitors
# are set as RandR monitors before the screen is resized for the client,
# because apps read them again when the screen's size changes, not when
# only the monitors do; each names the one output, as GTK leaves out a
# monitor without one.
#
# A dialog that does not place itself, or asks for 0, 0, opens centred on
# the window it belongs to (WM_TRANSIENT_FOR), or on the monitor under the
# pointer if it belongs to none, and inside that monitor. The X screen has
# no window manager to place it, and the server reads the position from
# the size hints, where it is obsolete and 0, 0: dialogs opened in the top
# left corner of the screen.
#
# On Xtigervnc, which pvm runs in place of Xvfb for a virgl GPU's DRI3,
# the screen takes the client's size, as on Xvfb: the server resized only
# outputs it knew as virtual and named "VNC-0" not among them, so it
# picked the nearest size Xvnc listed. While the server runs, a client
# that does nothing stays on Xvnc's private RFB socket (PVM_RFB_HOLD):
# without one TigerVNC ticks its frame clock at 1 Hz, so vsynced OpenGL
# apps drew a frame a second. It asks for desktop size changes, which
# TigerVNC requires of a client to keep it when the screen is resized.
#
# Small updates, and the first update after a pause, go out lossless as
# rgb. At pvm's fixed quality Xpra sent every update lossy and the same
# area lossless again at least 100 ms after the window stopped changing,
# so a selection being dragged trailed the pointer and sharpened late.
# Larger updates are judged as they are encoded: lz4 compresses rows
# spread over the update, and if they shrink to a quarter or less, as text
# does, the update goes out as rgb instead of jpeg or webp. Chrome
# scrolling text at 1600x900 then took about 30 ms a frame where jpeg took
# 80, sent 0.8 MB where jpeg sent 1.1 to 1.4, and reached the client at 20
# frames a second instead of 11. Photos and video stay jpeg.
#
# Xpra starts its audio processes through this file too
# (XPRA_AUDIO_COMMAND), and the sound the VM plays is read every 50 ms and
# goes out in 60 ms Opus frames instead of 20 ms: every read and every
# packet wakes processes on other vCPUs, and under WHPX each wakeup exits
# to QEMU. Unless the VM's audio_silence is send, nothing goes out while
# the VM plays nothing.
import ctypes
import ctypes.util
import importlib.abc
import importlib.machinery
import os
import queue
import re
import socket
import struct
import subprocess
import sys
import threading
import time
from time import monotonic


def _pvm_prep(runtime_dir):
    """Install Firefox touch-caret default policies if absent and compile
    pvm-xinput.c into ~/.cache/pvm/pvm-xinput-<arch>.so when Xtigervnc and
    gcc are available. Prints the compiled .so path on stdout."""
    import json
    import platform
    import shutil

    pol_body = json.dumps(
        {
            "policies": {
                "Preferences": {
                    "dom.w3c_touch_events.enabled": {"Value": 1, "Status": "default"},
                    "layout.accessiblecaret.enabled_on_touch": {"Value": True, "Status": "default"},
                    "layout.accessiblecaret.use_long_tap_injector": {"Value": True, "Status": "default"},
                }
            }
        },
        indent=2,
    ) + "\n"
    for pdir in ("/etc/firefox/policies", "/etc/firefox-esr/policies"):
        if pdir == "/etc/firefox-esr/policies" and not os.path.isdir("/etc/firefox-esr") and not shutil.which("firefox-esr"):
            continue
        pfile = os.path.join(pdir, "policies.json")
        if os.path.exists(pfile):
            continue
        try:
            subprocess.run(["sudo", "-n", "mkdir", "-p", pdir], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
            res = subprocess.run(
                ["sudo", "-n", "tee", pfile],
                input=pol_body.encode("utf-8"),
                stdout=subprocess.DEVNULL,
                stderr=subprocess.DEVNULL,
                check=False,
            )
            if res.returncode == 0:
                subprocess.run(["sudo", "-n", "chmod", "a+rX", pdir, pfile], stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, check=False)
        except OSError:
            pass

    c_src = os.path.join(runtime_dir, "pvm-xinput.c")
    if shutil.which("Xtigervnc") and shutil.which("gcc") and os.path.isfile(c_src) and os.path.getsize(c_src) > 0:
        cache_root = os.environ.get("XDG_CACHE_HOME") or os.path.join(os.path.expanduser("~"), ".cache")
        cdir = os.path.join(cache_root, "pvm")
        tso = os.path.join(cdir, f"pvm-xinput-{platform.machine()}.so")
        cached_src = os.path.join(cdir, "pvm-xinput.c")
        try:
            with open(c_src, "rb") as f:
                want = f.read()
        except OSError:
            return
        need_build = not (os.path.isfile(tso) and os.path.getsize(tso) > 0)
        if not need_build:
            try:
                with open(cached_src, "rb") as f:
                    need_build = f.read() != want
            except OSError:
                need_build = True
        if need_build:
            try:
                os.makedirs(cdir, exist_ok=True)
                tmp = tso + ".tmp"
                res = subprocess.run(
                    ["gcc", "-shared", "-fPIC", "-O2", c_src, "-o", tmp, "-ldl", "-lpthread"],
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    check=False,
                )
                if res.returncode == 0:
                    os.replace(tmp, tso)
                    with open(cached_src, "wb") as f:
                        f.write(want)
                elif os.path.exists(tmp):
                    os.unlink(tmp)
            except OSError:
                pass
        if os.path.isfile(tso) and os.path.getsize(tso) > 0:
            print(tso)


if len(sys.argv) >= 2 and sys.argv[1] == "--pvm-prep":
    _pvm_prep(sys.argv[2] if len(sys.argv) >= 3 else os.path.dirname(os.path.abspath(__file__)))
    sys.exit(0)

from xpra.platform import init, set_default_name

set_default_name("Xpra")
init()


def _audio_capture():
    from xpra.audio import gstreamer_util, src
    gstreamer_util.ENCODER_DEFAULT_OPTIONS.setdefault("opusenc", {})["frame-size"] = 60
    # read from PulseAudio every 50 ms instead of about 10: PulseAudio and
    # the capture threads woke a vCPU at every read, silence or not
    src.BUFFER_TIME, src.LATENCY_TIME = 200, 50
    try:
        # written by pvm whenever a client attaches
        with open(os.path.join(os.path.dirname(os.path.abspath(__file__)), "audio-silence")) as f:
            if f.read().strip() == "send":
                return
    except OSError:
        pass
    AudioSource = src.AudioSource
    setup = AudioSource.setup_pipeline_and_bus
    parse = AudioSource.do_parse_element_message

    def setup_pipeline_and_bus(self, elements):
        at = [n for n, e in enumerate(elements) if e.split(" ", 1)[0] in ("volume", "opusenc")]
        if at and any(e.startswith("opusenc") for e in elements):
            # cutter passes nothing after half a second below -70 dB, which
            # only digital silence is, and the 0.1 s before a sound with it.
            # It does not pass on what the encoder takes, so the source
            # would pick 44.1 kHz, which Opus refuses.
            elements = elements[:at[0]] + [
                'capsfilter caps="audio/x-raw,format=S16LE,rate=48000"',
                "cutter threshold-dB=-70 run-length=500000000 pre-length=100000000",
            ] + elements[at[0]:]
        return setup(self, elements)

    def do_parse_element_message(self, message, name, props=None):
        # Xpra drops the buffers around cutter's messages, which reach it
        # late: the start of a sound would be cut
        if name != "cutter":
            parse(self, message, name, props)

    AudioSource.setup_pipeline_and_bus = setup_pipeline_and_bus
    AudioSource.do_parse_element_message = do_parse_element_message


if "_audio_record" in sys.argv[1:4]:
    _audio_capture()
if "_audio_record" in sys.argv[1:4] or "_audio_play" in sys.argv[1:4]:
    from xpra.scripts.main import main
    sys.exit(main("xpra", ["xpra"] + sys.argv[1:]))

from xpra.os_util import gi_import  # noqa: E402
from xpra.x11.models import size_hints_util  # noqa: E402

GLib = gi_import("GLib")

# both sides at least this large is no limit
_NO_LIMIT = 8192
_sanitize_size_hints = size_hints_util.sanitize_size_hints


def sanitize_size_hints(size_hints):
    _sanitize_size_hints(size_hints)
    maxs = size_hints.get("maximum-size") if size_hints else None
    if maxs and maxs[0] >= _NO_LIMIT and maxs[1] >= _NO_LIMIT:
        del size_hints["maximum-size"]


# before the window model imports it by name
size_hints_util.sanitize_size_hints = sanitize_size_hints

from xpra.server.subsystem.keyboard import KeyboardServer  # noqa: E402

_text = queue.Queue()


def _typist():
    while True:
        s = _text.get()
        # an input method commits a word as one key event per character,
        # milliseconds apart: type it in one call
        while True:
            try:
                s += _text.get(timeout=0.03)
            except queue.Empty:
                break
        try:
            # XTEST delivers to the focused window; right after the Xpra
            # server starts, focus may not have settled yet.
            for _ in range(20):
                fg = subprocess.run(["xdotool", "getwindowfocus"], capture_output=True, timeout=5)
                if fg.returncode == 0 and fg.stdout.strip():
                    break
                time.sleep(0.05)
            keymap = subprocess.run(["xmodmap", "-pke"], capture_output=True, text=True, timeout=10).stdout
            if not re.search(r"^keycode 254 =\s*$", keymap, re.M):
                subprocess.run(["xmodmap", "-e", "keycode 254 ="], timeout=10, check=False)
                # applications reload the changed keymap asynchronously
                time.sleep(0.35)
            subprocess.run(["xdotool", "type", "--clearmodifiers", "--delay", "40", "--", s], timeout=60, check=False)
            # let applications look up the borrowed keysym before xdotool's
            # restore and our cleanup can race their XGetKeyboardMapping
            time.sleep(0.12)
            subprocess.run(["xmodmap", "-e", "keycode 254 ="], timeout=10, check=False)
        except Exception as e:  # keep typing later text
            print("pvm: xdotool type failed: %s" % e, file=sys.stderr)


threading.Thread(target=_typist, daemon=True).start()

# the server, once known, and the engine of the focused input context
_server = None
_focused = None
_caret = None
_caret_sent = {}
_ime_seq = 0
_ime_sent = {}
IBus = None
# the first the keymap holds is pressed
_NUDGE_KEYS = ("Control_R", "Control_L")
# the app takes a frame or more to move its cursor, longer when busy or
# when it switches views
_NUDGE_DELAYS = (50, 300, 1000)
# the keycode pressed and until when the engine eats it
_nudge = None
_nudge_gen = 0
_nudge_eaten = False
_nudge_pending_check = False
_touch_suppress_nudge = False


def _send_ime(bump=False):
    """Tells the client whether an editable ibus input context currently has
    focus on the focused window; bump increments the sequence after a tap so
    tapping an already-focused text field can re-open a dismissed touch
    keyboard."""
    global _ime_seq
    srv = _server
    if srv is None:
        return
    wid = getattr(srv, "_has_focus", 0)
    if not wid or wid not in srv._id_to_window:
        return
    if bump:
        _ime_seq += 1
    editable = bool(_focused is not None and getattr(_focused, "has_caret", False))
    state = (editable, _ime_seq)
    if _ime_sent.get(wid) == state:
        return
    _ime_sent[wid] = state
    for ss in list(srv._server_sources.values()):
        try:
            ss.send("window-metadata", wid, {"pvm-ime": state})
        except Exception as e:
            print("pvm: send ime focus: %s" % e, file=sys.stderr)


def _confirm_ime_after_click():
    global _nudge_pending_check
    if _nudge_pending_check and not _nudge_eaten and _focused is not None:
        _focused.has_caret = False
    _nudge_pending_check = False
    _send_ime(bump=True)
    return False


def _send_caret():
    """Sends where the focused app's text cursor is, relative to its
    window, once per change."""
    srv = _server
    if srv is None or _caret is None:
        return
    wid = getattr(srv, "_has_focus", 0)
    window = srv._id_to_window.get(wid) if wid else None
    if window is None:
        return
    try:
        gx, gy = window.get_property("geometry")[:2]
    except Exception:
        return
    x, y, w, h = _caret
    caret = (x - gx, y - gy, w, h)
    if _caret_sent.get(wid) == caret:
        return
    _caret_sent[wid] = caret
    for ss in list(srv._server_sources.values()):
        try:
            ss.send("window-metadata", wid, {"pvm-caret": caret})
        except Exception as e:
            print("pvm: send the text cursor: %s" % e, file=sys.stderr)


def _schedule_nudge():
    """Has the focused app tell where its text cursor is, once its cursor
    has moved; a later call replaces the earlier presses."""
    global _nudge_gen
    _nudge_gen += 1
    for ms in _NUDGE_DELAYS:
        GLib.timeout_add(ms, _press_nudge, _nudge_gen)


def _press_nudge(gen):
    global _nudge, _nudge_eaten, _nudge_pending_check
    srv = _server
    if _touch_suppress_nudge or gen != _nudge_gen or srv is None or _focused is None:
        return False
    from xpra.x11.bindings.keyboard import X11KeyboardBindings
    from xpra.x11.error import xlog
    keycode = 0
    with xlog:
        keyboard = X11KeyboardBindings()
        for name in _NUDGE_KEYS:
            keycodes = keyboard.get_keycodes(name)
            if keycodes:
                keycode = keycodes[0]
                break
    if keycode:
        _nudge = (keycode, monotonic() + 0.5)
        _nudge_eaten = False
        _nudge_pending_check = True
        srv.fake_key(keycode, True)
        srv.fake_key(keycode, False)
    return False


def _commit(s):
    """Commits s into the focused app through ibus; False when no app
    with ibus has the focus."""
    if _focused is None or IBus is None:
        return False
    try:
        _focused.commit_text(IBus.Text.new_from_string(s))
        return True
    except Exception as e:
        print("pvm: ibus commit failed: %s" % e, file=sys.stderr)
        return False


def _start_engine(tries=[0]):
    """Registers the engine once ibus-daemon, which Xpra starts after the
    display, takes connections; again after it restarts."""
    global IBus
    try:
        IBus = gi_import("IBus")
        GObject = gi_import("GObject")
    except Exception as e:
        print("pvm: no ibus bindings; input method text is typed with xdotool: %s" % e, file=sys.stderr)
        return False
    bus = IBus.Bus()
    if not bus.is_connected():
        tries[0] += 1
        if tries[0] > 120:
            print("pvm: ibus-daemon did not come up; input method text is typed with xdotool", file=sys.stderr)
            return False
        return True  # the timer tries again

    class PvmEngine(IBus.Engine):
        __gtype_name__ = "PvmEngine"

        def do_process_key_event(self, keyval, keycode, state):
            global _nudge_eaten
            # ibus counts keycodes from 8 lower than X
            if bool(_nudge) and keycode + 8 == _nudge[0] and monotonic() < _nudge[1]:
                _nudge_eaten = True
                return True
            return False

        def do_focus_in(self):
            global _focused, _caret
            _focused = self
            self.has_caret = False
            _send_ime()
            # the cursor it reported while another context had the focus
            if getattr(self, "caret", None):
                _caret = self.caret
                _send_caret()
            # a text field an app focused itself, such as after switching
            # views, is somewhere else; not for a focus the press gave, and
            # not while touch selection handles or menu dismissals are active
            if not _touch_suppress_nudge and not (_nudge and monotonic() < _nudge[1]):
                _schedule_nudge()

        def do_focus_out(self):
            global _focused
            self.has_caret = False
            if _focused is self:
                _focused = None
                _send_ime()

        def do_disable(self):
            self.has_caret = False
            if _focused is self:
                _send_ime()

        def do_set_cursor_location(self, x, y, w, h):
            global _caret
            if w < 0 or h <= 0:
                self.has_caret = False
                if _focused is self:
                    _send_ime()
                return
            self.has_caret = True
            self.caret = (x, y, w, h)
            if _focused is self:
                _caret = self.caret
                _send_caret()
                _send_ime()

    try:
        factory = IBus.Factory.new(bus.get_connection())
        factory.add_engine("pvm", GObject.type_from_name("PvmEngine"))
        component = IBus.Component(name="org.pvm.Engine", description="pvm", version="1", license="GPL",
                                   author="pvm", homepage="", command_line="", textdomain="")
        # layout "default" keeps the keymap the client set
        component.add_engine(IBus.EngineDesc(name="pvm", longname="pvm", description="host input method text",
                                             language="other", license="GPL", author="pvm", icon="", layout="default"))
        bus.register_component(component)

        def engine_set(b, res):
            try:
                b.set_global_engine_async_finish(res)
            except Exception as e:
                print("pvm: ibus engine failed; input method text is typed with xdotool: %s" % e, file=sys.stderr)

        # ibus-daemon asks this process for the engine before it answers,
        # so a blocking call would wait for itself
        bus.set_global_engine_async("pvm", -1, None, engine_set)
    except Exception as e:
        print("pvm: ibus engine failed; input method text is typed with xdotool: %s" % e, file=sys.stderr)
        return False

    def lost(_bus):
        global _focused
        _focused = None
        _send_ime()
        tries[0] = 0
        GLib.timeout_add(1000, _start_engine)

    bus.connect("disconnected", lost)
    # the objects live as long as the connection
    _start_engine.held = (bus, factory, component, PvmEngine)
    print("pvm: ibus engine ready", file=sys.stderr)
    return False


GLib.timeout_add(1000, _start_engine)

_init = KeyboardServer.__init__


def __init__(self, *args, **kwargs):
    global _server
    _server = self
    _init(self, *args, **kwargs)


KeyboardServer.__init__ = __init__

from xpra.server.subsystem.pointer import PointerServer  # noqa: E402

_button_action = PointerServer.do_process_button_action
_process_mouse_common = PointerServer.process_mouse_common

import math  # noqa: E402

_touch_sock = os.environ.pop("PVM_TOUCH_SOCK", "")
_touch_dgram = None
_active_touch_ids = set()
_dismiss_touch_ids = set()
_longpress_touch_ids = set()
_hold_timers = {}
_touch_reset_gen = 0
_longpress_pending_end = {}
_menu_touches = {}
_menu_coast_timer = 0
_menu_coast_state = None
_last_touch_at = 0.0
_in_button_action = False
_NON_MENU_OR_TYPES = frozenset(("TOOLTIP", "NOTIFICATION", "SPLASH", "DND"))
_SCROLLABLE_OR_MENU_MIN_W = 80
_SCROLLABLE_OR_MENU_MIN_H = 180
_NATIVE_TOUCH_LONGPRESS_CLASSES = ("firefox", "chromium", "google-chrome", "microsoft-edge")
_SCROLL_UNITS_PER_PX = 120.0 / 56.0
_LONGPRESS_HOLD_MS = 550
_MENU_COAST_INTERVAL_MS = 16
_MENU_COAST_TAU_S = 0.30
_MENU_FLICK_MIN_VEL = 220.0
_MENU_FLICK_STOP_VEL = 35.0
_MENU_FLICK_PAUSE_RESET_S = 0.065
_xtest_lib = []


def _xtest():
    if not _xtest_lib:
        try:
            lib = ctypes.CDLL(ctypes.util.find_library("Xtst") or "libXtst.so.6")
            lib.XTestFakeMotionEvent.argtypes = [ctypes.c_void_p, ctypes.c_int, ctypes.c_int, ctypes.c_int, ctypes.c_ulong]
            lib.XTestFakeButtonEvent.argtypes = [ctypes.c_void_p, ctypes.c_uint, ctypes.c_int, ctypes.c_ulong]
            _xtest_lib.append(lib)
        except Exception:
            _xtest_lib.append(None)
    return _xtest_lib[0]


def _xtest_warp(ax, ay):
    lib = _xtest()
    if lib is None:
        return False
    try:
        mons = _monitors()
        lib.XTestFakeMotionEvent(mons.display, -1, int(round(ax)), int(round(ay)), 0)
        mons.x11.XFlush(mons.display)
        return True
    except Exception:
        return False


def _xtest_right_click(ax, ay):
    lib = _xtest()
    if lib is None:
        return False
    try:
        mons = _monitors()
        lib.XTestFakeMotionEvent(mons.display, -1, int(round(ax)), int(round(ay)), 0)
        lib.XTestFakeButtonEvent(mons.display, 3, 1, 0)
        lib.XTestFakeButtonEvent(mons.display, 3, 0, 0)
        mons.x11.XFlush(mons.display)
        return True
    except Exception:
        return False


def _window_has_native_touch_longpress(win):
    if win is None:
        return False
    cached = getattr(win, "_pvm_native_lp", None)
    if cached is not None:
        return cached
    native_lp = False
    try:
        cinst = win.get_property("class-instance") or ()
        joined = " ".join(str(x).lower() for x in cinst)
        if any(tok in joined for tok in _NATIVE_TOUCH_LONGPRESS_CLASSES):
            native_lp = True
    except Exception:
        pass
    if not native_lp:
        try:
            pid = int(win.get_property("pid") or 0)
            if pid > 0:
                exe = os.readlink(f"/proc/{pid}/exe")
                if os.path.exists(os.path.join(os.path.dirname(exe), "v8_context_snapshot.bin")):
                    native_lp = True
        except Exception:
            pass
    try:
        win._pvm_native_lp = native_lp
    except Exception:
        pass
    return native_lp


def _cancel_hold_timer(touch_id):
    tid = _hold_timers.pop(touch_id, 0)
    if tid:
        try:
            GLib.source_remove(tid)
        except Exception:
            pass


def _cancel_all_hold_timers():
    for touch_id in list(_hold_timers.keys()):
        _cancel_hold_timer(touch_id)


def _cancel_menu_coast():
    global _menu_coast_timer, _menu_coast_state
    was = bool(_menu_coast_timer)
    if _menu_coast_timer:
        tid, _menu_coast_timer = _menu_coast_timer, 0
        try:
            GLib.source_remove(tid)
        except Exception:
            pass
    _menu_coast_state = None
    return was


def _tick_menu_coast():
    global _menu_coast_timer, _menu_coast_state
    st = _menu_coast_state
    if not _menu_coast_timer or st is None:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    menu_xid, vx, vy, last_t = st
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
        mapped = False
        with xswallow:
            mapped = bool(X11WindowBindings().is_mapped(menu_xid))
        if not mapped:
            _menu_coast_timer = 0
            _menu_coast_state = None
            return False
    except Exception:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    now = monotonic()
    dt = max(0.0, min(0.05, now - last_t))
    if dt <= 0.0:
        return True
    decay = math.exp(-dt / _MENU_COAST_TAU_S)
    vx *= decay
    vy *= decay
    if math.hypot(vx, vy) < _MENU_FLICK_STOP_VEL:
        _menu_coast_timer = 0
        _menu_coast_state = None
        return False
    _send_touch_dgram(5, 0, -vx * dt * _SCROLL_UNITS_PER_PX, -vy * dt * _SCROLL_UNITS_PER_PX)
    st[1] = vx
    st[2] = vy
    st[3] = now
    return True


def _find_open_or_menu_at(srv, ax, ay):
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return 0
    found = 0
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4:
                continue
            gx, gy, gw, gh = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            if gw < _SCROLLABLE_OR_MENU_MIN_W or gh < _SCROLLABLE_OR_MENU_MIN_H:
                continue
            if gx <= ax < gx + gw and gy <= ay < gy + gh:
                found = xid
    return found


def _mapped_or_menu_xids(srv):
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return frozenset()
    res = set()
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4 or int(geom[2]) <= 1 or int(geom[3]) <= 1:
                continue
            res.add(xid)
    return frozenset(res)


def _flush_longpress_pending_end():
    if not _longpress_pending_end:
        return
    items = list(_longpress_pending_end.items())
    _longpress_pending_end.clear()
    for tid, (nx, ny) in items:
        if tid not in _active_touch_ids:
            _send_touch_dgram(3, tid, nx, ny)


def _on_touch_longpress(srv, touch_id, ax, ay, nx, ny):
    _hold_timers.pop(touch_id, None)
    if touch_id not in _active_touch_ids or len(_active_touch_ids) != 1:
        return False
    _active_touch_ids.discard(touch_id)
    _longpress_touch_ids.add(touch_id)
    gen = _touch_reset_gen
    before_menus = _mapped_or_menu_xids(srv)
    _longpress_pending_end[touch_id] = (nx, ny)
    # Emit right-click before ending the touch so multi-selection widgets
    # (e.g. Thunar's ExoIconView) open the context menu for the full selection
    # instead of collapsing it on emulated ButtonRelease(1). If no menu opens
    # while the touch is active (e.g. GtkTextView in gedit), end the touch and
    # retry the right-click once (re-checking before retrying so a slow menu
    # is never dismissed).
    _xtest_right_click(ax, ay)

    def _retry():
        if _touch_reset_gen != gen:
            return False
        if not (_mapped_or_menu_xids(srv) - before_menus):
            _xtest_right_click(ax, ay)
        return False

    def _finish():
        pending = _longpress_pending_end.pop(touch_id, None)
        if _touch_reset_gen != gen:
            return False
        if pending is not None and touch_id not in _active_touch_ids:
            _send_touch_dgram(3, touch_id, pending[0], pending[1])
        if not (_mapped_or_menu_xids(srv) - before_menus):
            GLib.timeout_add(40, _retry)
        return False

    GLib.timeout_add(50, _finish)
    return False


class _XCrossingEvent(ctypes.Structure):
    _fields_ = [
        ("type", ctypes.c_int), ("serial", ctypes.c_ulong),
        ("send_event", ctypes.c_int), ("display", ctypes.c_void_p),
        ("window", ctypes.c_ulong), ("root", ctypes.c_ulong),
        ("subwindow", ctypes.c_ulong), ("time", ctypes.c_ulong),
        ("x", ctypes.c_int), ("y", ctypes.c_int),
        ("x_root", ctypes.c_int), ("y_root", ctypes.c_int),
        ("mode", ctypes.c_int), ("detail", ctypes.c_int),
        ("same_screen", ctypes.c_int), ("focus", ctypes.c_int),
        ("state", ctypes.c_uint),
    ]


class _XEventPad(ctypes.Union):
    _fields_ = [("xcrossing", _XCrossingEvent), ("pad", ctypes.c_long * 24)]


def _try_dismiss_open_or_menus(srv, ax, ay):
    """When an override_redirect popup menu (such as Electron's MenuHost
    context menu) is open and a finger touches outside it, dismiss only that
    menu via synthetic NotifyGrab/NotifyUngrab so any underlying touch
    selection handles and floating quick menu remain intact."""
    try:
        from xpra.x11.bindings.window import X11WindowBindings
        from xpra.x11.error import xswallow
    except Exception:
        return False
    candidates = []
    with xswallow:
        x11w = X11WindowBindings()
        for w in list(getattr(srv, "_id_to_window", {}).values()):
            if w is None or not hasattr(w, "is_OR") or not w.is_OR():
                continue
            if getattr(w, "_pvm_pass_input", False) or _is_input_passthrough(w):
                continue
            wtypes = set(w.get_property("window-type") or ())
            if wtypes & _NON_MENU_OR_TYPES:
                continue
            xid = int(getattr(w, "xid", 0) or 0)
            if not xid or not x11w.is_mapped(xid):
                continue
            geom = w.get_property("geometry")
            if not geom or len(geom) < 4:
                continue
            gx, gy, gw, gh = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            if gw <= 1 or gh <= 1:
                continue
            if gx <= ax < gx + gw and gy <= ay < gy + gh:
                return False
            candidates.append(xid)
    if not candidates:
        return False
    try:
        mons = _monitors()
        for xid in candidates:
            for ev_type, mode in ((7, 1), (8, 2)):
                ev = _XEventPad()
                ev.xcrossing.type = ev_type
                ev.xcrossing.window = xid
                ev.xcrossing.root = mons.root
                ev.xcrossing.mode = mode
                ev.xcrossing.detail = 0
                ev.xcrossing.same_screen = 1
                ev.xcrossing.focus = 1
                mons.x11.XSendEvent(mons.display, xid, 0, 0, ctypes.byref(ev))
        mons.x11.XFlush(mons.display)
    except Exception:
        return False
    for _ in range(6):
        time.sleep(0.005)
        with xswallow:
            x11w = X11WindowBindings()
            if any(not x11w.is_mapped(xid) for xid in candidates):
                return True
    return False


def do_process_button_action(self, proto, device_id, wid, button, pressed, pointer, props):
    global _in_button_action, _last_touch_at, _touch_suppress_nudge
    if pressed and button in (1, 2, 3):
        _last_touch_at = 0.0
        _touch_suppress_nudge = False
    _in_button_action = True
    try:
        r = _button_action(self, proto, device_id, wid, button, pressed, pointer, props)
    finally:
        _in_button_action = False
    # a click into text moves the cursor
    if button == 1 and not pressed:
        _touch_suppress_nudge = False
        _schedule_nudge()
        GLib.timeout_add(110, _confirm_ime_after_click)
    return r


def process_mouse_common(self, proto, device_id, wid, opointer, props=None):
    # Suppress touch-induced XTestFakeMotionEvent during active touch or
    # shortly afterward; Chromium hides touch selection handles on kMouseMoved.
    if (not _in_button_action and _touch_sock
            and (_active_touch_ids or (_last_touch_at and (monotonic() - _last_touch_at) < 0.45))):
        return None
    return _process_mouse_common(self, proto, device_id, wid, opointer, props)


PointerServer.do_process_button_action = do_process_button_action
PointerServer.process_mouse_common = process_mouse_common


def _send_touch_dgram(op, touch_id, nx, ny):
    global _touch_dgram
    if not _touch_sock:
        return
    try:
        if _touch_dgram is None:
            _touch_dgram = socket.socket(socket.AF_UNIX, socket.SOCK_DGRAM)
        _touch_dgram.sendto(
            struct.pack("=BBHIdd", op & 0xFF, 0, 0, touch_id & 0xFFFFFFFF, float(nx), float(ny)),
            _touch_sock,
        )
    except OSError:
        pass


def _process_pvm_touch(self, proto, packet):
    global _last_touch_at, _nudge_gen, _touch_suppress_nudge, _menu_coast_timer, _menu_coast_state, _touch_reset_gen
    if self.readonly or not _touch_sock:
        return
    ss = self.get_server_source(proto)
    if ss is not None and hasattr(ss, "emit"):
        try:
            ss.emit("user-event", "pvm-touch")
            if getattr(ss, "uuid", None):
                self.last_mouse_user = ss.uuid
            self.set_ui_driver(ss)
        except Exception:
            pass
    try:
        op = int(packet[1])
        touch_id = int(packet[2])
        wid = int(packet[3])
        sx_100 = int(packet[4])
        sy_100 = int(packet[5])
        is_tap = bool(packet[6]) if len(packet) > 6 else False
    except (IndexError, TypeError, ValueError):
        return
    if op == 4:
        _touch_reset_gen += 1
        _cancel_all_hold_timers()
        _cancel_menu_coast()
        _active_touch_ids.clear()
        _dismiss_touch_ids.clear()
        _longpress_touch_ids.clear()
        _longpress_pending_end.clear()
        _menu_touches.clear()
        _last_touch_at = monotonic()
        _send_touch_dgram(4, 0, 0.0, 0.0)
        return
    _last_touch_at = monotonic()
    if touch_id in _dismiss_touch_ids:
        if op == 3:
            _dismiss_touch_ids.discard(touch_id)
            _active_touch_ids.discard(touch_id)
        return
    if touch_id in _longpress_touch_ids:
        if op == 3:
            _longpress_touch_ids.discard(touch_id)
            _active_touch_ids.discard(touch_id)
        return
    rx = sx_100 / 100.0
    ry = sy_100 / 100.0
    try:
        adj = self._adjust_pointer(proto, 0, wid, [rx, ry])
        ax, ay = float(adj[0]), float(adj[1])
    except Exception:
        ax, ay = rx, ry
    try:
        sw, sh = self.get_display_size()
    except Exception:
        return
    nx = min(max(ax / max(1.0, float(sw)), 0.0), 0.99999)
    ny = min(max(ay / max(1.0, float(sh)), 0.0), 0.99999)

    if touch_id in _menu_touches:
        st = _menu_touches[touch_id]
        if op == 2:
            now = monotonic()
            if not st[6]:
                st[6] = True
                _xtest_warp(st[1], st[2])
            dx = ax - st[3]
            dy = ay - st[4]
            dt = max(0.001, min(0.1, now - st[5]))
            inst_vx = dx / dt
            inst_vy = dy / dt
            if st[7] == 0.0 and st[8] == 0.0:
                st[7], st[8] = inst_vx, inst_vy
            else:
                st[7] = 0.6 * st[7] + 0.4 * inst_vx
                st[8] = 0.6 * st[8] + 0.4 * inst_vy
            st[3], st[4], st[5] = ax, ay, now
            _send_touch_dgram(5, 0, -dx * _SCROLL_UNITS_PER_PX, -dy * _SCROLL_UNITS_PER_PX)
            return
        if op == 3:
            _menu_touches.pop(touch_id, None)
            _active_touch_ids.discard(touch_id)
            if st[6]:
                now = monotonic()
                if (now - st[5]) <= _MENU_FLICK_PAUSE_RESET_S and math.hypot(st[7], st[8]) >= _MENU_FLICK_MIN_VEL:
                    _cancel_menu_coast()
                    _menu_coast_state = [st[0], st[7], st[8], now]
                    _menu_coast_timer = GLib.timeout_add(_MENU_COAST_INTERVAL_MS, _tick_menu_coast)
            elif not st[9]:
                nx0 = min(max(st[1] / max(1.0, float(sw)), 0.0), 0.99999)
                ny0 = min(max(st[2] / max(1.0, float(sh)), 0.0), 0.99999)
                _send_touch_dgram(1, touch_id, nx0, ny0)
                GLib.timeout_add(18, lambda: (_send_touch_dgram(3, touch_id, nx0, ny0), False)[1])
            return

    if op == 1:
        _touch_reset_gen += 1
        _flush_longpress_pending_end()
        _active_touch_ids.add(touch_id)
        if len(_active_touch_ids) > 1:
            _cancel_all_hold_timers()
        # Cancel pending Control_R nudge timers and suppress focus-in nudges
        # while touch gestures or selection handles are active; Chromium hides
        # touch selection handles on kKeyPressed.
        _touch_suppress_nudge = True
        _nudge_gen += 1
        menu_xid = _find_open_or_menu_at(self, ax, ay)
        if menu_xid:
            _cancel_all_hold_timers()
            was_coasting = _cancel_menu_coast()
            _menu_touches[touch_id] = [menu_xid, ax, ay, ax, ay, monotonic(), False, 0.0, 0.0, was_coasting]
            return
        if _try_dismiss_open_or_menus(self, ax, ay):
            _dismiss_touch_ids.add(touch_id)
            return
        win = None
        if wid:
            win = self.get_window(wid) if hasattr(self, "get_window") else getattr(self, "_id_to_window", {}).get(wid)
            if win is not None and hasattr(win, "is_OR") and not win.is_OR():
                if getattr(self, "_has_focus", 0) != wid:
                    try:
                        self._focus(ss, wid, None)
                    except Exception:
                        pass
        if (len(_active_touch_ids) == 1 and win is not None
                and hasattr(win, "is_OR") and not win.is_OR()
                and not _window_has_native_touch_longpress(win)):
            _cancel_hold_timer(touch_id)
            _hold_timers[touch_id] = GLib.timeout_add(
                _LONGPRESS_HOLD_MS, _on_touch_longpress, self, touch_id, ax, ay, nx, ny
            )
    elif op == 2:
        _cancel_hold_timer(touch_id)
        _active_touch_ids.add(touch_id)
    elif op == 3:
        _cancel_hold_timer(touch_id)
        _active_touch_ids.discard(touch_id)

    _send_touch_dgram(op, touch_id, nx, ny)
    if op == 3 and is_tap:
        _touch_suppress_nudge = False
        if _focused is not None:
            _schedule_nudge()
        GLib.timeout_add(110, _confirm_ime_after_click)


PointerServer._process_pvm_touch = _process_pvm_touch
_init_pointer_handlers = PointerServer.init_packet_handlers


def init_packet_handlers(self):
    _init_pointer_handlers(self)
    self.add_packet_handler("pvm-touch", self._process_pvm_touch, True)


PointerServer.init_packet_handlers = init_packet_handlers


def _patch_server_base(mod):
    ServerBase = mod.ServerBase
    _make_hello = ServerBase.make_hello
    _cleanup_protocol = ServerBase.cleanup_protocol

    def make_hello(self, source):
        caps = _make_hello(self, source)
        caps["pvm.touch"] = bool(_touch_sock and os.path.exists(_touch_sock))
        return caps

    def cleanup_protocol(self, protocol):
        global _touch_reset_gen
        if _touch_sock:
            _touch_reset_gen += 1
            _cancel_all_hold_timers()
            _cancel_menu_coast()
            _active_touch_ids.clear()
            _dismiss_touch_ids.clear()
            _longpress_touch_ids.clear()
            _longpress_pending_end.clear()
            _menu_touches.clear()
            _send_touch_dgram(4, 0, 0.0, 0.0)
        return _cleanup_protocol(self, protocol)

    ServerBase.make_hello = make_hello
    ServerBase.cleanup_protocol = cleanup_protocol
_get_keycode = KeyboardServer.get_keycode


def get_keycode(self, ss, client_keycode, keyname, pressed, modifiers, keyval, keystr, group):
    global _server, _touch_suppress_nudge
    _server = self
    if pressed:
        _touch_suppress_nudge = False
    text = client_keycode == 0 and bool(keystr) and keystr.isprintable()
    if text and keyname.startswith("U+"):
        keycode, rgroup = -1, group
    else:
        keycode, rgroup = _get_keycode(self, ss, client_keycode, keyname, pressed, modifiers, keyval, keystr, group)
    if keycode < 0 and pressed and text:
        if _commit(keystr):
            _schedule_nudge()
        else:
            _text.put(keystr)
    return keycode, rgroup


KeyboardServer.get_keycode = get_keycode

from xpra.server.window.compress import WindowSource  # noqa: E402

# a selection line or a few lines of text; Xpra caps its own rgb
# threshold at 16384 pixels
_LOSSLESS_PIXELS = 256 * 1024
# a click repaints up to a whole message, about 1.1 megapixels in a
# maximized Claude Desktop; whole-window repaints stay lossy
_QUIET_LOSSLESS_PIXELS = 1200 * 1000
_QUIET_SECONDS = 0.3
# a larger update goes out as rgb when lz4 shrinks its pixels to this
# share of their 4 bytes: text at a quarter or less, photos at 0.7 and more
_RGB_GOOD_RATIO = 0.25
# a judgement holds this long, as sampling costs a few milliseconds in a
# busy VM; an update that went out as rgb is judged by its real size
_RGB_JUDGED_SECONDS = 0.5
_update_encoding_options = WindowSource.update_encoding_options
_do_get_auto_encoding = WindowSource.do_get_auto_encoding


def update_encoding_options(self, force_reload=False):
    _update_encoding_options(self, force_reload)
    self._rgb_auto_threshold = max(self._rgb_auto_threshold, _LOSSLESS_PIXELS)


WindowSource.update_encoding_options = update_encoding_options


def do_get_auto_encoding(self, w, h, options, current_encoding, encoding_options):
    n = w * h
    if not self.has_shape and self.encoding != "grayscale":
        lossless = n <= _LOSSLESS_PIXELS
        if not lossless and n <= _QUIET_LOSSLESS_PIXELS:
            # the damage being encoded is among the recorded events
            now = monotonic()
            recent = sum(ew * eh for when, _x, _y, ew, eh in tuple(self.statistics.last_damage_events)
                         if now - when < _QUIET_SECONDS)
            lossless = recent <= 2 * n
        if lossless:
            if self.image_depth > 24 and self.client_bit_depth > 24 and "rgb32" in encoding_options:
                return "rgb32"
            if "rgb24" in encoding_options:
                return "rgb24"
    return _do_get_auto_encoding(self, w, h, options, current_encoding, encoding_options)


WindowSource.do_get_auto_encoding = do_get_auto_encoding

from xpra.net.lz4.lz4 import compress as lz4_compress  # noqa: E402

_make_data_packet = WindowSource.make_data_packet


def _lz4_ratio(image):
    """lz4's ratio on 8 strips of rows spread over the image, a 32nd of it."""
    if image.get_bytesperpixel() != 4:
        return None
    h = image.get_height()
    stride = image.get_rowstride()
    rows = max(1, h // 256)
    pixels = memoryview(image.get_pixels())
    data = b"".join(pixels[(i * h // 8) * stride:(i * h // 8 + rows) * stride] for i in range(8))
    return len(lz4_compress(data)) / len(data)


def _last_rgb(self):
    for when, coding, pixels, _bpp, csize, _elapsed in reversed(tuple(self.statistics.encoding_stats)):
        if coding.startswith("rgb") and pixels >= _LOSSLESS_PIXELS:
            return when, csize <= _RGB_GOOD_RATIO * 4 * pixels
    return 0.0, False


def make_data_packet(self, damage_time, process_damage_time, image, coding, sequence, options, flush=0):
    rgb = "rgb32" if self.image_depth > 24 and self.client_bit_depth > 24 else "rgb24"
    if (coding in ("jpeg", "webp") and not self.has_shape and rgb in self._encoders
            and image.get_width() * image.get_height() >= _LOSSLESS_PIXELS):
        now = monotonic()
        rgb_at, rgb_ok = _last_rgb(self)
        judged_at, judged_ok = getattr(self, "_pvm_rgb_judged", (0.0, False))
        if now - rgb_at < _RGB_JUDGED_SECONDS and rgb_at >= judged_at:
            ok = rgb_ok
        elif now - judged_at < _RGB_JUDGED_SECONDS:
            ok = judged_ok
        else:
            ratio = _lz4_ratio(image)
            ok = ratio is not None and ratio <= _RGB_GOOD_RATIO
            self._pvm_rgb_judged = (now, ok)
        if ok:
            coding = rgb
    return _make_data_packet(self, damage_time, process_damage_time, image, coding, sequence, options, flush)


WindowSource.make_data_packet = make_data_packet

def _is_input_passthrough(window):
    """Return True when an X11 window has an empty ShapeInput region (0 rects),
    meaning X11 routes pointer/touch events straight through it."""
    xid = getattr(window, "xid", 0)
    if not xid:
        return False
    try:
        from xpra.x11.bindings.shape import XShapeBindings
        from xpra.x11.error import xswallow
        with xswallow:
            rects = XShapeBindings().XShapeGetRectangles(xid, 2)
            return rects is not None and len(rects) == 0
    except Exception:
        return False
    return False


def _patch_metadata(mod):
    orig = mod.make_window_metadata

    def make_window_metadata(window, propname, skip_defaults=False):
        res = orig(window, propname, skip_defaults)
        if propname == "xid" and _is_input_passthrough(window):
            if res is None:
                res = {}
            else:
                res = dict(res)
            res["pvm-pass-input"] = True
            window._pvm_pass_input = True
        return res

    mod.make_window_metadata = make_window_metadata


def _patch_frames(window_module):
    from xpra.x11.error import xswallow
    from xpra.x11.models.base import BaseWindowModel
    from xpra.x11.models.core import CoreX11WindowModel

    sync = CoreX11WindowModel._sync_frame
    update_state = BaseWindowModel.update_wm_state
    shape_event = CoreX11WindowModel.do_x11_shape_event

    def sync_frame(self, *args):
        if isinstance(self, BaseWindowModel) and self.get_property("fullscreen"):
            with xswallow:
                self.array_set("_NET_FRAME_EXTENTS", "u32", (0, 0, 0, 0))
            return
        sync(self, *args)

    def update_wm_state(self, prop, b):
        update_state(self, prop, b)
        if prop == "fullscreen":
            self._sync_frame()

    def do_x11_shape_event(self, event):
        shape_event(self, event)
        passthru = _is_input_passthrough(self)
        if passthru != getattr(self, "_pvm_pass_input", False):
            self._pvm_pass_input = passthru
            srv = _server
            if srv is not None:
                wid = getattr(srv, "_window_to_id", {}).get(self, 0)
                if wid:
                    for ss in list(srv._server_sources.values()):
                        try:
                            ss.send("window-metadata", wid, {"pvm-pass-input": passthru})
                        except Exception as e:
                            print("pvm: send pass-input: %s" % e, file=sys.stderr)

    CoreX11WindowModel._sync_frame = sync_frame
    # the property handlers hold the function itself
    for cls in (CoreX11WindowModel, BaseWindowModel, window_module.WindowModel):
        handlers = cls.__dict__.get("_py_property_handlers")
        if handlers and handlers.get("frame") is sync:
            handlers["frame"] = sync_frame
    BaseWindowModel.update_wm_state = update_wm_state
    CoreX11WindowModel.do_x11_shape_event = do_x11_shape_event


def _is_model_resizable(window):
    try:
        if hasattr(window, "is_OR") and window.is_OR():
            return False
        if hasattr(window, "is_tray") and window.is_tray():
            return False
        if window.get_property("fullscreen") or window.get_property("maximized"):
            return False
    except Exception:
        return False
    sc = None
    try:
        sc = window.get_property("size-constraints")
    except Exception:
        pass
    if sc:
        if sc.get("resizable") is False:
            return False
        mins = sc.get("minimum-size")
        maxs = sc.get("maximum-size")
        if (mins and maxs and len(mins) >= 2 and len(maxs) >= 2
                and int(mins[0]) > 0 and int(mins[1]) > 0
                and int(maxs[0]) > 0 and int(maxs[1]) > 0
                and int(mins[0]) >= int(maxs[0]) and int(mins[1]) >= int(maxs[1])):
            return False
    return True


def _clamp_model_to_monitor(window, initial=False):
    if not _is_model_resizable(window):
        return
    from xpra.x11.bindings.window import X11WindowBindings
    from xpra.x11.error import xswallow
    with xswallow:
        screens = _monitors().geometries()
        if not screens:
            return
        x11w = X11WindowBindings()
        if initial:
            geom = x11w.getGeometry(window.xid)
            if not geom:
                return
            pos = window.get_property("requested-position") or geom[:2]
            size = window.get_property("requested-size") or geom[2:4]
            x, y = int(pos[0]), int(pos[1])
            w, h = int(size[0]), int(size[1])
            left = right = top = bottom = 0
        else:
            geom = window.get_property("geometry")
            if not geom or len(geom) < 4:
                return
            x, y, w, h = int(geom[0]), int(geom[1]), int(geom[2]), int(geom[3])
            frame = window.get_property("frame") or (0, 0, 0, 0)
            left, right, top, bottom = (int(v) for v in ( tuple(frame) + (0, 0, 0, 0) )[:4])
        if w <= 0 or h <= 0:
            return
        cx, cy = x + w // 2, y + h // 2
        mx, my, mw, mh = next(
            (m for m in screens if m[0] <= cx < m[0] + m[2] and m[1] <= cy < m[1] + m[3]),
            screens[0],
        )
        avail_w = max(1, mw - left - right)
        avail_h = max(1, mh - top - bottom)
        sc = window.get_property("size-constraints") or {}
        mins = sc.get("minimum-size") or (1, 1)
        min_w = max(1, int(mins[0])) if len(mins) >= 2 else 1
        min_h = max(1, int(mins[1])) if len(mins) >= 2 else 1
        nw = max(min_w, min(w, avail_w)) if w > avail_w else w
        nh = max(min_h, min(h, avail_h)) if h > avail_h else h
        nx = max(mx + left, min(x, mx + mw - right - nw)) if (nw != w or x < mx or x + nw + right > mx + mw) else x
        ny = max(my + top, min(y, my + mh - bottom - nh)) if (nh != h or y < my or y + nh + bottom > my + mh) else y
        if nw == w and nh == h and nx == x and ny == y:
            return
        if initial:
            if nw != w or nh != h:
                x11w.ResizeWindow(window.xid, nw, nh)
                window._internal_set_property("requested-size", (nw, nh))
            if (nx != x or ny != y) and window.get_property("set-initial-position"):
                x11w.MoveWindow(window.xid, nx, ny)
                window._internal_set_property("requested-position", (nx, ny))
        elif hasattr(window, "_do_update_client_geometry"):
            window._do_update_client_geometry(nx, ny, nw, nh)


def _patch_placement(window_module):
    from xpra.x11.bindings.core import X11CoreBindings
    from xpra.x11.bindings.window import X11WindowBindings
    from xpra.x11.error import xswallow

    read = window_module.WindowModel._read_initial_X11_properties

    def parent_area(xid):
        """Where the parent is on the screen: a managed window sits at 0, 0
        in its frame, which is where the client shows it."""
        x11 = X11WindowBindings()
        root = _monitors().root
        if not xid or not x11.is_mapped(xid):
            return None
        geom = x11.getGeometry(xid)
        frame = x11.getParent(xid)
        if not geom or not frame:
            return None
        if frame == root:
            return tuple(geom[:4])
        # a frame that is not shown is parked off the root
        framegeom = x11.getGeometry(frame)
        if not framegeom or x11.getParent(frame) != root or not x11.is_mapped(frame):
            return None
        return framegeom[0], framegeom[1], geom[2], geom[3]

    def read_initial(self):
        read(self)
        try:
            _clamp_model_to_monitor(self, initial=True)
        except Exception as e:
            print(f"pvm: cannot clamp window {self.xid:#x}: {e}", file=sys.stderr)
        # the server takes a window's position from its size hints, where
        # it is obsolete and 0, 0: GTK dialogs came with 0, 0 to keep
        if self.get_property("set-initial-position") and tuple(self.get_property("requested-position") or ()) != (0, 0):
            return
        try:
            place(self)
        except Exception as e:
            print(f"pvm: cannot place window {self.xid:#x}: {e}", file=sys.stderr)

    def place(self):
        parent = self.get_property("transient-for") or 0
        if not parent and "DIALOG" not in (self.get_property("window-type") or ()):
            return
        w, h = self.get_property("requested-size")
        with xswallow:
            screens = _monitors().geometries()
            area = parent_area(parent)
            if area:
                cx, cy = area[0] + area[2] // 2, area[1] + area[3] // 2
            else:
                cx, cy = X11CoreBindings().query_pointer()[:2]
            mx, my, mw, mh = next((m for m in screens if m[0] <= cx < m[0] + m[2] and m[1] <= cy < m[1] + m[3]),
                                  screens[0])
            if not area:
                area = mx, my, mw, mh
            x = area[0] + (area[2] - w) // 2
            y = area[1] + (area[3] - h) // 2
            # inside the monitor, its top left first so the title stays on it
            x = max(mx, min(x, mx + mw - w))
            y = max(my, min(y, my + mh - h))
            X11WindowBindings().MoveWindow(self.xid, x, y)
            self._internal_set_property("set-initial-position", True)
            self._internal_set_property("requested-position", (x, y))

    window_module.WindowModel._read_initial_X11_properties = read_initial


class _MonitorInfo(ctypes.Structure):
    _fields_ = [("name", ctypes.c_ulong), ("primary", ctypes.c_int), ("automatic", ctypes.c_int),
                ("noutput", ctypes.c_int), ("x", ctypes.c_int), ("y", ctypes.c_int),
                ("width", ctypes.c_int), ("height", ctypes.c_int),
                ("mwidth", ctypes.c_int), ("mheight", ctypes.c_int),
                ("outputs", ctypes.POINTER(ctypes.c_ulong))]


class _Monitors:
    """The client's monitors as RandR monitors of the X screen, which Xvfb
    keeps only while the connection that set them is open."""

    def __init__(self):
        x11 = ctypes.CDLL(ctypes.util.find_library("X11"))
        xrr = ctypes.CDLL(ctypes.util.find_library("Xrandr"))
        x11.XOpenDisplay.restype = ctypes.c_void_p
        x11.XOpenDisplay.argtypes = [ctypes.c_char_p]
        x11.XDefaultRootWindow.restype = ctypes.c_ulong
        x11.XDefaultRootWindow.argtypes = [ctypes.c_void_p]
        x11.XInternAtom.restype = ctypes.c_ulong
        x11.XInternAtom.argtypes = [ctypes.c_void_p, ctypes.c_char_p, ctypes.c_int]
        x11.XSendEvent.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_long, ctypes.c_void_p]
        x11.XFlush.argtypes = [ctypes.c_void_p]
        x11.XSync.argtypes = [ctypes.c_void_p, ctypes.c_int]
        for f in (x11.XDisplayWidth, x11.XDisplayHeight, x11.XDisplayWidthMM, x11.XDisplayHeightMM):
            f.argtypes = [ctypes.c_void_p, ctypes.c_int]
        xrr.XRRGetMonitors.restype = ctypes.POINTER(_MonitorInfo)
        xrr.XRRGetMonitors.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.POINTER(ctypes.c_int)]
        xrr.XRRFreeMonitors.argtypes = [ctypes.POINTER(_MonitorInfo)]
        xrr.XRRSetMonitor.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.POINTER(_MonitorInfo)]
        xrr.XRRDeleteMonitor.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_ulong]
        self.x11, self.xrr = x11, xrr
        self.display = x11.XOpenDisplay(None)
        if not self.display:
            raise RuntimeError("cannot open the display")
        self.root = x11.XDefaultRootWindow(self.display)
        self.count = 0

    def geometries(self):
        """The monitors as (x, y, width, height), or the screen."""
        n = ctypes.c_int()
        mons = self.xrr.XRRGetMonitors(self.display, self.root, 1, ctypes.byref(n))
        try:
            found = [(m.x, m.y, m.width, m.height) for m in mons[:n.value] if m.width > 0 and m.height > 0]
        finally:
            if mons:
                self.xrr.XRRFreeMonitors(mons)
        return found or [(0, 0, self.x11.XDisplayWidth(self.display, 0), self.x11.XDisplayHeight(self.display, 0))]

    def _list(self):
        n = ctypes.c_int()
        mons = self.xrr.XRRGetMonitors(self.display, self.root, 0, ctypes.byref(n))
        try:
            return [(m.automatic, tuple(m.outputs[i] for i in range(m.noutput)))
                    for m in mons[:n.value]]
        finally:
            if mons:
                self.xrr.XRRFreeMonitors(mons)

    def set(self, geometries, primary):
        """Sets one monitor per (x, y, width, height). Each names the
        screen's one output: GTK leaves out a monitor without an output, and
        the monitor RandR makes of an output no monitor names goes away."""
        outputs = next((o for _auto, o in self._list() if o), ())
        out = (ctypes.c_ulong * 1)(*outputs[:1])
        # millimetres at the screen's own DPI, which Xpra sets for the client
        xmm = self.x11.XDisplayWidthMM(self.display, 0) / self.x11.XDisplayWidth(self.display, 0)
        ymm = self.x11.XDisplayHeightMM(self.display, 0) / self.x11.XDisplayHeight(self.display, 0)
        for i, (x, y, w, h) in enumerate(geometries):
            mon = _MonitorInfo(
                name=self.x11.XInternAtom(self.display, f"pvm-{i}".encode(), 0),
                primary=int(i == primary), noutput=len(outputs[:1]),
                x=x, y=y, width=w, height=h, mwidth=round(w * xmm), mheight=round(h * ymm),
                outputs=ctypes.cast(out, ctypes.POINTER(ctypes.c_ulong)))
            self.xrr.XRRSetMonitor(self.display, self.root, ctypes.byref(mon))
        for i in range(len(geometries), self.count):
            self.xrr.XRRDeleteMonitor(self.display, self.root,
                                      self.x11.XInternAtom(self.display, f"pvm-{i}".encode(), 0))
        self.count = len(geometries)
        self.x11.XSync(self.display, 0)


_monitor_conn = []


def _monitors():
    """The one connection that sets the monitors and reads them."""
    if not _monitor_conn:
        _monitor_conn.append(_Monitors())
    return _monitor_conn[0]


def _patch_monitors(seamless):
    from xpra.server.source.display import DisplayConnection
    from xpra.server.common import get_sources_by_type
    set_screen_size = seamless.SeamlessServer.set_screen_size

    def set_monitors(self, w, h):
        clients = get_sources_by_type(self, DisplayConnection)
        if len(clients) != 1:
            return
        mdefs = clients[0].get_monitor_definitions() or {}
        geometries, primary = [], 0
        for i in sorted(mdefs):
            x, y, mw, mh = mdefs[i].get("geometry", (0, 0, 0, 0))
            # clipped to the screen
            mw, mh = min(mw, w - x), min(mh, h - y)
            if mw > 0 and mh > 0:
                if mdefs[i].get("primary"):
                    primary = len(geometries)
                geometries.append((x, y, mw, mh))
        if len(geometries) < 2:
            geometries = [(0, 0, w, h)]
        _monitors().set(geometries, primary)

    def try_set_monitors(self, w, h):
        try:
            set_monitors(self, w, h)
        except Exception as e:
            print(f"pvm: cannot set the monitors: {e}", file=sys.stderr)

    def set_screen_size_monitors(self, desired_w, desired_h):
        # before the resize: apps read the monitors again when the screen
        # changes size, and not when only the monitors change
        try_set_monitors(self, desired_w, desired_h)
        size = set_screen_size(self, desired_w, desired_h)
        if tuple(size) != (desired_w, desired_h):
            try_set_monitors(self, *size)
        for win in list(getattr(self, "_id_to_window", {}).values()):
            try:
                _clamp_model_to_monitor(win, initial=False)
            except Exception:
                pass
        return size

    seamless.SeamlessServer.set_screen_size = set_screen_size_monitors


def _patch_xsettings(mod):
    try:
        XSettingsServer = mod.XSettingsServer
        XSettingsType = mod.XSettingsType
    except AttributeError:
        return
    _set_xsettings = XSettingsServer.set_xsettings

    def set_xsettings(self, v):
        try:
            serial, values = v
            bn = b"Net/DoubleClickDistance"
            new_values = []
            found = False
            for t, n, val, s in values:
                if n == bn:
                    found = True
                    val = max(24, int(val))
                new_values.append((t, n, val, s))
            if not found:
                new_values.append((XSettingsType.Integer, bn, 24, 0))
            v = (serial, new_values)
        except Exception:
            pass
        return _set_xsettings(self, v)

    XSettingsServer.set_xsettings = set_xsettings


class _AfterImport(importlib.abc.MetaPathFinder):
    """Patches a module as it is imported: the window models need the X
    display, which the server opens only after this file has run."""

    hooks = {
        "xpra.server.base": _patch_server_base,
        "xpra.server.window.metadata": _patch_metadata,
        "xpra.x11.models.window": lambda m: (_patch_frames(m), _patch_placement(m)),
        "xpra.x11.server.seamless": _patch_monitors,
        "xpra.x11.subsystem.xsettings": _patch_xsettings,
        "xpra.x11.bindings.randr": lambda m: setattr(
            m, "VFB_OUTPUT_NAME", re.compile(m.VFB_OUTPUT_NAME.pattern + r"|VNC-\d+")),
    }

    def find_spec(self, name, path, target=None):
        hook = self.hooks.get(name)
        spec = importlib.machinery.PathFinder.find_spec(name, path) if hook else None
        if spec is None:
            return None
        exec_module = spec.loader.exec_module

        def run(module):
            exec_module(module)
            hook(module)

        spec.loader.exec_module = run
        return spec


sys.meta_path.insert(0, _AfterImport())


def _hold_rfb(path):
    """Keeps a client that does nothing on Xvnc's RFB socket at path,
    connecting again whenever it is not there."""

    def read(s, n):
        b = b""
        while len(b) < n:
            c = s.recv(n - len(b))
            if not c:
                raise OSError("closed")
            b += c
        return b

    missing = 0
    while True:
        try:
            if not os.path.exists(path):
                missing += 1
                if missing > 150:
                    return
            else:
                missing = 0
            with socket.socket(socket.AF_UNIX) as s:
                s.connect(path)
                read(s, 12)
                s.sendall(b"RFB 003.008\n")
                if 1 not in read(s, read(s, 1)[0]):
                    raise OSError("no security type None")
                s.sendall(b"\x01")
                if struct.unpack(">I", read(s, 4))[0] != 0:
                    raise OSError("refused")
                s.sendall(b"\x01")  # shared
                read(s, 20)
                read(s, struct.unpack(">I", read(s, 4))[0])
                # SetEncodings: raw, DesktopSize, ExtendedDesktopSize
                s.sendall(struct.pack(">BxHiii", 2, 3, 0, -223, -308))
                while s.recv(65536):
                    pass
        except OSError:
            pass
        time.sleep(0.2)


def _record_desktop_dbus(tries=[0]):
    if os.environ.get("PVM_DESKTOP") != "1":
        return False
    addr = os.environ.get("DBUS_SESSION_BUS_ADDRESS", "").strip()
    if not addr:
        tries[0] += 1
        return tries[0] < 60
    try:
        runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"
        d = os.path.join(runtime, "pvm")
        os.makedirs(d, mode=0o700, exist_ok=True)
        tmp = os.path.join(d, "dbus-desktop.addr.tmp")
        fd = os.open(tmp, os.O_WRONLY | os.O_CREAT | os.O_TRUNC, 0o600)
        with os.fdopen(fd, "w") as f:
            f.write(addr + "\n")
        os.replace(tmp, os.path.join(d, "dbus-desktop.addr"))
    except OSError as e:
        print(f"pvm: write desktop dbus address: {e}", file=sys.stderr)
    return False


GLib.timeout_add(500, _record_desktop_dbus)

_rfb = os.environ.pop("PVM_RFB_HOLD", "")
if _rfb:
    threading.Thread(target=_hold_rfb, args=(_rfb,), name="rfb-hold", daemon=True).start()

from xpra.scripts.main import main  # noqa: E402

sys.exit(main("xpra", ["xpra"] + sys.argv[1:]))

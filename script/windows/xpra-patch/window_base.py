# pvm adds this file next to the client's xpra/client/gui/window_base.pyc;
# Python loads a source file before compiled code of the same name. It runs
# the original module, then adds one thing to it.
#
# The host input method's windows, such as Microsoft Pinyin's candidates,
# opened at the top left of an app's window: the client does not know
# where the app's text cursor is. pvm's Xpra server sends it as the window
# metadata "pvm-caret", (x, y, width, height) in the window, and the
# window places the input method's composition and candidate windows
# there, as a Windows program does at its own caret.
import marshal
import os
import sys

with open(os.path.join(os.path.dirname(__file__), "window_base.pyc"), "rb") as _f:
    exec(marshal.loads(_f.read()[16:]), globals())

if sys.platform == "win32":
    import ctypes
    from ctypes import wintypes

    class _COMPOSITIONFORM(ctypes.Structure):
        _fields_ = [("dwStyle", wintypes.DWORD), ("ptCurrentPos", wintypes.POINT), ("rcArea", wintypes.RECT)]

    class _CANDIDATEFORM(ctypes.Structure):
        _fields_ = [("dwIndex", wintypes.DWORD), ("dwStyle", wintypes.DWORD),
                    ("ptCurrentPos", wintypes.POINT), ("rcArea", wintypes.RECT)]

    _CFS_POINT = 0x0002
    _CFS_EXCLUDE = 0x0080
    _imm32 = ctypes.WinDLL("imm32")
    _imm32.ImmGetContext.argtypes = [wintypes.HWND]
    _imm32.ImmGetContext.restype = wintypes.HANDLE
    _imm32.ImmReleaseContext.argtypes = [wintypes.HWND, wintypes.HANDLE]
    _imm32.ImmSetCompositionWindow.argtypes = [wintypes.HANDLE, ctypes.POINTER(_COMPOSITIONFORM)]
    _imm32.ImmSetCandidateWindow.argtypes = [wintypes.HANDLE, ctypes.POINTER(_CANDIDATEFORM)]
    _user32 = ctypes.WinDLL("user32")
    _user32.CreateCaret.argtypes = [wintypes.HWND, wintypes.HANDLE, ctypes.c_int, ctypes.c_int]
    _user32.SetCaretPos.argtypes = [ctypes.c_int, ctypes.c_int]

    def _pvm_place_ime(window, caret):
        from xpra.platform.win32.gui import get_window_handle
        hwnd = get_window_handle(window)
        if not hwnd:
            return
        # server pixels to the window's, then to the device pixels Windows
        # counts in
        x, y, w, h = window.srect(*(int(v) for v in caret))
        scale = window.get_scale_factor() if hasattr(window, "get_scale_factor") else 1
        x, y, w, h = x * scale, y * scale, max(1, w * scale), max(1, h * scale)
        himc = _imm32.ImmGetContext(hwnd)
        if himc:
            try:
                comp = _COMPOSITIONFORM(_CFS_POINT, wintypes.POINT(x, y), wintypes.RECT(0, 0, 0, 0))
                _imm32.ImmSetCompositionWindow(himc, ctypes.byref(comp))
                # candidates go below the cursor and never cover its line
                for i in range(4):
                    cand = _CANDIDATEFORM(i, _CFS_EXCLUDE, wintypes.POINT(x, y + h), wintypes.RECT(x, y, x + w, y + h))
                    _imm32.ImmSetCandidateWindow(himc, ctypes.byref(cand))
            finally:
                _imm32.ImmReleaseContext(hwnd, himc)
        # input methods that follow the system caret instead; it is never
        # shown
        if _user32.CreateCaret(hwnd, None, w, h):
            _user32.SetCaretPos(x, y)

    _update_metadata = ClientWindowBase.update_metadata  # noqa: F821

    try:
        from xpra.client.gui import pvm_touch as _pvm_touch
    except Exception as _e:
        _pvm_touch = None
        print("pvm: load touch support: %s" % _e, file=sys.stderr)

    def _pvm_update_metadata(self, metadata):
        _update_metadata(self, metadata)
        caret = metadata.get("pvm-caret")
        if caret:
            try:
                _pvm_place_ime(self, caret)
            except Exception as e:
                print("pvm: place the input method window: %s" % e, file=sys.stderr)
        ime = metadata.get("pvm-ime")
        if ime is not None and _pvm_touch is not None:
            try:
                _pvm_touch.on_ime_metadata(self, ime)
            except Exception as e:
                print("pvm: touch keyboard: %s" % e, file=sys.stderr)
        if "pvm-pass-input" in metadata and _pvm_touch is not None:
            try:
                _pvm_touch.on_pass_input_metadata(self, bool(metadata.get("pvm-pass-input")))
            except Exception as e:
                print("pvm: pass input metadata: %s" % e, file=sys.stderr)

    ClientWindowBase.update_metadata = _pvm_update_metadata  # noqa: F821

    if _pvm_touch is not None:
        _orig_init_window = ClientWindowBase.init_window  # noqa: F821
        _orig_destroy = ClientWindowBase.destroy  # noqa: F821
        _orig_set_above = getattr(ClientWindowBase, "set_above", None)  # noqa: F821

        def _pvm_init_window(self, client, metadata, client_props):
            _orig_init_window(self, client, metadata, client_props)
            try:
                _pvm_touch.setup_window(self)
            except Exception as e:
                print("pvm: attach touch support: %s" % e, file=sys.stderr)

        def _pvm_destroy(self):
            try:
                _pvm_touch.cleanup_window(self)
            except Exception as e:
                print("pvm: cleanup touch support: %s" % e, file=sys.stderr)
            return _orig_destroy(self)

        ClientWindowBase.init_window = _pvm_init_window  # noqa: F821
        ClientWindowBase.destroy = _pvm_destroy  # noqa: F821

        if callable(_orig_set_above):
            def _pvm_set_above(self, above):
                res = _orig_set_above(self, above)
                try:
                    _pvm_touch.on_window_above_changed(self)
                except Exception as e:
                    print("pvm: sync popup above state: %s" % e, file=sys.stderr)
                return res

            ClientWindowBase.set_above = _pvm_set_above  # noqa: F821

    # Multi-file and folder drag-and-drop: Xpra's built-in file transfer skips
    # directories and sends flat single files. When PVM_DROP_VM and PVM_DROP_BIN
    # are set (--drop on), upload all dropped files and folders via pvm.stream.
    _pvm_drop_vm = os.environ.get("PVM_DROP_VM", "")
    _pvm_drop_bin = os.environ.get("PVM_DROP_BIN", "")
    if _pvm_drop_vm and _pvm_drop_bin and hasattr(ClientWindowBase, "drag_data_received_cb"):  # noqa: F821
        import subprocess
        from urllib.parse import unquote, urlparse

        _orig_drag_cb = ClientWindowBase.drag_data_received_cb  # noqa: F821

        def _pvm_extract_local_paths(selection):
            uris = []
            try:
                uris = list(selection.get_uris() or [])
            except Exception:
                pass
            if not uris:
                try:
                    raw = selection.get_data()
                    if isinstance(raw, (bytes, bytearray)):
                        uris = [ln.strip() for ln in raw.decode("utf-8", "ignore").splitlines() if ln.strip() and not ln.startswith("#")]
                except Exception:
                    pass
            paths = []
            for uri in uris:
                if not uri.lower().startswith("file://"):
                    continue
                parsed = urlparse(uri)
                p = unquote(parsed.path or "")
                if parsed.netloc and parsed.netloc.lower() != "localhost":
                    p = "//" + parsed.netloc + p
                elif len(p) >= 3 and p[0] == "/" and p[2] == ":":
                    p = p[1:]
                p = os.path.normpath(p)
                if os.path.exists(p):
                    paths.append(p)
            return paths

        def _pvm_drag_data_received_cb(self, widget, context, x, y, selection, info, timestamp):
            paths = _pvm_extract_local_paths(selection)
            if not paths:
                return _orig_drag_cb(self, widget, context, x, y, selection, info, timestamp)
            try:
                subprocess.Popen(
                    [_pvm_drop_bin, "app", "__drop", _pvm_drop_vm] + paths,
                    stdin=subprocess.DEVNULL,
                    stdout=subprocess.DEVNULL,
                    stderr=subprocess.DEVNULL,
                    creationflags=getattr(subprocess, "CREATE_NO_WINDOW", 0),
                )
            except Exception as e:
                print("pvm: drop upload failed: %s" % e, file=sys.stderr)
                return _orig_drag_cb(self, widget, context, x, y, selection, info, timestamp)
            try:
                from xpra.os_util import gi_import
                Gtk = gi_import("Gtk")
                Gtk.drag_finish(context, True, False, timestamp)
            except Exception:
                pass

        ClientWindowBase.drag_data_received_cb = _pvm_drag_data_received_cb  # noqa: F821

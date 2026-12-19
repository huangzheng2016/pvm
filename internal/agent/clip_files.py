# The pvm agent puts files on the clipboard of the pvm app display with
# this script, run as the VM user with the files as arguments. It owns the
# CLIPBOARD selection and offers:
#   - x-special/gnome-copied-files & x-special/mate-copied-files: top-level
#     files and folders so file managers (Thunar, Nautilus) preserve full
#     directory trees;
#   - text/uri-list: regular files directly and any copied folders expanded
#     recursively into their regular files so browsers and Electron apps
#     (Chrome, Firefox, Claude Desktop) can paste multi-file and folder
#     contents without failing with EISDIR on directory inodes.
# Plain text (UTF8_STRING) is intentionally omitted so Xpra's to-client
# clipboard never overwrites the host's copied files with guest cache paths
# and rich-text editors do not paste paths instead of file attachments.
import ctypes
import os
import sys
from urllib.parse import quote

SELECTION_CLEAR, SELECTION_REQUEST = 29, 30
XA_ATOM, XA_INTEGER = 4, 19
PROP_MODE_REPLACE = 0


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


def expand_regular_files(paths):
    out = []
    for p in paths:
        if os.path.isdir(p) and not os.path.islink(p):
            for root, dirs, files in os.walk(p):
                dirs[:] = sorted(d for d in dirs if not os.path.islink(os.path.join(root, d)))
                for name in sorted(files):
                    full = os.path.join(root, name)
                    if os.path.isfile(full) and not os.path.islink(full):
                        out.append(full)
        elif os.path.isfile(p) and not os.path.islink(p):
            out.append(p)
    return out


def build_payloads(paths):
    top_uris = ["file://" + quote(p) for p in paths]
    reg_files = expand_regular_files(paths)
    uri_list_uris = ["file://" + quote(p) for p in reg_files] if reg_files else top_uris
    gnome = ("copy\n" + "\n".join(top_uris)).encode()
    uri_list = ("".join(u + "\r\n" for u in uri_list_uris)).encode()
    return gnome, uri_list


def main():
    paths = [os.path.abspath(p) for p in sys.argv[1:]]
    if not paths:
        sys.exit("no files")
    gnome_data, uri_list_data = build_payloads(paths)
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
    x.XGetWindowProperty.restype = ctypes.c_int
    x.XGetWindowProperty.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_ulong, ctypes.c_long, ctypes.c_long,
                                     ctypes.c_int, ctypes.c_ulong, ctypes.POINTER(ctypes.c_ulong),
                                     ctypes.POINTER(ctypes.c_int), ctypes.POINTER(ctypes.c_ulong),
                                     ctypes.POINTER(ctypes.c_ulong), ctypes.POINTER(ctypes.c_void_p)]
    x.XFree.argtypes = [ctypes.c_void_p]
    x.XSendEvent.argtypes = [ctypes.c_void_p, ctypes.c_ulong, ctypes.c_int, ctypes.c_long, ctypes.POINTER(XEvent)]
    x.XFlush.argtypes = [ctypes.c_void_p]

    dpy = x.XOpenDisplay(None)
    if not dpy:
        sys.exit("cannot open display %s" % os.environ.get("DISPLAY", ""))

    def atom(name):
        return x.XInternAtom(dpy, name.encode(), 0)

    clipboard = atom("CLIPBOARD")
    targets_atom = atom("TARGETS")
    timestamp_atom = atom("TIMESTAMP")
    multiple_atom = atom("MULTIPLE")
    atom_pair = atom("ATOM_PAIR")
    offers = {
        atom("x-special/gnome-copied-files"): gnome_data,
        atom("x-special/mate-copied-files"): gnome_data,
        atom("text/uri-list"): uri_list_data,
    }
    advertised = [targets_atom, timestamp_atom, multiple_atom] + list(offers)
    win = x.XCreateSimpleWindow(dpy, x.XDefaultRootWindow(dpy), 0, 0, 1, 1, 0, 0, 0)
    x.XSetSelectionOwner(dpy, clipboard, win, 0)
    if x.XGetSelectionOwner(dpy, clipboard) != win:
        sys.exit("cannot own the clipboard")
    x.XFlush(dpy)
    # the caller waits for this process; serve the selection from a child
    if os.fork() > 0:
        os._exit(0)
    os.setsid()
    null = os.open(os.devnull, os.O_RDWR)
    for fd in (0, 1, 2):
        os.dup2(null, fd)

    def serve_target(requestor, target, prop):
        if target == targets_atom:
            arr = (ctypes.c_ulong * len(advertised))(*advertised)
            x.XChangeProperty(dpy, requestor, prop, XA_ATOM, 32, PROP_MODE_REPLACE, arr, len(advertised))
            return True
        if target == timestamp_atom:
            ts = (ctypes.c_ulong * 1)(0)
            x.XChangeProperty(dpy, requestor, prop, XA_INTEGER, 32, PROP_MODE_REPLACE, ts, 1)
            return True
        if target in offers:
            data = offers[target]
            x.XChangeProperty(dpy, requestor, prop, target, 8, PROP_MODE_REPLACE, data, len(data))
            return True
        return False

    ev = XEvent()
    while True:
        x.XNextEvent(dpy, ctypes.byref(ev))
        if ev.type == SELECTION_CLEAR:
            return
        if ev.type != SELECTION_REQUEST:
            continue
        req = ev.request
        prop = req.property or req.target
        if req.target == multiple_atom:
            if req.property == 0:
                prop = 0
            else:
                actual_type = ctypes.c_ulong()
                actual_fmt = ctypes.c_int()
                nitems = ctypes.c_ulong()
                after = ctypes.c_ulong()
                raw = ctypes.c_void_p()
                if x.XGetWindowProperty(dpy, req.requestor, req.property, 0, 1024, 0, atom_pair,
                                        ctypes.byref(actual_type), ctypes.byref(actual_fmt),
                                        ctypes.byref(nitems), ctypes.byref(after), ctypes.byref(raw)) == 0 and raw.value:
                    try:
                        count = nitems.value - (nitems.value % 2)
                        pairs = (ctypes.c_ulong * count).from_address(raw.value)
                        out = [pairs[i] for i in range(count)]
                        for i in range(0, count, 2):
                            t_atom, p_atom = out[i], out[i + 1]
                            if p_atom == 0 or not serve_target(req.requestor, t_atom, p_atom):
                                out[i + 1] = 0
                        arr = (ctypes.c_ulong * count)(*out)
                        x.XChangeProperty(dpy, req.requestor, req.property, atom_pair, 32, PROP_MODE_REPLACE, arr, count)
                    finally:
                        x.XFree(raw)
                else:
                    prop = 0
        elif not serve_target(req.requestor, req.target, prop):
            prop = 0
        reply = XEvent()
        reply.notify = SelectionNotify(type=31, send_event=1, display=dpy, requestor=req.requestor,
                                       selection=req.selection, target=req.target, property=prop, time=req.time)
        x.XSendEvent(dpy, req.requestor, 0, 0, ctypes.byref(reply))
        x.XFlush(dpy)


if __name__ == "__main__":
    main()

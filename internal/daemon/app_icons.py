# Prints the icon of each program named on the command line, for the
# tiles of PVM Desktop: a line "<program> <mime> <base64>" for each one
# that has an icon. It reads the program's desktop entry the way a menu
# does and prefers the hicolor theme, where a program installs its own
# icon, to the look of the guest's icon theme. The daemon checks what it
# prints again; this script only keeps the work small.
import base64
import os
import re
import shlex
import sys

LIMIT = 256 * 1024
HOME = os.path.expanduser("~")
DATA = [
    os.path.join(HOME, ".local/share"),
    os.path.join(HOME, ".local/share/flatpak/exports/share"),
    "/var/lib/flatpak/exports/share",
    "/var/lib/snapd/desktop",
    "/usr/local/share",
    "/usr/share",
]


def entry(path):
    """The keys of the [Desktop Entry] group, unlocalized."""
    keys, inside = {}, False
    try:
        with open(path, encoding="utf-8", errors="replace") as f:
            for line in f:
                line = line.strip()
                if line.startswith("["):
                    inside = line == "[Desktop Entry]"
                elif inside and "=" in line:
                    k, v = line.split("=", 1)
                    keys.setdefault(k.strip(), v.strip())
    except OSError:
        pass
    return keys


def program(exec_line):
    """The program an Exec line runs, past env and its assignments."""
    try:
        words = shlex.split(exec_line)
    except ValueError:
        words = exec_line.split()
    while words and (os.path.basename(words[0]) == "env" or re.match(r"^[A-Za-z_][A-Za-z0-9_]*=", words[0])):
        words = words[1:]
    return os.path.basename(words[0]) if words else ""


def icon_names(wanted):
    """Maps each wanted program to the Icon value of its desktop entry; an
    entry named after the program wins over one that only runs it."""
    found = {}
    for base in DATA:
        d = os.path.join(base, "applications")
        try:
            names = sorted(os.listdir(d))
        except OSError:
            continue
        for n in names:
            if not n.endswith(".desktop"):
                continue
            keys = entry(os.path.join(d, n))
            icon = keys.get("Icon", "")
            if not icon or keys.get("Type", "Application") != "Application":
                continue
            stem = n[: -len(".desktop")]
            prog = program(keys.get("Exec", ""))
            for w in wanted:
                named = stem == w or stem.endswith("_" + w) or stem.endswith("." + w)
                if (named or prog == w) and (w not in found or (named and not found[w][1])):
                    found[w] = (icon, named)
    return {w: v[0] for w, v in found.items()}


def size_of(path):
    """How well a themed icon file fits a tile: scalable first, then the
    biggest bitmap up to 256 pixels."""
    if path.endswith(".svg"):
        return 10000
    best = 0
    for part in path.split(os.sep):
        m = re.match(r"^(\d+)(x\d+)?(@\d+)?$", part)
        if m:
            best = max(best, int(m.group(1)))
    return best if best <= 256 else 256 - best / 1000


def themed(names):
    """Maps icon names to their files in the icon themes, hicolor first,
    where programs put their own icons."""
    files = {}
    roots = [os.path.join(HOME, ".local/share/icons"), os.path.join(HOME, ".icons")]
    roots += [os.path.join(b, "icons") for b in DATA if b != "/var/lib/snapd/desktop"]
    for root in roots:
        try:
            themes = sorted(os.listdir(root), key=lambda t: (t != "hicolor", t))
        except OSError:
            continue
        for theme in themes:
            for dirpath, _, fs in os.walk(os.path.join(root, theme)):
                for f in fs:
                    stem, ext = os.path.splitext(f)
                    if stem in names and ext in (".png", ".svg"):
                        p = os.path.join(dirpath, f)
                        rank = (theme == "hicolor", size_of(p))
                        if stem not in files or rank > files[stem][0]:
                            files[stem] = (rank, p)
    for n in names:
        if n not in files:
            for ext in (".png", ".svg"):
                p = os.path.join("/usr/share/pixmaps", n + ext)
                if os.path.isfile(p):
                    files[n] = ((False, 0), p)
                    break
    return {n: v[1] for n, v in files.items()}


def main():
    wanted = sys.argv[1:]
    names = icon_names(wanted)
    paths = {w: n for w, n in names.items() if n.startswith("/")}
    files = themed({n for n in names.values() if not n.startswith("/")})
    for w, n in names.items():
        p = paths.get(w) or files.get(n)
        if not p or not p.endswith((".png", ".svg")):
            continue
        try:
            if os.path.getsize(p) > LIMIT:
                continue
            with open(p, "rb") as f:
                raw = f.read(LIMIT + 1)
        except OSError:
            continue
        mime = "image/svg+xml" if p.endswith(".svg") else "image/png"
        print(w, mime, base64.b64encode(raw).decode())


main()

#!/usr/bin/env bash
# package-linux.sh: build a deterministic .deb (ar + tar + xz) and a portable
# .tar.gz from the Linux pvm-desktop and pvm binaries.
# usage: script/desktop/package-linux.sh <desktop-bin> <pvm-cli-bin> <png-icon> <version> <out-prefix>
set -euo pipefail
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
ROOT=$(cd "$SCRIPT_DIR/../.." && pwd)

[ $# -eq 5 ] || { echo "usage: $0 <desktop-bin> <pvm-cli-bin> <png-icon> <version> <out-prefix>" >&2; exit 2; }
desktop_bin=$1
cli_bin=$2
icon=$3
tag=$4
prefix=$5

for f in "$desktop_bin" "$cli_bin" "$icon"; do
  [ -f "$f" ] || { echo "error: $f not found" >&2; exit 1; }
done
# v1.5.0-rc1 -> 1.5.0~rc1, so a prerelease sorts before the release in dpkg.
ver=${tag#v}
deb_ver=${ver/-/\~}
case "$deb_ver" in ''|*[!a-zA-Z0-9.+~:-]*) echo "error: invalid version $tag" >&2; exit 1 ;; esac

arch=$(python3 - "$desktop_bin" <<'PY'
import re, subprocess, sys
hdr = subprocess.run(["readelf", "-h", sys.argv[1]], capture_output=True, text=True, check=True).stdout
m = re.search(r"Machine:\s+(.+)", hdr)
machine = m.group(1).strip() if m else ""
arch = {"Advanced Micro Devices X86-64": "amd64", "AArch64": "arm64"}.get(machine)
if not arch:
    sys.exit(f"error: unsupported ELF machine {machine!r}")
print(arch)
PY
)

# Declare the newest GLIBC_ symbol version the binary links against, so dpkg
# refuses hosts whose libc is older than the build host's.
glibc=$(python3 - "$desktop_bin" <<'PY'
import re, subprocess, sys
text = ""
for cmd in (["objdump", "-T", sys.argv[1]], ["readelf", "-V", sys.argv[1]]):
    try:
        text += subprocess.run(cmd, capture_output=True, text=True, check=False).stdout
    except OSError:
        pass
best = None
for m in re.finditer(r"GLIBC_(\d+)\.(\d+)(?:\.(\d+))?", text):
    ver = (int(m.group(1)), int(m.group(2)), int(m.group(3) or 0))
    if best is None or ver > best:
        best = ver
if not best:
    sys.exit("error: no GLIBC_ version references found in " + sys.argv[1])
parts = [str(best[0]), str(best[1])] + ([str(best[2])] if best[2] else [])
print(".".join(parts))
PY
)
depends="libc6 (>= $glibc), libgtk-3-0, libwebkit2gtk-4.1-0 | libwebkit2gtk-4.0-8"

mkdir -p "$(dirname "$prefix")"
deb=$(cd "$(dirname "$prefix")" && pwd)/$(basename "$prefix").deb
tarball=$(cd "$(dirname "$prefix")" && pwd)/$(basename "$prefix").tar.gz

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
chmod 0755 "$work"
epoch=${SOURCE_DATE_EPOCH:-0}

data="$work/data"
control="$work/control"
install -d -m 0755 \
  "$data/usr/bin" \
  "$data/usr/share/applications" \
  "$data/usr/share/icons/hicolor/256x256/apps" \
  "$data/usr/share/doc/pvm-desktop" \
  "$control"
install -m 0755 "$desktop_bin" "$data/usr/bin/pvm-desktop"
install -m 0755 "$cli_bin" "$data/usr/bin/pvm"
install -m 0644 "$SCRIPT_DIR/pvm-desktop.desktop" "$data/usr/share/applications/com.huangzheng2016.pvm.desktop.desktop"
install -m 0644 "$icon" "$data/usr/share/icons/hicolor/256x256/apps/pvm-desktop.png"
install -m 0644 "$ROOT/LICENSE" "$data/usr/share/doc/pvm-desktop/copyright"

installed_kb=$(python3 - "$data" <<'PY'
import os, sys
total = 0
for root, _, files in os.walk(sys.argv[1]):
    for name in files:
        total += (os.path.getsize(os.path.join(root, name)) + 1023) // 1024
print(total)
PY
)

cat > "$control/control" <<EOF
Package: pvm-desktop
Version: $deb_ver
Section: devel
Priority: optional
Architecture: $arch
Maintainer: pvm maintainers <noreply@example.com>
Homepage: https://github.com/huangzheng2016/pvm
Installed-Size: $installed_kb
Depends: $depends
Description: Personal Virtual Machine (PVM) desktop app and CLI
 Run Linux apps and AI agents in isolated QEMU VMs as native desktop
 windows, with fail-closed WireGuard/WARP exit routing. Bundles PVM Desktop
 and the pvm command line.
EOF
chmod 0644 "$control/control"

printf '2.0\n' > "$work/debian-binary"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" --format=gnu \
  -cf "$work/control.tar" -C "$control" control
gzip -n -9 -f "$work/control.tar"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" --format=gnu \
  -cf "$work/data.tar" -C "$data" usr
xz --format=xz --check=crc64 -9e --threads=1 -f "$work/data.tar"
rm -f "$deb"
(cd "$work" && ar rD "$deb" debian-binary control.tar.gz data.tar.xz)
chmod 0644 "$deb"

tgz="$work/tgz"
install -d -m 0755 "$tgz"
install -m 0755 "$desktop_bin" "$tgz/pvm-desktop"
install -m 0755 "$cli_bin" "$tgz/pvm"
install -m 0644 "$SCRIPT_DIR/pvm-desktop.desktop" "$tgz/com.huangzheng2016.pvm.desktop.desktop"
install -m 0644 "$icon" "$tgz/pvm-desktop.png"
cat > "$tgz/INSTALL.txt" <<'EOF'
PVM Desktop for Linux

Requires GTK 3 and WebKitGTK 4.1 (or 4.0). On Debian/Ubuntu:
  sudo apt install libgtk-3-0 libwebkit2gtk-4.1-0

Install for the current user:
  install -Dm755 pvm-desktop ~/.local/bin/pvm-desktop
  install -Dm755 pvm ~/.local/bin/pvm
  install -Dm644 com.huangzheng2016.pvm.desktop.desktop ~/.local/share/applications/com.huangzheng2016.pvm.desktop.desktop
  install -Dm644 pvm-desktop.png ~/.local/share/icons/hicolor/256x256/apps/pvm-desktop.png

Or run ./pvm-desktop directly from this folder.
EOF
chmod 0644 "$tgz/INSTALL.txt"
tar --sort=name --owner=0 --group=0 --numeric-owner --mtime="@$epoch" --format=gnu \
  -cf "$work/portable.tar" -C "$tgz" \
  pvm-desktop pvm com.huangzheng2016.pvm.desktop.desktop pvm-desktop.png INSTALL.txt
gzip -n -9 -c "$work/portable.tar" > "$tarball"
chmod 0644 "$tarball"

echo "built $deb (glibc >= $glibc, $arch)"
echo "built $tarball"

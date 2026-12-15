#!/usr/bin/env bash
# svg-to-png.sh: render an SVG icon to a square PNG with the first available
# headless renderer: rsvg-convert (librsvg2-bin), Inkscape, ImageMagick,
# qlmanage (macOS) or ffmpeg.
# usage: script/desktop/svg-to-png.sh <in.svg> <out.png> <pixels>
set -euo pipefail

[ $# -eq 3 ] || { echo "usage: $0 <in.svg> <out.png> <pixels>" >&2; exit 2; }
svg=$1
out=$2
size=$3
[ -f "$svg" ] || { echo "error: $svg not found" >&2; exit 1; }
case "$size" in ''|*[!0-9]*) echo "error: invalid icon size $size" >&2; exit 1 ;; esac
mkdir -p "$(dirname "$out")"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

if command -v rsvg-convert >/dev/null 2>&1; then
  rsvg-convert -w "$size" -h "$size" -o "$work/icon.png" "$svg"
elif command -v inkscape >/dev/null 2>&1; then
  inkscape "$svg" --export-type=png --export-filename="$work/icon.png" -w "$size" -h "$size" >/dev/null 2>&1
elif command -v magick >/dev/null 2>&1; then
  magick -background none -density 384 "$svg" -resize "${size}x${size}" "$work/icon.png"
elif command -v convert >/dev/null 2>&1; then
  convert -background none -density 384 "$svg" -resize "${size}x${size}" "$work/icon.png"
elif command -v qlmanage >/dev/null 2>&1; then
  cp "$svg" "$work/icon.svg"
  qlmanage -t -s "$size" -o "$work" "$work/icon.svg" >/dev/null 2>&1
  [ -f "$work/icon.svg.png" ] && mv "$work/icon.svg.png" "$work/icon.png"
elif command -v ffmpeg >/dev/null 2>&1; then
  ffmpeg -loglevel error -y -i "$svg" -vf "scale=${size}:${size}" "$work/icon.png"
else
  echo "error: no SVG renderer found; install librsvg2-bin (rsvg-convert) or ImageMagick" >&2
  exit 1
fi

python3 - "$work/icon.png" "$size" <<'PY'
import struct, sys
path, want = sys.argv[1], int(sys.argv[2])
try:
    with open(path, "rb") as f:
        head = f.read(24)
except OSError as e:
    sys.exit(f"error: renderer left no PNG: {e}")
if len(head) < 24 or head[:8] != b"\x89PNG\r\n\x1a\n" or head[12:16] != b"IHDR":
    sys.exit("error: renderer did not produce a PNG")
w, h = struct.unpack(">II", head[16:24])
if w != want or h != want:
    sys.exit(f"error: rendered PNG is {w}x{h}, want {want}x{want}")
PY
mv "$work/icon.png" "$out"

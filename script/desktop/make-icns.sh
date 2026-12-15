#!/usr/bin/env bash
# make-icns.sh: build a macOS .icns from an SVG icon using iconutil.
# usage: script/desktop/make-icns.sh <in.svg> <out.icns>
set -euo pipefail

[ $# -eq 2 ] || { echo "usage: $0 <in.svg> <out.icns>" >&2; exit 2; }
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
svg=$1
out=$2
[ -f "$svg" ] || { echo "error: $svg not found" >&2; exit 1; }
mkdir -p "$(dirname "$out")"

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
iconset="$work/icon.iconset"
mkdir -p "$iconset"

for spec in 16:16 32:16 32:32 64:32 128:128 256:128 256:256 512:256 512:512 1024:512; do
  px=${spec%%:*}
  base=${spec##*:}
  name="icon_${base}x${base}.png"
  [ "$px" -eq "$base" ] || name="icon_${base}x${base}@2x.png"
  "$SCRIPT_DIR/svg-to-png.sh" "$svg" "$iconset/$name" "$px"
done

iconutil -c icns "$iconset" -o "$out"

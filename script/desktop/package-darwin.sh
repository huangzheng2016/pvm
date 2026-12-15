#!/usr/bin/env bash
# package-darwin.sh: bundle PVM Desktop.app and the matching pvm CLI into a
# compressed read-only DMG with an /Applications drop link.
# usage: script/desktop/package-darwin.sh <app-path> <pvm-cli-path> <out.dmg>
set -euo pipefail

[ $# -eq 3 ] || { echo "usage: $0 <app-path> <pvm-cli-path> <out.dmg>" >&2; exit 2; }
[ "$(uname -s)" = "Darwin" ] || { echo "error: DMG packaging needs macOS" >&2; exit 1; }
app=$1
cli=$2
out=$3
identity="${PVM_CODESIGN_IDENTITY:--}"

[ -d "$app" ] || { echo "error: $app not found" >&2; exit 1; }
[ -f "$cli" ] || { echo "error: $cli not found" >&2; exit 1; }
app=$(cd "$app" && pwd)
cli=$(cd "$(dirname "$cli")" && pwd)/$(basename "$cli")
mkdir -p "$(dirname "$out")"
out=$(cd "$(dirname "$out")" && pwd)/$(basename "$out")

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT
stage="$work/dmg"
mkdir -p "$stage"

bundle="$stage/PVM Desktop.app"
ditto "$app" "$bundle"
chmod 0755 "$bundle/Contents/MacOS/pvm-desktop"

app_ver=$(plutil -extract CFBundleShortVersionString raw "$bundle/Contents/Info.plist")
cli_ver=$("$cli" version)
if [ "$cli_ver" != "$app_ver" ] && [ "$cli_ver" != "v$app_ver" ]; then
  echo "error: pvm CLI is $cli_ver but PVM Desktop.app is $app_ver" >&2
  exit 1
fi

install -m 0755 "$cli" "$bundle/Contents/MacOS/pvm"
codesign --force -s "$identity" "$bundle/Contents/MacOS/pvm" >/dev/null
codesign --force --deep -s "$identity" "$bundle" >/dev/null
codesign --verify --deep --strict "$bundle"

ln -s /Applications "$stage/Applications"

# Hosted macOS runners transiently report "Resource busy" from hdiutil.
log="$work/hdiutil.log"
rm -f "$out"
ok=""
for attempt in 1 2 3; do
  if hdiutil create -volname "PVM Desktop" -srcfolder "$stage" -ov -format ULMO "$out" >"$log" 2>&1; then
    cat "$log"
    ok=1
    break
  fi
  cat "$log" >&2
  if ! grep -q "Resource busy" "$log"; then
    echo "error: hdiutil create failed" >&2
    exit 1
  fi
  rm -f "$out"
  echo "hdiutil: resource busy (attempt $attempt/3); retrying" >&2
  sleep $((attempt * 3))
done
[ -n "$ok" ] || { echo "error: hdiutil create failed after 3 attempts" >&2; exit 1; }

hdiutil verify "$out"
echo "built $out"

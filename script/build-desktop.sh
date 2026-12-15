#!/usr/bin/env bash
# build-desktop.sh: build PVM Desktop for macOS (.app), Linux (binary + icon)
# or Windows (pvm-desktop.exe). The frontend builds first (unless
# PVM_DESKTOP_SKIP_FRONTEND=1), then the Go program that embeds it.
#
# usage: script/build-desktop.sh [darwin|linux|windows]
#
# Environment:
#   PVM_DESKTOP_TARGET         darwin | linux | windows (default: host OS)
#   PVM_OUT_DIR                output directory (default: dist/desktop)
#   PVM_VERSION                version stamp (default: VERSION)
#   PVM_DESKTOP_SKIP_FRONTEND  1 reuses cmd/pvm-desktop/frontend/dist
#   PVM_BUNDLE_CLI             optional pvm CLI binary to place in the .app
#   PVM_CODESIGN_IDENTITY      macOS signing identity (default: - ad-hoc)
set -euo pipefail
SCRIPT_DIR=$(cd "$(dirname "$0")" && pwd)
cd "$SCRIPT_DIR/.."
PVM_VERSION=$(printf %s "${PVM_VERSION:-$(cat VERSION)}" | tr -d '\r\n')
PVM_WINRES_VERSION=v0.3.3
app=cmd/pvm-desktop

target=${1:-${PVM_DESKTOP_TARGET:-}}
if [ -z "$target" ]; then
  case "$(uname -s)" in
    Darwin) target=darwin ;;
    Linux) target=linux ;;
    MINGW*|MSYS*|CYGWIN*) target=windows ;;
    *) echo "error: unsupported host $(uname -s); set PVM_DESKTOP_TARGET=darwin|linux|windows" >&2; exit 1 ;;
  esac
fi
case "$target" in
  darwin|linux|windows) ;;
  *) echo "error: invalid target $target (want darwin, linux or windows)" >&2; exit 2 ;;
esac

mkdir -p "${PVM_OUT_DIR:-dist/desktop}"
OUT=$(cd "${PVM_OUT_DIR:-dist/desktop}" && pwd)

if [ "${PVM_DESKTOP_SKIP_FRONTEND:-0}" != "1" ]; then
  echo "== frontend"
  (
    cd "$app/frontend"
    sum=$(cksum < package-lock.json)
    stamp=node_modules/.pvm-lock-cksum
    if [ -d node_modules ] && [ -f "$stamp" ] && [ "$(cat "$stamp")" = "$sum" ]; then
      echo "node_modules matches package-lock.json; skipping npm ci"
    else
      npm ci --prefer-offline --no-audit --no-fund
      printf '%s\n' "$sum" > "$stamp"
    fi
    npm run build
  )
fi
[ -f "$app/frontend/dist/index.html" ] || {
  echo "error: $app/frontend/dist/index.html is missing (build without PVM_DESKTOP_SKIP_FRONTEND=1)" >&2
  exit 1
}
asset=$(find "$app/frontend/dist/assets" -type f -name 'index-*.js' 2>/dev/null | LC_ALL=C sort | head -n 1)
[ -n "$asset" ] || asset=$(find "$app/frontend/dist" -type f ! -name index.html | LC_ALL=C sort | head -n 1)
[ -n "$asset" ] || { echo "error: the frontend build left no assets in $app/frontend/dist" >&2; exit 1; }

# Without the production tag the build also succeeds, as a program with no
# frontend inside.
check_embedded() {
  local bin=$1
  if ! LC_ALL=C grep -aqF "frontend/dist/index.html" "$bin" || ! LC_ALL=C grep -aqF "$(basename "$asset")" "$bin"; then
    echo "error: $bin does not embed the frontend (index.html, $(basename "$asset"))" >&2
    exit 1
  fi
}

build_windows() {
  echo "== pvm-desktop.exe (windows/amd64)"
  # A plain go build skips the resource step of the wails CLI. Without the
  # manifest Windows treats the app as DPI-unaware and scales it as a bitmap.
  # Wails sets the window icon from icon resource 3, so winres.json gives the
  # icon that ID; Explorer and the shortcuts show the same icon.
  local syso="$app/rsrc_windows_amd64.syso"
  trap 'rm -f cmd/pvm-desktop/rsrc_windows_amd64.syso' EXIT
  go run "github.com/tc-hib/go-winres@$PVM_WINRES_VERSION" make --in "$app/winres.json" --arch amd64 --out "$app/rsrc"
  # wv2runtime.browser: a missing WebView2 runtime opens Microsoft's download
  # page; the default would download and install it without asking.
  CGO_ENABLED=0 GOOS=windows GOARCH=amd64 go build -trimpath -buildvcs=false \
    -tags desktop,production,wv2runtime.browser \
    -ldflags "-s -w -buildid= -H windowsgui -X github.com/huangzheng2016/pvm/internal/buildinfo.Version=${PVM_VERSION}" \
    -o "$OUT/pvm-desktop.exe" ./cmd/pvm-desktop
  rm -f "$syso"
  trap - EXIT
  check_embedded "$OUT/pvm-desktop.exe"
  if ! LC_ALL=C grep -aqF dpiAwareness "$OUT/pvm-desktop.exe"; then
    echo "error: pvm-desktop.exe has no application manifest" >&2
    exit 1
  fi
  echo "built $OUT/pvm-desktop.exe ($PVM_VERSION)"
}

build_darwin() {
  [ "$(uname -s)" = "Darwin" ] || { echo "error: darwin desktop builds need macOS (cgo, iconutil, codesign)" >&2; exit 1; }
  local bundle="$OUT/PVM Desktop.app"
  local identity="${PVM_CODESIGN_IDENTITY:--}"
  local ver="${PVM_VERSION#v}"
  rm -rf "$bundle"
  mkdir -p "$bundle/Contents/MacOS" "$bundle/Contents/Resources"

  echo "== PVM Desktop.app (darwin/arm64)"
  # Wails v2's file dialog uses UTType without listing the framework in its
  # cgo LDFLAGS; recent macOS SDKs no longer link it transitively.
  CGO_ENABLED=1 GOOS=darwin GOARCH=arm64 MACOSX_DEPLOYMENT_TARGET=12.0 \
    CGO_CFLAGS="${CGO_CFLAGS:-} -mmacosx-version-min=12.0" \
    CGO_LDFLAGS="${CGO_LDFLAGS:-} -mmacosx-version-min=12.0 -framework UniformTypeIdentifiers" \
    go build -trimpath -buildvcs=false \
    -tags desktop,production \
    -ldflags "-s -w -X github.com/huangzheng2016/pvm/internal/buildinfo.Version=${PVM_VERSION}" \
    -o "$bundle/Contents/MacOS/pvm-desktop" ./cmd/pvm-desktop
  check_embedded "$bundle/Contents/MacOS/pvm-desktop"

  sed -e "s|@VERSION@|$ver|g" -e "s|&|\&amp;|g" script/desktop/Info.plist.in > "$bundle/Contents/Info.plist"
  plutil -lint "$bundle/Contents/Info.plist"
  "$SCRIPT_DIR/desktop/make-icns.sh" "$app/appicon.svg" "$bundle/Contents/Resources/icon.icns"

  if [ -n "${PVM_BUNDLE_CLI:-}" ]; then
    [ -f "$PVM_BUNDLE_CLI" ] || { echo "error: PVM_BUNDLE_CLI=$PVM_BUNDLE_CLI not found" >&2; exit 1; }
    install -m 0755 "$PVM_BUNDLE_CLI" "$bundle/Contents/MacOS/pvm"
    codesign --force -s "$identity" "$bundle/Contents/MacOS/pvm" >/dev/null
  fi
  codesign --force --deep -s "$identity" "$bundle" >/dev/null
  codesign --verify --deep --strict "$bundle"
  echo "built $bundle ($PVM_VERSION)"
}

build_linux() {
  [ "$(uname -s)" = "Linux" ] || { echo "error: linux desktop builds need Linux (cgo and WebKitGTK)" >&2; exit 1; }
  command -v pkg-config >/dev/null 2>&1 || { echo "error: pkg-config is required (install build-essential pkg-config libgtk-3-dev libwebkit2gtk-4.1-dev)" >&2; exit 1; }
  command -v cc >/dev/null 2>&1 || { echo "error: a C compiler is required for cgo (install build-essential)" >&2; exit 1; }
  local goarch="${PVM_DESKTOP_GOARCH:-}"
  if [ -z "$goarch" ]; then
    case "$(uname -m)" in
      x86_64) goarch=amd64 ;;
      aarch64|arm64) goarch=arm64 ;;
      *) echo "error: unsupported Linux architecture $(uname -m)" >&2; exit 1 ;;
    esac
  fi
  local webkit_tag=""
  if pkg-config --exists webkit2gtk-4.1; then
    webkit_tag="webkit2_41"
  elif ! pkg-config --exists webkit2gtk-4.0; then
    echo "error: WebKitGTK development files not found; install libgtk-3-dev and libwebkit2gtk-4.1-dev (or libwebkit2gtk-4.0-dev)" >&2
    exit 1
  fi
  local tags="desktop,production${webkit_tag:+,$webkit_tag}"
  echo "== pvm-desktop (linux/$goarch, tags $tags)"
  CGO_ENABLED=1 GOOS=linux GOARCH="$goarch" go build -trimpath -buildvcs=false \
    -tags "$tags" \
    -ldflags "-s -w -X github.com/huangzheng2016/pvm/internal/buildinfo.Version=${PVM_VERSION}" \
    -o "$OUT/pvm-desktop" ./cmd/pvm-desktop
  check_embedded "$OUT/pvm-desktop"
  "$SCRIPT_DIR/desktop/svg-to-png.sh" "$app/appicon.svg" "$OUT/pvm-desktop.png" 256
  echo "built $OUT/pvm-desktop ($PVM_VERSION)"
}

case "$target" in
  windows) build_windows ;;
  darwin) build_darwin ;;
  linux) build_linux ;;
esac

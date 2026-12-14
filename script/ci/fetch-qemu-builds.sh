#!/usr/bin/env bash
# Checks every pvm-qemu build pinned in internal/qemu/pvmqemu.json against
# its GitHub release: the build-provenance attestation of pvm-qemu's
# release workflow for that tag, the size, the archive digest, the digest
# of the tree's SHA256SUMS and the digest of the emulator.
# Needs gh (authenticated), python3, tar and sha256sum.
set -euo pipefail

root=$(cd "$(dirname "$0")/../.." && pwd)
pins="$root/internal/qemu/pvmqemu.json"
[ $# -eq 0 ] || { echo "usage: $0" >&2; exit 2; }

work=$(mktemp -d)
trap 'rm -rf "$work"' EXIT

# repo, workflow, then one line per pin: tag host asset sha256 size tree system
python3 - "$pins" > "$work/pins.txt" <<'PY'
import json, sys
p = json.load(open(sys.argv[1]))
print(p["repo"])
print(p["workflow"])
for tag, b in sorted(p["builds"].items()):
    for host, h in sorted(b["hosts"].items()):
        print(tag, host, h["asset"], h["sha256"], h["size"], h["tree_sha256"], h["system_sha256"])
PY
# A Windows python3 ends lines with CR.
tr -d '\r' < "$work/pins.txt" > "$work/pins.lf" && mv "$work/pins.lf" "$work/pins.txt"
repo=$(sed -n 1p "$work/pins.txt")
workflow=$(sed -n 2p "$work/pins.txt")

attest() { # file tag
  gh attestation verify "$1" --repo "$repo" --signer-workflow "$workflow" \
    --source-ref "refs/tags/$2" --deny-self-hosted-runners --hostname github.com >/dev/null
}

fetch() { # tag asset dir
  gh release download "$1" --repo "$repo" --pattern "$2" --dir "$3" --clobber
  attest "$3/$2" "$1"
}

sha() { sha256sum "$1" | cut -d' ' -f1; }

arch_of() {
  case "$1" in
    *-arm64) echo aarch64 ;;
    *-amd64) echo x86_64 ;;
  esac
}

checked=0
while read -r tag host asset want_sha want_size want_tree want_sys; do
  dir="$work/$tag/$host"
  mkdir -p "$dir/tree"
  fetch "$tag" "$asset" "$dir"
  file="$dir/$asset"
  size=$(wc -c < "$file" | tr -d ' ')
  [ "$size" = "$want_size" ] || { echo "$asset: size $size, pinned $want_size" >&2; exit 1; }
  [ "$(sha "$file")" = "$want_sha" ] || { echo "$asset: sha256 differs from the pin" >&2; exit 1; }
  tar -xzf "$file" -C "$dir/tree"
  arch=$(arch_of "$host")
  [ "$(ls "$dir/tree")" = "$arch" ] || { echo "$asset does not hold exactly $arch/" >&2; exit 1; }
  tree="$dir/tree/$arch"
  [ "$(sha "$tree/SHA256SUMS")" = "$want_tree" ] || { echo "$asset: SHA256SUMS differs from the pin" >&2; exit 1; }
  (cd "$tree" && sha256sum --quiet -c SHA256SUMS) || { echo "$asset: files differ from SHA256SUMS" >&2; exit 1; }
  [ "$(tr -d '\r\n' < "$tree/VERSION")" = "$tag" ] || { echo "$asset: VERSION is not $tag" >&2; exit 1; }
  sys=$(python3 -c 'import json,sys; print(json.load(open(sys.argv[1]))["system_exec"])' "$tree/pvm-qemu.json")
  [ "$(sha "$tree/$sys")" = "$want_sys" ] || { echo "$asset: the emulator differs from the pin" >&2; exit 1; }
  echo "ok: $tag $host"
  checked=$((checked + 1))
done < <(tail -n +3 "$work/pins.txt")

echo "checked $checked pinned archive(s)"

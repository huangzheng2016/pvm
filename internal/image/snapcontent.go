package image

// SnapContentFunc defines the bash function snap_content, run as root:
// `snap_content <snap>` installs the default providers of the snap's
// content plugs that are missing, connects each content plug still
// unconnected to its provider, and fails naming the plugs that stay
// unconnected. snapd installs the providers along with the snap, but
// one whose download failed is neither retried nor reported, and a snap
// missing one may exit at once without a word: Firefox exits with status
// 3 without the gnome-core26 or mesa-2604 behind its gnome-core26 and
// gpu-2604 plugs. The bake and `pvm app install` both run it.
const SnapContentFunc = `snap_content() {
  local snap=$1 pairs prov plug
  pairs=$(python3 -c '
import sys, yaml
d = yaml.safe_load(open(sys.argv[1])) or {}
for name, p in (d.get("plugs") or {}).items():
    if isinstance(p, dict) and p.get("interface") == "content" and p.get("default-provider"):
        print(name, str(p["default-provider"]).split(":")[0])
' "/snap/$snap/current/meta/snap.yaml")
  for prov in $(printf '%s\n' "$pairs" | awk 'NF {print $2}' | sort -u); do
    snap list "$prov" >/dev/null 2>&1 || snap install "$prov"
  done
  for plug in $(snap_content_unconnected "$snap"); do
    prov=$(printf '%s\n' "$pairs" | awk -v p="${plug#*:}" '$1 == p {print $2}')
    if [ -z "$prov" ]; then
      echo "$plug is not connected and names no provider" >&2
      return 1
    fi
    snap connect "$plug" "$prov"
    echo "connected $plug to $prov"
  done
  plug=$(snap_content_unconnected "$snap")
  if [ -n "$plug" ]; then
    echo "$snap still has unconnected content plugs:" $plug >&2
    return 1
  fi
}
snap_content_unconnected() {
  snap connections "$1" | awk -v s="$1:" '$1 ~ /^content/ && index($2, s) == 1 && $3 == "-" {print $2}'
}
`

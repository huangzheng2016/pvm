package image

import (
	"fmt"
	"strconv"
	"strings"

	"github.com/huangzheng2016/pvm/internal/vm"
)

var GoldenPackages = []string{
	"docker.io", "qemu-guest-agent",
	"build-essential", "git", "curl", "jq", "python3-pip",
	"htop", "vim", "unzip", "ca-certificates",
	"fonts-noto-cjk", "fonts-noto-core", "fonts-noto-color-emoji",
	"sshfs", "gedit", "xdg-utils",
}

// Firefox is each distribution's own: the snap on Ubuntu, firefox-esr on
// Debian. Mozilla's deb, pinned over Ubuntu's, did not stay:
// unattended-upgrades, which looks only at Ubuntu's archives, put back
// Ubuntu's package, which installs the snap, and the next apt upgrade went
// back to Mozilla's.

// DesktopPackages omits a display manager; VNC sessions start per user on demand.
var DesktopPackages = []string{
	"xfwm4", "xfce4-panel", "xfdesktop4", "xfce4-session", "xfce4-settings",
	"xfconf", "thunar", "xfce4-terminal", "dbus-x11", "xterm",
	"tigervnc-standalone-server", "novnc", "websockify", "x11-xserver-utils", "ibus-libpinyin",
}

// The provision script deletes buildUser before returning, so subsequent
// shutdown must use QMP rather than SSH.
// goldenInstallArgs are the apt-get install arguments of the bake.
// lightdm/xserver-xorg come in via Recommends (xfce4-session -> light-locker
// -> lightdm -> xserver-xorg) but VMs have no GPU: lightdm fails to start a
// local Xorg and restart-loops. The TigerVNC stack needs neither; block them.
func goldenInstallArgs(distro string) string {
	return strings.Join(goldenPackages(distro), " ") + " " + strings.Join(DesktopPackages, " ") +
		" lightdm- light-locker- xfce4-screensaver- xserver-xorg- xserver-xorg-core-"
}

// goldenPackages are the packages the bake installs with apt, besides the
// desktop and Xpra. Ubuntu's firefox package installs the snap.
func goldenPackages(distro string) []string {
	firefox := "firefox"
	if distro == "debian" {
		firefox = "firefox-esr"
	}
	return append(append([]string{}, GoldenPackages...), firefox)
}

// prefetchDownloads is how many packages download at once. apt itself
// fetches from one mirror over a single connection, which leaves slow or
// distant links mostly idle.
const prefetchDownloads = 8

// prefetchScript defines pvm_prefetch, which puts the debs that the upgrade
// and the install need into apt's cache before apt runs. Each file is
// checked against the hash from the signed index before it enters the
// cache. A file that fails to download is left to apt, which fetches it
// the normal way, so a prefetch failure only costs time.
func prefetchScript(distro string) string {
	return `pvm_fetch_one() {
  local dest=/var/cache/apt/archives sum tmp
  case "$3" in
    SHA512) sum=sha512sum ;;
    SHA256) sum=sha256sum ;;
    *) echo "$2" >> "$pvm_prefetch_failed"; return 0 ;;
  esac
  [ -e "$dest/$2" ] && return 0
  tmp="$dest/partial/$2.pvm-prefetch"
  # a stalled transfer must fail over to apt rather than block xargs
  if curl -fsSL --retry 3 --connect-timeout 20 --speed-limit 1024 --speed-time 60 -o "$tmp" "$1" && echo "$4  $tmp" | "$sum" -c --status; then
    mv -f "$tmp" "$dest/$2"
    echo "[pvm:prefetch-done] ${5:-0}"
  else
    rm -f "$tmp"
    echo "$2" >> "$pvm_prefetch_failed"
  fi
}
pvm_prefetch() {
  local list
  list=$(mktemp)
  pvm_prefetch_failed=$(mktemp)
  export pvm_prefetch_failed
  export -f pvm_fetch_one
  # --print-uris lines: 'URL' FILE SIZE HASHTYPE:HASH. A resolver error
  # here only skips the prefetch; the real apt-get run reports it.
  if ! { apt-get -qq -y --print-uris upgrade && apt-get -qq -y --print-uris install ` + goldenInstallArgs(distro) + `; } > "$list.uris"; then
    echo "[provision] could not list package downloads; apt downloads them itself" >&2
  fi
  sed -n "s/^'\([^']*\)' \([^ ]*\) \([0-9]*\) \([A-Za-z0-9]*\):\([0-9a-fA-F]*\)$/\1 \2 \4 \5 \3/p" "$list.uris" | sort -u -k2,2 > "$list"
  # apt 3 lists only MD5, too weak to trust a download by: take each file's
  # SHA256 from the signed index instead, by the name apt gives the file
  # (package_version_arch.deb, with the epoch's colon as %3a)
  awk '{split($2, f, "_"); v = f[2]; gsub(/%3a/, ":", v); print f[1] "=" v}' "$list" | sort -u |
    xargs -r apt-cache show --no-all-versions 2>/dev/null |
    awk '/^Package: /{p = $2} /^Architecture: /{a = $2} /^Version: /{v = $2; gsub(/:/, "%3a", v)} /^SHA256: /{print p "_" v "_" a ".deb", $2}' > "$list.sha256"
  awk 'FILENAME == ARGV[1] {s[$1] = $2; next} $3 != "SHA256" && $3 != "SHA512" && ($2 in s) {$3 = "SHA256"; $4 = s[$2]} {print}' "$list.sha256" "$list" > "$list.new" && mv -f "$list.new" "$list"
  local total_pkgs total_bytes cached_pkgs=0 cached_bytes=0
  total_pkgs=$(wc -l < "$list")
  total_bytes=$(awk '{s+=$5} END {printf "%.0f", s+0}' "$list")
  while read -r _ f _ _ sz; do
    if [ -e "/var/cache/apt/archives/$f" ]; then
      cached_pkgs=$((cached_pkgs + 1))
      cached_bytes=$((cached_bytes + ${sz:-0}))
    fi
  done < "$list"
  echo "[pvm:prefetch-plan] $total_pkgs $total_bytes $cached_pkgs $cached_bytes"
  echo "[provision] $total_pkgs packages, $(awk '{s+=$5} END {printf "%.0f", s/1048576}' "$list") MiB"
  cut -d' ' -f1-5 "$list" | xargs -r -n 5 -P ` + strconv.Itoa(prefetchDownloads) + ` bash -c 'pvm_fetch_one "$@"' _
  if [ -s "$pvm_prefetch_failed" ]; then
    echo "[provision] $(wc -l < "$pvm_prefetch_failed") packages were not prefetched; apt downloads them itself:" >&2
    sed 's/^/  /' "$pvm_prefetch_failed" >&2
  fi
  rm -f "$list" "$list.uris" "$list.sha256" "$pvm_prefetch_failed"
  unset pvm_prefetch_failed
}`
}

// firefoxSnapScript installs Ubuntu's Firefox snap before apt installs
// Ubuntu's firefox package, whose own snap install would otherwise run
// inside apt without the build proxy: snapd does not read the environment.
func firefoxSnapScript(distro string, proxy ProxyConfig) string {
	if distro != "ubuntu" {
		return ""
	}
	var b strings.Builder
	b.WriteString(`echo "[pvm:step] firefox_snap"
echo "[provision] installing the Firefox snap..."
apt-get -y install snapd
snap wait system seed.loaded
`)
	proxy.writeSnapProxy(&b)
	b.WriteString(`pvm_snap_watch_pid=
pvm_stop_snap_watch() {
  if [ -n "${pvm_snap_watch_pid:-}" ]; then
    kill "$pvm_snap_watch_pid" 2>/dev/null || true
    wait "$pvm_snap_watch_pid" 2>/dev/null || true
    pvm_snap_watch_pid=
  fi
}
trap pvm_stop_snap_watch EXIT
(
  while sleep 1; do
    curl --unix-socket /run/snapd.socket -fsS 'http://snapd/v2/changes?select=in-progress' 2>/dev/null | python3 -c '
import json, sys
try:
    d = json.load(sys.stdin)
except Exception:
    sys.exit(0)
done = total = 0
summary = ""
for ch in d.get("result") or []:
    for t in ch.get("tasks") or []:
        p = t.get("progress") or {}
        if t.get("kind") == "download-snap":
            td, tt = int(p.get("done") or 0), int(p.get("total") or 0)
            if tt > 1:
                done += td
                total += tt
                if t.get("status") == "Doing" and not summary:
                    summary = t.get("summary") or ""
        elif t.get("status") == "Doing" and not summary:
            summary = t.get("summary") or ""
if total > 0:
    print(f"[pvm:snap] {done} {total} {summary}", flush=True)
elif summary:
    print(f"[pvm:snap] 0 0 {summary}", flush=True)
' 2>/dev/null || true
  done
) &
pvm_snap_watch_pid=$!
`)
	b.WriteString("snap install firefox\n")
	b.WriteString(SnapContentFunc + "snap_content firefox\n")
	b.WriteString("snap connect firefox:u2f-devices || true\n")
	b.WriteString("pvm_stop_snap_watch\ntrap - EXIT\n")
	return b.String()
}

// snapGuardProvision installs SnapGuardScript where snapd comes with the
// image: Ubuntu, for its Firefox.
func snapGuardProvision(distro string) string {
	if distro != "ubuntu" {
		return ""
	}
	return `# a snap app started in the desktop says why it cannot start there
bash <<'PVM_SNAP_GUARD'
` + SnapGuardScript + `PVM_SNAP_GUARD
`
}

func renderProvision(distro, buildUser string, proxy ProxyConfig) (string, error) {
	switch distro {
	case "ubuntu", "debian":
	default:
		return "", fmt.Errorf("no provisioner for distro %q", distro)
	}
	if buildUser == "" || buildUser == "root" {
		return "", fmt.Errorf("invalid build user %q", buildUser)
	}
	if err := vm.ValidateSpec(&vm.Spec{User: buildUser}, nil); err != nil {
		return "", err
	}
	if err := proxy.validate(); err != nil {
		return "", err
	}
	var b strings.Builder
	b.WriteString(`#!/bin/bash
set -euo pipefail
export DEBIAN_FRONTEND=noninteractive

# wait for the base image's own cloud-init/apt to settle
if command -v cloud-init >/dev/null; then cloud-init status --wait; fi
for i in $(seq 1 300); do
  fuser /var/lib/dpkg/lock-frontend >/dev/null 2>&1 || break
  sleep 2
done
if fuser /var/lib/dpkg/lock-frontend >/dev/null 2>&1; then
  echo "dpkg lock still held after 10min:" >&2
  fuser -v /var/lib/dpkg/lock-frontend >&2 || true
  exit 1
fi

` + func() string {
		var b strings.Builder
		proxy.writeProvisionEnv(&b)
		return b.String()
	}() + `
echo "[pvm:step] prefetch"
echo "[provision] adding the xpra APT repository..."
` + XpraRepoScript + `
echo "[provision] updating package lists..."
apt-get update
# e.g. debian forky has no tigervnc: fail before the long upgrade
apt-cache show tigervnc-standalone-server novnc websockify >/dev/null 2>&1 || { echo "desktop packages (tigervnc/novnc/websockify) unavailable on this release" >&2; exit 1; }
apt-cache show ` + strings.Join(XpraPackages, " ") + ` >/dev/null 2>&1 || { echo "xpra packages unavailable for this release from xpra.org" >&2; exit 1; }
` + prefetchScript(distro) + `
echo "[provision] downloading packages in parallel..."
pvm_prefetch
` + firefoxSnapScript(distro, proxy) + `echo "[pvm:step] apt"
pvm_apt_total=$({ apt-get -s upgrade; apt-get -s install ` + goldenInstallArgs(distro) + `; apt-get -s install --no-install-recommends ` + strings.Join(XpraPackages, " ") + `; } 2>/dev/null | awk '/^Conf / {seen[$2]=1} END {print length(seen)+0}')
echo "[pvm:apt-total] $pvm_apt_total"
echo "[provision] upgrading system packages (this may take 5-10 minutes)..."
apt-get -y upgrade
echo "[provision] installing docker, build tools, and desktop packages (this may take 10-15 minutes)..."
apt-get -y install ` + goldenInstallArgs(distro) + `
# without recommends: they pull in CUPS and a web client
apt-get -y install --no-install-recommends ` + strings.Join(XpraPackages, " ") + `
` + XpraMaskScript + `
echo "[pvm:step] config"
echo "[provision] configuring desktop environment..."
cat > /etc/environment.d/ibus.conf <<'EOF'
GTK_IM_MODULE=ibus
QT_IM_MODULE=ibus
XMODIFIERS=@im=ibus
EOF

mkdir -p /etc/skel/.config/autostart
cat > /etc/skel/.config/autostart/ibus.desktop <<'EOF'
` + IbusAutostart + `EOF

cat > /etc/skel/.config/autostart/xfce4-screensaver.desktop <<'EOF'
[Desktop Entry]
Type=Application
Name=Screensaver
Exec=xfce4-screensaver
Hidden=true
EOF

# gedit opens text files: the image has no other editor
cat > /etc/xdg/mimeapps.list <<'EOF'
[Default Applications]
text/plain=org.gnome.gedit.desktop
EOF
# the image has no mail client, so xfce4-settings' Mail Reader entry
# could only ask for one
if [ -f /usr/share/applications/xfce4-mail-reader.desktop ]; then
  install -d -m 0755 /usr/local/share/applications
  sed '/^\[Desktop Entry\]$/a NoDisplay=true' /usr/share/applications/xfce4-mail-reader.desktop > /usr/local/share/applications/xfce4-mail-reader.desktop
fi
` + snapGuardProvision(distro) + `
mkdir -p /etc/skel/.config/xfce4/xfconf/xfce-perchannel-xml
cat > /etc/skel/.config/xfce4/xfconf/xfce-perchannel-xml/xfce4-screensaver.xml <<'EOF'
<?xml version="1.1" encoding="UTF-8"?>
<channel name="xfce4-screensaver" version="1.0">
  <property name="general" type="empty">
    <property name="enabled" type="bool" value="false"/>
  </property>
</channel>
EOF

echo "[provision] starting docker service..."
systemctl enable docker
systemctl start docker
# wait for the daemon to come up
for i in $(seq 1 30); do docker info >/dev/null 2>&1 && break; sleep 2; done
docker info

# colord prompts for polkit auth ("create a color managed device") on every
# X session start; pvm users have no password, so the dialog is unanswerable.
cat > /etc/polkit-1/rules.d/49-pvm-colord.rules <<'EOF'
polkit.addRule(function(action, subject) {
    if (action.id.indexOf("org.freedesktop.color-manager.") === 0) {
        return polkit.Result.YES;
    }
});
EOF

echo "[provision] configuring sshd admission limits..."
install -d -m 0755 /etc/ssh/sshd_config.d
printf 'MaxStartups 64:30:128\n' > /etc/ssh/sshd_config.d/10-pvm-max-startups.conf
chmod 0644 /etc/ssh/sshd_config.d/10-pvm-max-startups.conf

install -d -m 0755 /etc/modules-load.d
printf 'uhid\n' > /etc/modules-load.d/pvm-uhid.conf
chmod 0644 /etc/modules-load.d/pvm-uhid.conf

echo "[provision] cleaning up and preparing image for cloning..."
# scrub machine-specific state so clones re-run cloud-init cleanly
apt-get clean
rm -rf /var/lib/apt/lists/*
docker container prune -f >/dev/null 2>&1 || true
docker builder prune -af >/dev/null 2>&1 || true
docker image prune -f >/dev/null 2>&1 || true
journalctl --vacuum-time=1s || true
rm -rf /var/log/*.gz /var/log/*.[0-9] || true
if command -v cloud-init >/dev/null; then cloud-init clean --logs --seed; fi
rm -rf /var/lib/cloud/instances/* || true
# per-clone uniqueness: host keys, machine-id, fstab share entry
rm -f /etc/ssh/ssh_host_*
truncate -s 0 /etc/machine-id
rm -f /var/lib/dbus/machine-id
sed -i '/^pvmshare /d' /etc/fstab
sync

echo "[provision] finalizing golden image (removing build user)..."
# last: drop the build user (it holds the host uid which clones reuse).
# After this no further ssh is possible; shutdown happens via QMP.
` + func() string {
		var b strings.Builder
		proxy.writeCleanup(&b)
		return b.String()
	}() + `userdel -rf ` + buildUser + `
getent passwd ` + buildUser + ` >/dev/null && { echo "build user ` + buildUser + ` still exists; refusing to seal the golden image" >&2; exit 1; } || true
echo "[pvm:sealed]"
echo "[provision] golden image provisioning complete"
fstrim -av || true
sync
`)
	return b.String(), nil
}

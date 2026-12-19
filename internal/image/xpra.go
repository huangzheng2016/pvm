package image

// xpraKeyFingerprint pins the signing key of xpra.org, which signs both
// its APT repository and its Windows client packages.
const xpraKeyFingerprint = "B4993B57323148E37977E5D873254CAD17978FAF"

// XpraVersion is the release line pvm uses for `pvm app`, in the guest and
// on the host; client and server must speak the same protocol.
const XpraVersion = "6.5"

// XpraPackages are the server side of `pvm app`: the X11 server, codecs
// and Xvfb; xclip, which sets the guest clipboard to host content; and
// wmctrl, which tracks and closes web app windows; xdotool, which types
// text a host input method commits; gtk3-nocsd, which makes GTK apps
// leave their title bar and buttons to the host's window manager; and
// xpra-audio-server, which carries sound and the microphone through
// PulseAudio. Ubuntu and Debian do not package a current Xpra.
var XpraPackages = []string{"xpra-server", "xpra-x11", "xpra-codecs", "xclip", "wmctrl", "xdotool", "gtk3-nocsd", "xpra-audio-server"}

// XpraMaskScript masks the packaged system-wide Xpra service, whose socket
// listens on every interface; pvm runs its own server per user.
// IbusAutostart starts ibus for the VNC desktop's Xfce session. Under
// Xpra, which runs ibus for its display with pvm's engine, it stays out:
// its -r replaced that ibus, and its panel took pvm's engine away.
const IbusAutostart = `[Desktop Entry]
Type=Application
Name=IBus
Exec=sh -c 'test -n "$XPRA_SESSION_DIR" || exec ibus-daemon -drx'
X-GNOME-Autostart-enabled=true
`

// IbusAutostartV1 is the IbusAutostart of images before v1.5.2, which
// started ibus under Xpra too.
const IbusAutostartV1 = `[Desktop Entry]
Type=Application
Name=IBus
Exec=ibus-daemon -drx
X-GNOME-Autostart-enabled=true
`

const XpraMaskScript = `systemctl mask --now xpra-server.socket xpra-server.service
`

// gpgCurlScript installs gpg and curl unless they are there: Debian's
// cloud images come without gpg. It runs as root under bash.
const gpgCurlScript = `if ! command -v gpg >/dev/null || ! command -v curl >/dev/null; then
  apt-get -q -o DPkg::Lock::Timeout=300 update
  DEBIAN_FRONTEND=noninteractive apt-get -q -o DPkg::Lock::Timeout=300 install -y --no-install-recommends gpg curl ca-certificates
fi
`

// XpraRepoScript adds xpra.org's APT repository for the running release,
// pinned to XpraVersion. It runs as root under bash and fails unless the
// downloaded key has exactly one primary key with the pinned fingerprint.
const XpraRepoScript = gpgCurlScript + `. /etc/os-release
xprakey=$(mktemp)
curl -fsSL --retry 3 --connect-timeout 20 --max-time 120 https://xpra.org/xpra.asc -o "$xprakey"
xprafpr=$(GNUPGHOME=$(mktemp -d) gpg --show-keys --with-colons "$xprakey" | awk -F: '$1=="pub"{n++} $1=="fpr"&&f==""{f=$10} END{if(n==1)print f}')
if [ "$xprafpr" != "` + xpraKeyFingerprint + `" ]; then
  echo "xpra signing key fingerprint mismatch: got '$xprafpr'" >&2
  exit 1
fi
install -d -m 0755 /etc/apt/keyrings
install -m 0644 "$xprakey" /etc/apt/keyrings/xpra.asc
rm -f "$xprakey"
cat > /etc/apt/sources.list.d/xpra.sources <<EOF
Types: deb
URIs: https://xpra.org
Suites: $VERSION_CODENAME
Components: main
Signed-By: /etc/apt/keyrings/xpra.asc
EOF
# client and server must stay on the same release line
cat > /etc/apt/preferences.d/xpra <<'EOF'
Package: xpra*
Pin: version ` + XpraVersion + `.*
Pin-Priority: 990
EOF
`

# The distribution's own Firefox: Ubuntu's firefox package installs the
# snap, and Debian has firefox-esr. pvm used to pin Mozilla's deb over
# Ubuntu's package on Ubuntu; unattended-upgrades put Ubuntu's back and the
# next apt upgrade Mozilla's, so the pin goes and Ubuntu's package stays.
. /etc/os-release
if [ "$ID" = ubuntu ]; then
  if grep -qs packages.mozilla.org /etc/apt/preferences.d/mozilla; then
    rm -f /etc/apt/preferences.d/mozilla /etc/apt/sources.list.d/mozilla.sources \
      /etc/apt/keyrings/mozilla.asc /etc/apt/keyrings/packages.mozilla.org.asc
    $apt update
  fi
  # Ubuntu's package, which has the higher epoch, replaces Mozilla's
  case "$(dpkg-query -W -f '${Version}' firefox 2>/dev/null)" in
    "" | *snap*) ;;
    *) $apt install -y firefox ;;
  esac
fi
if [ ! -x "/usr/bin/firefox" ]; then
  if [ "$ID" = ubuntu ]; then
    $apt install -y firefox
  else
    $apt install -y firefox-esr
  fi
fi
if [ "$ID" = ubuntu ]; then
  # snapd installs the content snaps Firefox needs along with it, but does
  # not retry one whose download failed
  for p in $(sed -n 's/^ *default-provider: *\([a-z0-9-]*\).*/\1/p' /snap/firefox/current/meta/snap.yaml | sort -u); do
    snap list "$p" >/dev/null 2>&1 || snap install "$p"
  done
  # On its first start the snap copies the profiles in ~/.mozilla/firefox,
  # but Mozilla's deb keeps newer ones in ~/.config/mozilla/firefox: copy
  # those the same way, into a snap that has no profiles yet
  home=$(getent passwd "$PVM_USER" | cut -d: -f6)
  if [ -f "$home/.config/mozilla/firefox/profiles.ini" ] && [ ! -e "$home/.mozilla/firefox" ] &&
    [ ! -e "$home/snap/firefox/common/.mozilla" ]; then
    runuser -u "$PVM_USER" -- sh -c '
      mkdir -p "$2" && cp -R "$1" "$2/" &&
      find "$2/firefox" \( -name pkcs11.txt -o -name extensions.json \) -exec sed -i "s#$1#$2/firefox#g" {} + &&
      python3 /snap/firefox/current/patch-default-profile.py "$2/firefox/profiles.ini"' \
      sh "$home/.config/mozilla/firefox" "$home/snap/firefox/common/.mozilla"
    echo "copied the Firefox profiles in ~/.config/mozilla/firefox into the snap"
  fi
fi
# as the VM user: a snap run by root writes into /root/snap
runuser -u "$PVM_USER" -- firefox --version

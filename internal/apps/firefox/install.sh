# The distribution's own Firefox: Ubuntu's firefox package installs the
# snap, and Debian has firefox-esr. pvm used to pin Mozilla's deb over
# Ubuntu's package on Ubuntu; unattended-upgrades put Ubuntu's back and the
# next apt upgrade Mozilla's, so the pin goes and Ubuntu's package stays.
. /etc/os-release
echo "[pvm:step] repository"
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
  echo "[pvm:step] download"
  if [ "$ID" = ubuntu ]; then
    $apt install -y firefox
  else
    $apt install -y --download-only firefox-esr
    echo "[pvm:step] install"
    $apt install -y firefox-esr
  fi
else
  echo "[pvm:skip] download"
fi
echo "[pvm:step] install"
if [ "$ID" = ubuntu ]; then
  # the content snaps Firefox needs, which snapd does not retry
  snap_content firefox
  snap connect firefox:u2f-devices 2>/dev/null || true
  # /usr/bin/firefox calls xdg-settings; without it Firefox still starts,
  # after a "not found" line
  if ! command -v xdg-settings >/dev/null; then
    { $apt update && $apt install -y xdg-utils; } ||
      echo "warning: could not install xdg-utils; Firefox works without it, but prints xdg-settings: not found" >&2
  fi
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

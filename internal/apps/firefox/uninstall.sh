. /etc/os-release
if [ "$ID" = ubuntu ]; then
  if command -v snap >/dev/null 2>&1 && snap list firefox >/dev/null 2>&1; then
    snap remove firefox
  fi
  if dpkg -s firefox >/dev/null 2>&1; then
    $apt remove -y firefox
  fi
else
  if dpkg -s firefox-esr >/dev/null 2>&1; then
    $apt remove -y firefox-esr
  fi
fi

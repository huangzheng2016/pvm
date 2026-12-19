. /etc/os-release
if [ "$ID" = ubuntu ]; then
  if command -v snap >/dev/null 2>&1 && snap list firefox >/dev/null 2>&1; then
    snap refresh firefox || true
  fi
  $apt update
  $apt install -y --only-upgrade firefox || true
else
  $apt update
  $apt install -y --only-upgrade firefox-esr
fi
runuser -u "$PVM_USER" -- firefox --version

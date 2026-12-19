if ! dpkg -s thunar >/dev/null 2>&1; then
  echo "[pvm:step] download"
  $apt update
  $apt install -y --download-only --no-install-recommends thunar
  echo "[pvm:step] install"
  $apt install -y --no-install-recommends thunar
else
  echo "[pvm:skip] download"
  echo "[pvm:skip] install"
fi
dpkg -s thunar | grep '^Version:'

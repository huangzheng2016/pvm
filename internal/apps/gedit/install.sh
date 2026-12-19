if ! dpkg -s gedit >/dev/null 2>&1; then
  echo "[pvm:step] download"
  $apt update
  $apt install -y --download-only --no-install-recommends gedit
  echo "[pvm:step] install"
  $apt install -y --no-install-recommends gedit
else
  echo "[pvm:skip] download"
  echo "[pvm:skip] install"
fi
dpkg -s gedit | grep '^Version:'

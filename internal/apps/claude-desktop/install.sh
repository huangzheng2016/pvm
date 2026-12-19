if ! dpkg -s claude-desktop >/dev/null 2>&1; then
  echo "[pvm:step] repository"
  apt_repo claude-desktop https://downloads.claude.ai/claude-desktop/key.asc "$claude_key_fpr" https://downloads.claude.ai/claude-desktop/apt/stable
  # the recommended packages are QEMU for Cowork; the keyring keeps the sign-in
  echo "[pvm:step] download"
  $apt install -y --download-only --no-install-recommends claude-desktop gnome-keyring
  echo "[pvm:step] install"
  $apt install -y --no-install-recommends claude-desktop gnome-keyring
else
  echo "[pvm:skip] repository"
  echo "[pvm:skip] download"
  echo "[pvm:skip] install"
fi
dpkg -s claude-desktop | grep '^Version:'
echo "tip: run 'pvm app config <vm> --keyring host' on the host to keep Claude Desktop signed in after the VM restarts"

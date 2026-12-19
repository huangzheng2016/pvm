if ! dpkg -s claude-code >/dev/null 2>&1; then
  echo "[pvm:step] repository"
  apt_repo claude-code https://downloads.claude.ai/keys/claude-code.asc "$claude_key_fpr" https://downloads.claude.ai/claude-code/apt/stable
  echo "[pvm:step] download"
  $apt install -y --download-only --no-install-recommends claude-code
  echo "[pvm:step] install"
  $apt install -y --no-install-recommends claude-code
else
  echo "[pvm:skip] repository"
  echo "[pvm:skip] download"
  echo "[pvm:skip] install"
fi
runuser -u "$PVM_USER" -- claude --version

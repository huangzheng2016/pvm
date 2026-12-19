#!/usr/bin/env bash
# Resilient Ubuntu apt-get install helper for GitHub Actions runners.
# Uses the runner's preconfigured Azure-local mirror list first, and only
# switches /etc/apt/apt-mirrors.txt to the canonical Ubuntu archives on failure
# (never deleting /etc/apt/apt-mirrors.txt, which mirror+file sources require).
set -euo pipefail

if [ $# -eq 0 ]; then
  echo "usage: $0 <pkg>..." >&2
  exit 2
fi

apt_opts=(-o Acquire::ForceIPv4=true -o Acquire::Retries=3)

if [ -n "${PVM_APT_CACHE_DIR:-}" ]; then
  mkdir -p "$PVM_APT_CACHE_DIR"
  if compgen -G "$PVM_APT_CACHE_DIR/*.deb" > /dev/null; then
    sudo cp "$PVM_APT_CACHE_DIR"/*.deb /var/cache/apt/archives/
  fi
fi

install_once() {
  sudo apt-get "${apt_opts[@]}" update
  sudo apt-get "${apt_opts[@]}" install -y --no-install-recommends "$@"
}

if ! install_once "$@"; then
  echo "apt-get install failed on default mirror; retrying with canonical Ubuntu archives..." >&2
  printf '%s\n%s\n' 'http://archive.ubuntu.com/ubuntu/' 'http://security.ubuntu.com/ubuntu/' | sudo tee /etc/apt/apt-mirrors.txt >/dev/null
  install_once "$@"
fi

if [ -n "${PVM_APT_CACHE_DIR:-}" ]; then
  cp /var/cache/apt/archives/*.deb "$PVM_APT_CACHE_DIR/" 2>/dev/null || true
fi

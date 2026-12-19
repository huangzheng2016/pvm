if dpkg -s thunar >/dev/null 2>&1; then
  $apt remove -y thunar
fi

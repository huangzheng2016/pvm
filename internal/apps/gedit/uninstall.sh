if dpkg -s gedit >/dev/null 2>&1; then
  $apt remove -y gedit
fi

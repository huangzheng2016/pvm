$apt update
$apt install -y --only-upgrade --no-install-recommends thunar
dpkg -s thunar | grep '^Version:'

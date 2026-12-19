$apt update
$apt install -y --only-upgrade --no-install-recommends gedit
dpkg -s gedit | grep '^Version:'

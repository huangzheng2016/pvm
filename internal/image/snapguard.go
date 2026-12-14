package image

// SnapGuardScript runs as root under bash and puts pvm's guard in front of
// /usr/bin/snap (dpkg-divert keeps snapd's own at /usr/bin/snap.real across
// upgrades). snapd tracks an app it starts through the systemd user bus,
// and the pvm desktops run on a D-Bus session of their own, so that they
// share no services with pvm app's display; a snap app started there,
// from the menu, the terminal or as the web browser, failed without a word.
// In a session marked PVM_DESKTOP on another bus the guard shows a dialog
// that names pvm app instead; anything else goes to snap unchanged. It
// does nothing without snapd and changes nothing when already in place.
const SnapGuardScript = `set -eu
[ -e /usr/bin/snap.real ] || [ -e /usr/bin/snap ] || exit 0
install -d -m 0755 /usr/lib/pvm
put() { # put <mode> <path> with stdin, unless it is there already
  cat > "$2.new"
  chmod "$1" "$2.new"
  if cmp -s "$2.new" "$2"; then rm -f "$2.new"; else mv -f "$2.new" "$2"; fi
}
put 0755 /usr/lib/pvm/snap-blocked <<'PVM_EOF'
` + snapBlocked + `PVM_EOF
put 0755 /usr/lib/pvm/snap-guard <<'PVM_EOF'
` + snapGuard + `PVM_EOF
if ! dpkg-divert --list /usr/bin/snap | grep -q /usr/bin/snap.real; then
  dpkg-divert --local --quiet --rename --divert /usr/bin/snap.real --add /usr/bin/snap
fi
cmp -s /usr/lib/pvm/snap-guard /usr/bin/snap || install -m 0755 /usr/lib/pvm/snap-guard /usr/bin/snap
`

// snapGuard is /usr/bin/snap with the guard in place.
const snapGuard = `#!/bin/bash
# pvm: snap's real command is /usr/bin/snap.real (dpkg-divert). An app
# started in a pvm desktop, whose D-Bus session is not the systemd user
# bus, cannot start: say so. Everything else goes to snap unchanged.
if [ -n "${PVM_DESKTOP:-}" ] && [ "${DBUS_SESSION_BUS_ADDRESS:-}" != "unix:path=${XDG_RUNTIME_DIR:-/run/user/$(id -u)}/bus" ]; then
  app=${0##*/}
  if [ "$app" = snap ] && [ "${1:-}" = run ]; then
    shift
    while [ "${1:-}" != "${1#-}" ]; do shift; done
    app=${1:-}
  fi
  if [ "$app" != snap ] && [ -n "$app" ]; then
    exec /usr/lib/pvm/snap-blocked "${app%%.*}"
  fi
fi
exec -a "$0" /usr/bin/snap.real "$@"
`

// snapBlocked is the dialog the guard shows, with its text on stderr too
// for a terminal.
const snapBlocked = `#!/usr/bin/python3
import socket
import subprocess
import sys

app = sys.argv[1] if len(sys.argv) > 1 else "this app"
vm = socket.gethostname()
title = "Snap apps cannot start in this desktop"
text = (f"{app} is a snap. Snaps cannot start in the pvm desktop: snapd tracks "
        "each app through the systemd user session, and the desktop has a "
        "D-Bus session of its own.\n\n"
        f"Open it as a window on the host instead:\n\n    pvm app {vm} -- {app}")
print(f"pvm: {text}", file=sys.stderr)
try:
    import gi
    gi.require_version("Gtk", "3.0")
    from gi.repository import Gtk
    d = Gtk.MessageDialog(message_type=Gtk.MessageType.WARNING,
                          buttons=Gtk.ButtonsType.CLOSE, text=title)
    d.format_secondary_text(text)
    d.set_title(title)
    d.set_keep_above(True)
    d.run()
except Exception:
    subprocess.run(["xmessage", "-center", f"{title}\n\n{text}"], check=False)
sys.exit(1)
`

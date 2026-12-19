# notify_dbus.py: serves org.freedesktop.Notifications on the VM user's
# session bus and writes one JSON line per notification to stdout. Exits
# when stdin closes (the host ended the pvm.stream connection) or when
# bus ownership is lost.
import json
import os
import subprocess
import sys
import time

from gi.repository import Gio, GLib

IFACE_XML = """
<node>
  <interface name="org.freedesktop.Notifications">
    <method name="GetCapabilities">
      <arg direction="out" type="as" name="capabilities"/>
    </method>
    <method name="GetServerInformation">
      <arg direction="out" type="s" name="name"/>
      <arg direction="out" type="s" name="vendor"/>
      <arg direction="out" type="s" name="version"/>
      <arg direction="out" type="s" name="spec_version"/>
    </method>
    <method name="Notify">
      <arg direction="in" type="s" name="app_name"/>
      <arg direction="in" type="u" name="replaces_id"/>
      <arg direction="in" type="s" name="app_icon"/>
      <arg direction="in" type="s" name="summary"/>
      <arg direction="in" type="s" name="body"/>
      <arg direction="in" type="as" name="actions"/>
      <arg direction="in" type="a{sv}" name="hints"/>
      <arg direction="in" type="i" name="expire_timeout"/>
      <arg direction="out" type="u" name="id"/>
    </method>
    <method name="CloseNotification">
      <arg direction="in" type="u" name="id"/>
    </method>
    <signal name="NotificationClosed">
      <arg type="u" name="id"/>
      <arg type="u" name="reason"/>
    </signal>
  </interface>
</node>
"""

display = sys.argv[1] if len(sys.argv) > 1 else ":100"
runtime = os.environ.get("XDG_RUNTIME_DIR") or f"/run/user/{os.getuid()}"


def connect_bus():
    if display == ":101":
        addr_path = os.path.join(runtime, "pvm", "dbus-desktop.addr")
        for _ in range(25):
            try:
                with open(addr_path, "r", encoding="utf-8") as f:
                    addr = f.read().strip()
                if addr:
                    return Gio.DBusConnection.new_for_address_sync(
                        addr,
                        Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
                        None,
                        None,
                    )
            except Exception:
                pass
            time.sleep(0.2)
        return Gio.bus_get_sync(Gio.BusType.SESSION, None)

    # On seamless :100, stop xfce4-notifyd if active so it does not draw
    # floating X11 popups or refuse name replacement.
    try:
        subprocess.run(["systemctl", "--user", "stop", "xfce4-notifyd.service"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3, check=False)
    except Exception:
        pass
    try:
        subprocess.run(["pkill", "-u", str(os.getuid()), "-x", "xfce4-notifyd"],
                       stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL, timeout=3, check=False)
    except Exception:
        pass

    bus_path = os.path.join(runtime, "bus")
    if os.path.exists(bus_path):
        return Gio.DBusConnection.new_for_address_sync(
            f"unix:path={bus_path}",
            Gio.DBusConnectionFlags.AUTHENTICATION_CLIENT | Gio.DBusConnectionFlags.MESSAGE_BUS_CONNECTION,
            None,
            None,
        )
    return Gio.bus_get_sync(Gio.BusType.SESSION, None)


def cap(s):
    if not isinstance(s, str):
        return ""
    return s[:512]


next_id = 0
loop = GLib.MainLoop()
bus = connect_bus()
node_info = Gio.DBusNodeInfo.new_for_xml(IFACE_XML)
iface_info = node_info.interfaces[0]


def on_method_call(conn, sender, obj_path, iface_name, method_name, params, invocation):
    global next_id
    if method_name == "GetCapabilities":
        invocation.return_value(GLib.Variant("(as)", (["body"],)))
        return
    if method_name == "GetServerInformation":
        invocation.return_value(GLib.Variant("(ssss)", ("pvm", "pvm", "1.0", "1.2")))
        return
    if method_name == "Notify":
        app_name, replaces_id, _icon, summary, body, _actions, _hints, _timeout = params.unpack()
        if replaces_id and replaces_id > 0:
            nid = int(replaces_id)
        else:
            next_id = (next_id % 0x7FFFFFFE) + 1
            nid = next_id
        payload = {
            "id": nid,
            "app": cap(app_name),
            "summary": cap(summary),
            "body": cap(body),
        }
        try:
            sys.stdout.write(json.dumps(payload, ensure_ascii=False) + "\n")
            sys.stdout.flush()
        except BrokenPipeError:
            loop.quit()
        invocation.return_value(GLib.Variant("(u)", (nid,)))
        return
    if method_name == "CloseNotification":
        (nid,) = params.unpack()
        try:
            conn.emit_signal(None, "/org/freedesktop/Notifications", "org.freedesktop.Notifications",
                             "NotificationClosed", GLib.Variant("(uu)", (int(nid), 3)))
        except Exception:
            pass
        invocation.return_value(None)
        return


reg_id = bus.register_object("/org/freedesktop/Notifications", iface_info, on_method_call, None, None)


def on_name_lost(_conn, _name):
    loop.quit()


owner_id = Gio.bus_own_name_on_connection(
    bus,
    "org.freedesktop.Notifications",
    Gio.BusNameOwnerFlags.ALLOW_REPLACEMENT | Gio.BusNameOwnerFlags.REPLACE,
    None,
    on_name_lost,
)


def on_stdin(_fd, cond):
    if cond & (GLib.IOCondition.HUP | GLib.IOCondition.ERR | GLib.IOCondition.NVAL):
        loop.quit()
        return False
    try:
        data = os.read(0, 64)
        if not data:
            loop.quit()
            return False
    except OSError:
        loop.quit()
        return False
    return True


GLib.io_add_watch(0, GLib.IOCondition.IN | GLib.IOCondition.HUP | GLib.IOCondition.ERR, on_stdin)

try:
    loop.run()
finally:
    Gio.bus_unown_name(owner_id)
    bus.unregister_object(reg_id)

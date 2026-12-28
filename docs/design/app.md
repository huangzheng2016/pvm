# VM apps as host windows

Status: implemented on master, not yet released. Tested on native Windows with WHPX; macOS and Linux hosts are untested.

## Motivation

`pvm desktop` shows the whole XFCE desktop in a browser tab through noVNC. Two things were missing:

- Single applications as their own host windows: a web page in the VM's Firefox as a web app, and ordinary X11 programs such as an editor. The page renders in the VM, so cookies, fingerprint and egress stay with the VM and its exit; the host only receives pixels.
- Latency and clipboard. Pointer feedback in `pvm desktop` lagged by hundreds of milliseconds, and noVNC carries text only.

## Measurements

Measured with `pvm __probe-rtt` on native Windows with WHPX:

| Path | 64 B round trip p50 / p99 | Throughput |
|---|---|---|
| Inside the guest, loopback | 0.09 / 0.36 ms | - |
| Host relay, gateway VM, user VM (port maps, old desktop) | 1.4 / 2.5 ms | about 12 MB/s |
| `pvm.stream` | 0.6 / 1.6 ms | 171 MB/s guest to host, 41 MB/s host to guest |

Small messages were never slow and there were no 200 ms Nagle stalls. The port map path is throughput bound: a 1 MiB reply took 85 ms, so every large framebuffer update in `pvm desktop` cost tens to hundreds of milliseconds.

## The `pvm.stream` channel

Every VM has a second virtio-serial port, `pvm.stream`, next to the agent's. It carries multiplexed binary streams with per-stream credit flow control (`internal/stream`).

- Only the host opens streams, by naming a target. The guest agent connects only targets on its allowlist: `novnc` (the desktop's websockify), `xpra:<uid>` (that user's Xpra socket), `clip:<uid>:<kind>` (sets that user's clipboard), `clipout:<uid>:files` (copies the files on that user's clipboard) and three measurement targets. The guest cannot open a stream, reach host addresses or reach the network through it.
- The agent runs as root, so it connects a user socket only when the runtime directory and the socket belong to that uid, are not symlinks and are closed to other users.
- The daemon keeps one session per VM, because QEMU's chardev socket accepts one host connection. A handshake skips bytes left on the port by an earlier host connection, so a daemon restart recovers while the VM runs.
- RAM snapshots record whether the VM had the port. A VM restored from an older snapshot runs without it until its next cold boot.

`pvm desktop` uses it too: a daemon listener forwards to the `novnc` target, so the desktop no longer needs a port map or the gateway VM. The listener keeps its port across daemon restarts.

## Engine: Xpra

Xpra was the only option on a native Windows host that gives per-window host windows, text and image clipboard both ways and file drops, and sends only damaged regions.

Rejected:

- RDP RemoteApp: no working Linux server.
- Waypipe: no Windows client.
- ssh -X to an X server on Windows: weak isolation, text-only clipboard.
- SPICE, Selkies, KasmVNC, Guacamole and noVNC: whole desktops in a browser tab.

The guest runs Xpra 6.5 from xpra.org's APT repository, pinned to the 6.5 line, with the signing key fingerprint checked. Golden images include it, and `pvm app` installs it on first use in older VMs. The host needs the matching Windows client, 6.5.x. The Windows installers include it in `%LOCALAPPDATA%\pvm\xpra`: the release job downloads a pinned zip from xpra.org (`script/windows/fetch-xpra-client.sh`), checks its SHA256 and its signature by the same key as the APT repository, and ships it with its GPL text, a note on where to get the source, and five Python files of pvm added (see [Input methods](#input-methods), [Touchscreen](#touchscreen) and [Sound](#sound)).

### Session model

- One Xpra server per VM, on display `:100`, as the VM user, run as the user systemd unit `pvm-xpra`. Linger keeps it running without a login session.
- Every app is its own user unit `pvm-app-<id>` on that display. Stopping an app stops its whole process tree; stopping the last one stops the server.
- Apps in one VM share the display, so they can copy and drag between each other inside the VM.
- Web apps are windows of one Firefox per VM (the user unit `pvm-webapps`) with one profile, so they share logins, cookies and cache; Firefox allows one process per profile. The profile is separate from the desktop's Firefox. It hides the tab strip and toolbars, skips first-run, terms and onboarding pages, and opens links meant for a new tab in a new window. Popups, which Firefox marks `popup-window`, keep their read-only address bar, without the bookmark star, so a sign-in window shows where it is.
- pvm records each web app's X window and tracks it with wmctrl: `pvm app stop` closes that window, `--kiosk` makes it full screen, and the shared Firefox stops with the last web app.
- The server listens only on a unix socket under `$XDG_RUNTIME_DIR/pvm`, mode 0700, with password authentication. The password is per VM: the host copy is in `~/.pvm/vms/<vm>/app/xpra.secret` and it reaches the guest over ssh stdin, followed by `xpra_start.py`, the script the server starts through. The script once travelled in the ssh command line, which was cut off at about 8 KB; the cut script started no server and still exited 0. A test keeps the scripts that still travel there under 6000 bytes.
- The host client connects to a daemon loopback listener that forwards to the `xpra:<uid>` target. Window titles end in `[<vm>]`.

### Encoding

Server: `--speed=100 --min-speed=80 --quality=80 --min-quality=50 --encodings=rgb,webp,jpeg,png --video-encoders=none`. The client repeats the minimums, because its defaults override the server's.

Measured on a 1280x993 Firefox canvas animation, with the server reporting:

| Setup | Frame latency | Frames per second | Guest Xpra CPU |
|---|---|---|---|
| No video encoder, client OpenGL on | 58 ms | 22 | 18% |
| vpx | 55 ms | 22 | 64% |
| openh264 | 66 ms | 22 | 36% |
| No video encoder, client OpenGL off | 43 ms | 50 | - |

The video encoders gave no gain under WHPX, where the guest has no AVX, and cost CPU. Client OpenGL painting on Windows held the frame rate down, because the server paces updates by client acknowledgements. The Windows client runs with `--opengl=no`; it used about 9% of one core.

For small updates (a terminal printing every 30 ms) the frame latency was 10 to 15 ms at 105 fps.

### Lossless small updates

`--quality=80` is a fixed quality to Xpra: every update went out lossy, as jpeg or webp, and the same area went out lossless again once the window had stopped changing, no sooner than 100 ms (the larger of 100 ms, the auto-refresh delay, 50 ms per square root of megapixels and four batch delays). Dragging a selection in Claude Desktop, the highlight showed blurred and sharpened about 0.2 s after the pointer stopped. Xpra's own switch to lossless rgb for small updates is capped at 16384 pixels, and a window's content type can only be set before Xpra manages the window (6.5.6 drops a later `_XPRA_CONTENT_TYPE` change before its handler).

`xpra_start.py` changes Xpra's choice of encoding: an update of up to 262144 pixels goes out as rgb (lz4-compressed), and so does one of up to 1.2 megapixels when the window's damage in the last 0.3 s is at most twice the update, which is the first update after a pause, such as the 1718x637 message Claude Desktop repaints when a drag starts. Updates that keep coming, such as scrolling, stay at quality 80. Leaving the quality to Xpra instead was worse: it settled at 86, above its lossless threshold of 77, so scrolled frames went out as lossless webp and scrolling fell to 9 to 10 fps.

Measured on a native Windows host with WHPX, Claude Desktop maximized at scale 1.25 (2048x1081 in the VM), with host input from `SendInput` and the host screen read back about every 5 ms; scrolling as in the scale table below:

| | Screen updates while dragging | Picture settled after the last pointer move | Scrolling |
|---|---|---|---|
| Before | 11 to 15 a second | 200 to 230 ms | 17 to 19 fps, frame latency 90 to 171 ms |
| After | 22 to 24 a second | 90 to 130 ms | 15 to 18 fps, frame latency 117 to 221 ms |
| Every update lossless (`min-quality` 100) | 11 a second | 75 to 105 ms | 13 fps, frame latency 531 ms |

- After the change no update in a drag was sent twice; what changed after the last move was Claude Desktop's quote button appearing.
- A single pointer move still reached the host screen 60 to 85 ms later, before and after.
- A switch between conversations painted the new one 250 to 350 ms after the click, as before; the time is Claude Desktop's own (about 500 ms of its renderer's main thread per switch).

Larger updates of text also go out as rgb. gedit repaints from the line under the pointer to the bottom of its window at every step of a dragged selection, and Firefox repaints its whole window when it scrolls; both were jpeg or webp at 40 to 65 ms an update, which capped them at 13 to 16 updates a second. Text compresses to a tenth to a quarter with rgb, faster than jpeg at quality 80 and to fewer bytes. Photos and video compress to 0.7 and more, and keep jpeg.

The first rule judged a window by its last rgb update of at least 16384 pixels, sent as rgb while that one had compressed to 15% or less. A window that scrolled from the start never sent a large rgb update, so it stayed jpeg: Chrome scrolling a page of four text columns at 1600x900 went out as jpeg at 80 ms and 1.1 to 1.4 MB a frame, where rgb took 30 ms and 0.8 MB. A small rgb update elsewhere in the window, compressed to nearly nothing, could also send a photo out as rgb. Updates of at least 262144 pixels are now judged in the encode thread, where the pixels are: lz4 compresses 8 strips of rows spread over the update, a 32nd of it, and the update goes out as rgb if they shrink to a quarter or less. The judgement holds for 0.5 s, as sampling took a few milliseconds in a busy VM; while the window sends rgb, the real size of its last large rgb update decides instead.

Measured with Chrome 159 in an 8-vCPU WHPX VM with AVX, the Xpra client attached, frames that reached the client per second (pixels sent over the window's size):

| 1600x900 | Before | After |
| --- | --- | --- |
| Scrolling text | jpeg, 11 fps | rgb24, 19 to 20 fps |
| CSS animation over text | jpeg and webp, 13 fps | mostly rgb24, 13 fps |
| Panning a photo-like canvas | jpeg, 21 to 22 fps | jpeg, 20 to 22 fps |

Maximized at 2560x1351, scrolling reached 9 to 10 fps either way: Chrome drew no more than about 10 frames a second in software, on 2.5 vCPUs.

Claude Desktop in a 10-vCPU VM, a long conversation scrolled with the wheel at 1920x1128: jpeg sent 21 frames a second with the Xpra server at 107% of a vCPU, rgb 24 to 25 with the server at 63 to 78%. Xpra then sent every frame Claude drew (its batch delay 0 to 3 ms, the client's acknowledgement 21 ms), so how often Claude draws is what limits it. The first rule's choice depended on the window's past: the same scroll went out as jpeg in a fresh server and as rgb after any earlier large rgb update, however old.

Two other changes did not help:

- Encoding a large update as 4 bands in parallel threads. The encoders release the GIL, and in an idle VM 4 bands took 18 ms of jpeg where one took 41. In the server, with Chrome busy, a frame of 4 bands took 39 ms against 30, and scrolling fell from 19 to 13 fps: the vCPUs were already slowed by the host, and the client acknowledged 4 times the packets.
- A shorter GIL switch interval (0.5 ms instead of 5): no change.

Encoding in the server ran 2.5 to 5 times slower than the same encoder on the same frame in an idle VM. Part of it is Windows: it throttled QEMU, a process without a window, as background work (EcoQoS). pvm now takes the QEMU processes it starts out of power throttling (`SetProcessInformation` with `ProcessPowerThrottling`): in an idle VM jpeg took 20 ms a frame instead of 29 and lz4 8 instead of 12, and with the Xpra client attached Chrome scrolled at 24 to 27 fps instead of 18 to 21, reaching the client at 12 instead of 11 fps with jpeg and 20 instead of 17 with rgb. The host, a laptop i9-12900H on the balanced power plan, then ran at about half its nominal clock with 13 of 20 threads busy.

Measured in a VM on a native Windows host with WHPX, from the server's `compress` log; the scrolls are 60 wheel steps in Firefox at 2048x1100, on offline pages:

| | Before | After |
|---|---|---|
| gedit drag-select, 900x700 window | webp, 55 to 65 ms an update, about 16 a second | rgb24, about 1 ms an update, as fast as the pointer moved (about 20 a second) |
| Firefox, text page | jpeg, 49 ms and 814 KB a frame, 13.4 fps | rgb24, 16 ms and 558 KB a frame, 23.5 fps |
| Firefox, page of photos | jpeg, 13.8 fps | jpeg, 13.3 fps |
| Firefox, full-window animation | jpeg, 14.6 fps | jpeg, 12.2 fps |

Photos, animation and video stay at Xpra's lossy encoding speed, about 45 megapixels a second.

## Input methods

Text a host input method commits, such as Chinese from Microsoft Pinyin, reaches the Xpra server as a key event with keycode 0, the character as its string and a name such as `U+4F60`. The server only presses keycodes its keymap already has, and the keymap it builds from the client fills every keycode, so it dropped most of these characters. Some it mistook for keys: Xpra parses the name `U+FF08` as the X keysym 0xff08, which is BackSpace, so the full-width parenthesis Microsoft Pinyin types for Shift+9 deleted a character. Measured with Xpra 6.5.5's own name parsing: `U+FF08` gives BackSpace, `U+FF09` Tab, `U+FF1B` Escape, and `U+FFE5` (the full-width yen sign) Caps_Lock.

pvm starts the server through `xpra_start.py`, which takes such events before the keymap is asked. Xpra already runs `ibus-daemon` on the display and starts apps with `GTK_IM_MODULE`, `QT_IM_MODULE` and `XMODIFIERS` set to ibus. The script registers an ibus engine of its own inside the server process and makes it the global engine. The engine lets every key through and commits the text into the focused app's input context in one step: no keycode is borrowed, and modifiers still held, such as Shift for the parenthesis, do not touch it. ibus-daemon asks the server process for the engine before it answers the request that selects it, so the request is made asynchronously. Measured on native Windows with WHPX: after the change, Shift+9 in Chinese mode typed `（` in Claude Desktop.

When no app with ibus has the focus, or before the engine is registered, the script types the text with `xdotool type`. xdotool needs one empty keycode to borrow for each character, so keycode 254 (`XF86WWAN`) is cleared for it. The characters of one commit arrive milliseconds apart and are typed in one call, 40 ms apart; shorter gaps lost characters, as applications look the borrowed keycode up after the event. Before the engine, all text went this way. Typing `nihao` and `zhongwen` with Microsoft Pinyin into a GTK text box, most commits arrived intact, but one run lost a character from the first commit and showed stray Latin characters; the cause was not confirmed. Plain keys are unchanged.

The host input method's composition and candidate windows opened at the top left of the app's window, as the client did not know where the app's text cursor was. The engine also receives the focused input context's cursor rectangle (`SetCursorLocation`, in screen coordinates). The script sends it, relative to the focused window, as the window metadata `pvm-caret`; a stock client stores the unknown key and does nothing with it. The Windows installers add `xpra/client/gui/window_base.py` to the client. On `pvm-caret` it converts the rectangle to the window's device pixels and calls `ImmSetCompositionWindow` and `ImmSetCandidateWindow` on the window, with `CFS_EXCLUDE` so that the candidates never cover the line. It also moves a hidden system caret there for input methods that follow the caret instead. Measured: Microsoft Pinyin's candidates opened at the text cursor in gedit, Firefox and Claude Desktop.

GTK programs and Firefox report their cursor whenever it moves. Chromium, and so Electron apps such as Claude Desktop, hands its cursor to the input method only while it handles a key event: `InputMethodContextImplGtk::SetCursorLocation` only stores the rectangle, and `DispatchKeyEvent` passes it on before the key. The keys of a host input method never reach the guest, so after a click, a view switch or a committed word the candidates stayed where the last key had left the cursor. The script now presses and releases `Control_R`, or `Control_L` if the keymap lacks it, through XTest 50 ms, 300 ms and 1 s after a left button release, after an input context takes the focus, and after committed text. Chromium hands over its cursor before it passes the key on, and the engine eats the key, so the app never sees it. A focus that arrives while a press is pending schedules no new presses, so a press can never start a loop. Measured in Claude Desktop: after a click into text, the reported cursor stayed at the last typed position; a press 20 to 200 ms after the click reported the clicked position to within a character. With the presses in place, the candidates followed clicks, view switches and committed words. A Chromium app still does not report a cursor that moves without a click, a focus change or committed text, as when the text scrolls. GTK programs report it then too.

The key was first `XF86Launch9`, a key no keyboard has. Clicking a message in Claude Desktop then drew a blue focus ring around it. Blink counts every key press without Control, Alt or Meta held as keyboard use (`UpdateHadKeyboardEvent`), and an element a page focuses itself, as Claude Desktop does on a click, then gets its ring. Chromium also hands every key to the input method, modifiers included, and a key the input method eats still reaches the page later as a "Process" key with the same modifier flags. Measured: with the nudge keys taken out of the keymap, a click on a message drew no ring; then pressing Control drew none and pressing Shift drew one. So the nudge is Control: it still makes Chromium report its cursor, and it does not count as keyboard use.

Synthetic Unicode input (`SendInput` with `KEYEVENTF_UNICODE`, used by some on-screen keyboards and automation tools) still does not arrive: the Xpra Windows client turns it into an empty key before it sends it.

Characters outside the Basic Multilingual Plane, such as emoji from the Windows emoji panel, reach GTK on Windows as two key events, one per UTF-16 surrogate. The Xpra 6.5.5 client then failed to encode the lone surrogate, dropped the connection and lost every window. The Windows installers add `xpra/client/gui/keyboard_helper.py` to the client (`script/windows/xpra-patch`), which Python loads before the compiled module of the same name; it runs the original and joins the two halves into one key event, which the server types like other committed text. Measured: an emoji from the emoji panel arrived in gedit as `U+1F924`, and the client stayed connected. Clients installed some other way still drop the connection.

## Window size limits

Firefox's maximize button could not be clicked on Windows hosts. GTK gives Firefox's window a maximum size of 16366x16337. The Xpra Windows client removes the maximize button of any window whose maximum size is below 32767. `xpra_start.py` wraps Xpra's `sanitize_size_hints`, before the window model imports it, so that a maximum size larger than any screen, at least 8192 on both sides, is dropped before the server passes the window's size hints on.

## Fullscreen

Xpra gives each window `_NET_FRAME_EXTENTS`, the size of the frame the client draws around it: 9, 9, 38, 9 from Windows at 125% display scaling, 7, 7, 30, 7 with a window scale of 1.25 on top. It kept them when a window went fullscreen, where the client draws no frame. Firefox lays a fullscreen page out over the window plus that frame, so in a 2048x1152 window it was 2062x1189, placed at -7,-30: a fullscreen video was cut off by 37 pixels at the bottom and 14 at the right, and its controls with it. `xpra_start.py` sets the extents to 0 while a window is fullscreen and back when it leaves. The window models need the X display, which the server opens after the script has run, so the change is made as Xpra imports them. Measured in Firefox with a fullscreen page: the page filled the window exactly, with its corners on the screen's corners, and the frame came back on leaving fullscreen.

## Monitors

Xpra's server sizes the X screen to cover all of the client's monitors, but Xvfb has a single RandR output, so apps saw one monitor of that size: 2560x2640 for a 2560x1440 monitor above a 1920x1200 one. Parts of it are on no host monitor, here everything right of x 2249 below y 1440. GTK placed a menu that opened near the right edge of the lower monitor into that area, and apps centred new windows across both monitors. Xpra matches the client's monitors only with its patched Xdummy driver (RandR 1.6 CRTCs), and the images block Xorg.

`xpra_start.py` sets the client's monitors as RandR monitors (`XRRSetMonitor`) on a connection of its own, which it keeps open because Xvfb drops the monitors of a connection that closes. Each monitor names the screen's one output: GTK leaves out a monitor without an output, and RandR keeps listing the whole output as a monitor unless one names it. A running app reads the monitors again when the screen changes size, not when only the monitors change, so they are set before the server resizes the screen for a client; a new server starts at 8192x4096, so the first client always resizes it. Measured with a host of 2560x1440 above 1920x1200: `xrandr --listmonitors` and GTK list both monitors, also in a GTK app that was running before the client attached; a GTK menu opened 50 pixels from the lower monitor's right edge flipped to the left; Firefox made fullscreen on the lower monitor was 1920x1200 at 329,1440.

## Dialog placement

Dialogs opened in the top left corner of the host screen. The X screen has no window manager to place a new window, and the server reads a window's position from its size hints, whose x and y fields are obsolete and 0: a GTK dialog with a parent came with "set-initial-position" and 0, 0, and the client put it there. `xpra_start.py` places a window when the server reads its properties, before it makes the window's frame: a window with `WM_TRANSIENT_FOR`, or of type DIALOG, with no position or 0, 0 is moved to the centre of its parent's frame, or of the monitor under the pointer if it has no shown parent, and kept inside that monitor with its top left first. Other windows keep what the app asked for. Measured at scale 1.25 on a host of 2048x1152 above 1280x800: a GTK dialog with a parent opened centred on it to within the title bar; one without a parent, with the pointer on the lower monitor, opened at that monitor's centre; Thunar's main window was not moved. A dialog that opens before a client attaches is centred on the 8192x4096 screen the server starts with.

## Window scale

`pvm app config <vm> --scale 1|1.25|1.5|2`, 1 by default, becomes the client's `--desktop-scaling`. The server's screen and windows shrink by the scale and the client enlarges them, so the VM draws fewer pixels: 64% of them at 1.25, 44% at 1.5 and 25% at 2. Xpra also lowers the DPI it gives the VM by the same factor, from 120 to 96 at 1.25 on a host at 125%. Claude Desktop then drew at 1x without a restart, so its text kept its size on the host and only looked softer. Xpra's own default, `on`, scales nothing, so pvm passes the option only above 1.

The scale is the client's, so a running client keeps the one it started with. A window that is already open keeps its size in the VM, so on the host it would change size by the same factor: at 1.25 a window 1781 pixels wide became 2226, and one that no longer fitted the screen's height was shrunk by the client to some size of its own. So when the scale changes while a client is connected, the daemon first resizes and moves every window that is neither maximized nor fullscreen by the old scale over the new one, with `wmctrl -lG`, `xprop` and `xdotool`, and the CLI then attaches the client again. Measured from 1.25 to 1.5: Claude Desktop went from 1354x788 to 1128x657 in the VM, and stayed 1711x1032 on the host.

`pvm app config` attaches a connected client again after any change to the client's settings, the clipboard, drops, audio, silence or scale, so they apply at once. `pvm app attach` with a client connected starts a new one; the server takes the new client and the old one exits, its clipboard bridge with it. The windows disappear and come back once.

Measured with Claude Desktop in a 10-vCPU WHPX VM on a host at 125%, with the host window 1761x1048 each time, so that Claude laid out the same page at every scale. A script scrolled a long conversation up and down, 25 wheel steps a second for 8.5 seconds; the frames are the window's damage events from the server's `xpra info`, read from the host. Three runs each:

| Scale | Window in the VM | DPI | Frames a second | Claude and Xpra, in cores | Xpra server | QEMU |
|---|---|---|---|---|---|---|
| 1 | 1761x1048 | 120 | 15 to 17 | 2.3 | 0.9 | 3.2 to 3.4 |
| 1.25 | 1409x838 | 96 | about 28 | 1.8 to 2.1 | 0.8 to 0.9 | 3.0 to 3.4 |
| 1.5 | 1174x699 | 80 | 22 to 24 | 1.9 to 2.0 | 0.7 | 3.0 to 3.1 |
| 2 | 880x524 | 60 | 26 to 29 | 2.2 to 2.4 | 1.1 | 3.1 to 3.4 |

- Scrolling saturates the VM, so fewer pixels show as more frames rather than less CPU. 1.25 drew about 1.7 times as many frames as 1 with a little less CPU.
- 1.5 and 2 drew no more than 1.25. Unconfirmed: once a frame has fewer pixels, the per-frame work, Claude's script and layout and Xpra's handling of each update, sets the pace; and below a device scale of 1, as at 0.8 and 0.625 here, Chromium may draw less efficiently. On a host at 125%, 1.25 is the scale at which Chromium draws at exactly 1x.
- With nothing changing, every scale was idle: about 0.2 cores and no frames.
- A first run with an artifact preview open in Claude saw no gain at any scale. Its pulsing status dots changed a small area about 50 times a second, which cost 2 cores in the VM whatever the scale: the cost of such updates is per frame, not per pixel.

The client enlarges each window with a filter it picks by the window's content type. For a window it takes for text, such as gedit's, Xpra 6.5 picks a bicubic filter (Catmull-Rom) at any scale that is not a whole number, and it runs on the CPU over the whole window at every update, with or without OpenGL. Other windows, Claude Desktop's among them, get bilinear. So above 1 pvm starts the client with `XPRA_SCALING_FILTER=bilinear`. Nearest neighbour would be as fast as no scaling, but at 1.25 it doubles every fourth row and column of pixels, so strokes of the same width come out unequal.

Measured in a 1-vCPU WHPX VM on a host at 125%: gedit at 1450x849 in the VM, three drags of a selection over 40 pointer steps each, every update rgb24; the client's time to acknowledge a frame and the server's wait before the next one, from `xpra info` read from the host:

| Client | Ack, average | Wait, 90th percentile |
|---|---|---|
| Scale 1.25, Xpra's filter | 112 ms | 72 ms |
| Scale 1.25, Xpra's filter, OpenGL | 107 ms | 56 ms |
| Scale 1.25, bilinear | 29 ms | 15 ms |
| Scale 1.25, nearest | 14 ms | 19 ms |
| Scale 1 | 14 ms | 10 ms |
| Scale 1, gedit drawing at 1.25 itself (`GDK_DPI_SCALE=1.25`, 1812x1061) | 15 ms | 8 ms |

At the default `--scale 1`, pvm now scales apps inside the guest on HiDPI hosts while keeping the Xpra client at 1:1. `pvm app` reads the host display scale (`GetDpiForMonitor` under Per-Monitor Aware V2 on Windows) and sends `host_scale` to the daemon, which computes the guest scale as `host_scale / client_scale` so opt-in `--scale > 1` never double-scales. Before starting an app, the launch script merges `Xft.dpi` via `xrdb -merge` (avoiding the 96-DPI race before the first Xpra client attaches), passes `--force-device-scale-factor=<scale>` to Chromium apps, and sets `QT_AUTO_SCREEN_SCALE_FACTOR=0 QT_FONT_DPI=96 QT_SCALE_FACTOR=<scale>` for Qt apps (pinning `QT_FONT_DPI=96` so Qt does not multiply `Xft.dpi` by `QT_SCALE_FACTOR`). At 2x, it also sets `GDK_SCALE=2 GDK_DPI_SCALE=0.5` (doubling widgets/icons while keeping logical font DPI at 96 so `96 * 2 = 192` device DPI). At fractional scales such as 1.25x, `GDK_DPI_SCALE` is intentionally omitted: verified on a 125% Windows WHPX host (`benchvm` on `:100`), GTK3 reads `Xft.dpi: 120` / `Xft/DPI = 122880` as `120.0` DPI directly, whereas adding `GDK_DPI_SCALE=1.25` multiplied it to `150.0` DPI (1.5625x double-scaling).

## GPU drawing for Chromium apps

The launch script recognizes a Chromium program by `v8_context_snapshot.bin` next to the binary and passes it what `pvm app config <vm> --gpu off|gl` asks for. `off`, the default and stored as no value, draws in software; `gl` draws on the virgl GPU; in a VM without virgl the script draws in software instead and prints `GPU_SOFTWARE`, and `pvm app` says so in its note, with the way to give the VM the GPU from its next start.

What a virgl guest offers Chromium, in Ubuntu 26.04 on Xtigervnc: desktop OpenGL 2.1 (compatibility profile) and OpenGL ES 3.1, with the renderer string `virgl (ANGLE (NVIDIA, ...))`, as the host draws through ANGLE too. Chrome without flags gets no usable GPU process and falls back to software.

- `gl`: `--use-gl=angle --use-angle=gl` needs OpenGL 3.3, so `MESA_GL_VERSION_OVERRIDE=3.3COMPAT`. It also needs `MESA_GLSL_VERSION_OVERRIDE=330`: without it Skia's shaders fail with "GLSL 3.30 is not supported" and the GPU process crashes. The overrides only raise the version Mesa claims; whether some Chromium feature reaches past what virgl really has is unconfirmed, and the pages measured here drew correctly.
- `off`: `--disable-gpu`, as before. Chromium's software OpenGL (SwiftShader) is slower than its plain software drawing.
- ANGLE on OpenGL ES (`--use-angle=gles`) is not offered. It starts once Mesa's driconf option `force_gl_renderer=virgl` hides the host's GPU name, which ANGLE refuses for OpenGL ES drivers, and WebGL then reports `ANGLE (Mesa, virgl, OpenGL ES 3.1)`; but the window reached the X server black. `xpra screenshot` of Chrome's window was all zero with it and showed the page with `gl` and `off`, and Mesa's `es2gears_x11` and `glxgears` showed up on the same server, so it is ANGLE's OpenGL ES path on X11, not EGL or virgl. Its frame rates looked best because the frames were black.

Measured in a 4-vCPU WHPX VM with 4 GB and a virgl GPU (NVIDIA RTX 3080 on the host), Chrome 159, a 1600x900 window, a test page that runs a CSS animation, scrolls a long page or clears a WebGL canvas every frame. Frame rates from `requestAnimationFrame`, CPU of all Chrome processes in the VM (100% is one vCPU):

| Page | No client attached: `off` | `gl` | Xpra client attached: `off` | `gl` |
| --- | --- | --- | --- | --- |
| CSS animation | 54 fps, 110% | 61 fps, 39% | 39 fps, 102% | 40 fps, 51% |
| Scroll | 56 fps, 199% | 60 fps, 69% | 36 fps, 181% | 35 fps, 74% |
| WebGL clear | 60 fps, 11% | 61 fps, 62% | | |

On the GPU Chrome needs half the CPU or less for the same frame rate; scrolling in software took two vCPUs. WebGL in software is cheap here because Chrome turns WebGL off without a GPU (renderer `none`); the page clears nothing.

But what reaches the client is fewer frames with `gl`, so `off` is the default. Chrome's frames are then in the GPU's memory, and Xpra reads each one back through Xtigervnc and virgl: in the server's log a 1600x900 frame took 50 to 57 ms to read where a software one took 15 to 18, and the frames waited longer to be sent. Measured in an 8-vCPU WHPX VM with AVX, the Xpra client attached, frames that reached the client per second:

| | `off` | `gl` |
| --- | --- | --- |
| Scrolling text, 1600x900 | 8 to 12 fps with jpeg, 19 to 20 with rgb | 5 to 6 fps |
| CSS animation, 1600x900 | 10 fps | 7 fps |
| Scrolling text, 2560x1351 | 9 to 10 fps | 4 to 6 fps |
| Panning a photo-like canvas, 2560x1351 | 9 to 10 fps | 5 fps |

`gl` stays for a VM whose CPU matters more than its frame rate.

Animations ran at their default during these measurements, not reduced: the page reported `prefers-reduced-motion: no-preference`. Chrome on X11 takes that from GTK's `gtk-enable-animations`, which is on under the app server. Setting `enable-animations` in GNOME's gsettings changed nothing, as no settings daemon passes it to the session's GTK; `gtk-enable-animations=0` in `~/.config/gtk-3.0/settings.ini` did turn it to `reduce`. Xpra changes gsettings only for a desktop-mode server. pvm sets neither.

## Sound

The server runs its own PulseAudio (`xpra-audio-server`) with `--speaker=on --microphone=on`. The guest session runs a PulseAudio of its own, with only a null sink, which apps would otherwise use; the server script puts `PULSE_SERVER` for the server's in the user manager's environment, which app units inherit, and starts the server without it, as its PulseAudio refuses to start while one is named. The client decides, from `pvm app config <vm> --audio`:

- `out` (default): `--speaker=on --microphone=no`; VM sound plays on the host's default output device.
- `both`: also `--microphone=on`; the host's default input device records into the VM's default source.
- `off`: neither.

Snap apps do not take `PULSE_SERVER`: the snap launcher, as Ubuntu's Firefox's does, points them at `$XDG_RUNTIME_DIR/pulse/native`, the session's PulseAudio (PipeWire on Ubuntu 26.04), and that has only a null sink, so their sound went nowhere. Whenever the server script finds the server up, it loads `module-tunnel-sink` and `module-tunnel-source` into the session's sound server, pointing at the Xpra server's PulseAudio (sink `pvm-xpra-100`, source `pvm-xpra-mic-100` on the Xpra side's `Xpra-Mic-Source`), makes them the default and moves streams already playing to the sink. Other apps keep going to the server's PulseAudio directly. A tunnel unloads itself when its server goes away, and the next start or attach makes it again; `pvm desktop --modern` does the same for `:101`, and whichever server was checked last gets the sound. Measured: a tone played into the session's default sink reached the server's speaker monitor at its full level, on PulseAudio and on PipeWire, and a tone played into `Xpra-Microphone` reached the session's default source; with nothing playing, the sound servers used no more CPU with the tunnels than without (0 and 1 clock ticks in 20 s). In dev1 a video in the Firefox snap played on the host.

Each server's PulseAudio has its own runtime directory, `PULSE_RUNTIME_PATH=$XDG_RUNTIME_DIR/xpra/<display>/pulse`. Xpra starts it without `XDG_RUNTIME_DIR`, so both took the autospawn lock in `/tmp/pulse-*`: the second, the desktop server's while the app server ran, waited on the lock for good and never made its socket, and the desktop server logged `audio forwarding is disabled`.

Both directions use Opus. Measured on a Windows host: a 440 Hz tone played in the VM with `paplay` was recorded from the host's output device through WASAPI loopback at about 440 Hz, and a recording in the VM picked up the host's default microphone. Before `PULSE_SERVER` was set, apps played into the session's null sink and the host heard nothing.

The Windows client follows a change of the default output device, such as plugging in headphones, by restarting the speaker. It did nothing for the input device: the microphone kept recording the device that was the default when forwarding started. After a headset was unplugged, that device was gone and the VM heard nothing until the client was attached again. After one was plugged in, the VM kept hearing the built-in microphone. The Windows installers add `xpra/client/subsystem/audio.py` to the client. While the microphone is on, it watches for device changes with the client's own `IMMNotificationClient` monitor. One second after a change, as one plug sends several notifications, it restarts the microphone if the default input device is another one or its capture has stopped. A change of output device alone does not restart it. Measured: after unplugging a headset and plugging it in again, the client logged a microphone restart one second after each speaker restart, and the VM heard the headset's microphone again.

Sound cost the most while nothing played. Every audio buffer crossed several processes in the VM: the capture process, its pipe to the server, the server's protocol threads, the guest agent and the virtio channel, and the microphone came the other way. Each step woke a thread on another vCPU, and with `kernel-irqchip=off` each such wakeup is an IPI that exits to QEMU. Measured in a 10-vCPU VM with Claude Desktop open, nothing playing and `--audio both`: about 1,700 function-call IPIs and 1,700 timer interrupts a second, and QEMU used about one host core. With the client's sound off, the IPIs fell to 50 and the timer interrupts to 270 a second, and QEMU used about 20% of a core. ftrace put nearly all of those wakeups in the audio processes, PulseAudio, Xpra's protocol threads and the agent.

Three changes followed. The measurements were taken on one server, attaching the client again between them.

- **Fewer, larger packets.** Xpra starts its audio processes through `xpra_start.py` too (`XPRA_AUDIO_COMMAND`). There the capture reads PulseAudio every 50 ms instead of about 10, and encodes 60 ms Opus frames instead of 20. The client the installers ship does the same for the microphone (`xpra/audio/src.py`). The VM's sound reaches the host about 80 ms later, and the microphone reaches the VM about 40 ms later.
- **Silence.** `pvm app config <vm> --audio-silence skip|send`, `skip` by default: while the VM plays nothing, nothing is sent.
  - GStreamer's `cutter` passes nothing after half a second below -70 dB, which only digital silence reaches, and when a sound starts it passes the 0.1 s before it too.
  - It does not pass on the formats the encoder takes, so the source picked 44.1 kHz, which Opus refuses, and the capture stopped. A caps filter before it fixes 48 kHz.
  - Xpra's own handling of cutter's messages is turned off: they reach it late, and it would cut the start of a sound.
  - pvm writes the setting to `$XDG_RUNTIME_DIR/pvm/audio-silence` whenever a client attaches, and the audio processes read it when they start. So it applies once the client is attached again, which `pvm app config` does.
- **Results, in function-call IPIs a second and QEMU's share of one host core:**
  - 20 ms frames: 1,500 to 1,900 IPIs, 85% to 135%.
  - 60 ms frames: about 1,280 IPIs, 63% to 94%.
  - Silence skipped as well: about 1,250 IPIs, 75% to 77%.
  - 50 ms reads as well: about 800 IPIs, 54% to 69%.
  - Once frames were 60 ms, skipping silence saved little more. Most of the remaining wakeups came from the microphone. The client patch cut its packets by about 30%; `opus+ogg` already groups packets into pages.
- **Listening.** A sequence of short tones with 0.8 s gaps, which close the gate, sounded the same as with 0.15 s gaps, which keep it open. No start was cut.

Not done: pinning PulseAudio and the audio processes to one vCPU turns most of their wakeups into local ones; in one test it halved the IPIs of the old setup.

## Startup

GTK programs started through D-Bus activation services that need the display, such as the desktop portal's GTK backend. The user manager had no `DISPLAY`, so the backend exited, the portal hung until its start timed out, and gedit and Thunar took 50 to 60 seconds to show a window. The server script now puts `DISPLAY` in the activation environment and clears the failed units; both open in about one second.

Apps such as Claude Desktop keep secrets in the Secret Service. gnome-keyring locks it until a desktop login unlocks it, and the app display has no login. v1.3.0 therefore made an unencrypted `login` keyring with an empty password and unlocked it whenever the server started.

What Claude Desktop does with it was found with Chromium's logging (`--vmodule=*os_crypt*=2,...`) and the stored data. The app environment names no desktop, so Chromium's synchronous OSCrypt selects `BASIC_TEXT` and initializes no keyring. Claude's tokens and cookies go through the asynchronous layer instead, which takes the key `Claude Safe Storage` from the keyring when it can reach it and writes `v11`, and falls back to Chromium's fixed key and `v10` when it cannot. A start without the keyring cannot read what was written with it. In dev1 the cookies were mixed: five `v10` ones, among them a captcha and a trusted-device cookie, came from a sign-in at a time the keyring was not reachable, and the rest, the session included, were `v11`. So the app must always start with the keyring in the same state.

`pvm app config <vm> --keyring off|host`:
- `off`, the default for new VMs, as upstream: pvm leaves the keyring alone.
- `host`: the server script gets a random password, kept on the host in `keyring.secret` next to `xpra.secret`, on stdin, and `keyring.py` unlocks the `login` keyring with it every time `pvm app` or `pvm app attach` runs, before any app starts. A missing keyring is made, and pvm's earlier empty-password one gets the password (`ChangeWithMasterPassword`), which keeps its contents. A keyring with another password is left alone, and the script exits 3, so no app starts with the keyring locked.
- A VM with no setting yet is decided at the next server start: one with pvm's earlier keyring moves to `host`, and any other gets `off`, which is recorded so that it never moves later. The password file is made for that check too.

Measured: dev1 moved to `host` with its keyring items and Claude's sign-in intact, and Claude stayed signed in, with no new `v10` cookie, after restarting the app, the Xpra server, the VM and the daemon; after each VM restart the keyring was locked until `pvm app` unlocked it. In a VM without a keyring, `host` made an encrypted one, and a stored secret read back without a prompt after a restart. With another password set in the VM, `pvm app` refused with exit 3 and left the keyring file unchanged. With `off`, the keyring file stayed unchanged and locked.

The synchronous OSCrypt is also what Electron's `safeStorage` uses, and with `BASIC_TEXT` it reports itself unavailable. Claude Desktop then logged `safeStorage not available, tokens will not persist`, could not keep its allowlist cache or its link signing key, and fetched new tokens at every start. The server script therefore puts `XDG_CURRENT_DESKTOP=XFCE`, the VM's desktop, in the user manager's environment, where the app units take it from; for Xfce Chromium selects the Secret Service. Measured in dev1 with `host`: the `login` keyring got a `Claude Safe Storage` item, the errors were gone, and the next start loaded the token cache without a new authorization.

### Notifications and Passkeys

- **Notifications (`--notifications on|off`)**: Xpra keeps `--notifications=no` so guest notifications never bypass policy. When enabled, the host Xpra attach process opens `notify` (or `notify:desktop`) over `pvm.stream`, and the guest agent spawns a minimal `org.freedesktop.Notifications` D-Bus service on the display's session bus that emits newline-delimited JSON alerts. The host sanitizes, truncates, rate-limits, prefixes `[<vm>]`, and delivers them via the host OS notification API.
- **Passkeys (`--passkeys off|host`)**: When enabled, the daemon opens `fido:<uid>` over `pvm.stream` directly (not exposed on the HTTP stream endpoint) and runs a pure-Go CTAP 2.0 (`FIDO_2_0`) authenticator (`internal/fido2`) backed by a per-VM AES-256-GCM vault (`passkeys.enc` + `passkeys.secret`). The guest agent creates a `/dev/uhid` FIDO HID device (`1209:F1D0`), writes `/etc/udev/rules.d/69-pvm-passkey.rules`, grants `/dev/hidraw*` to the VM user (`0600`), and connects `firefox:u2f-devices` for Ubuntu's Firefox snap. While waiting for host OS user verification (Windows Hello / macOS LocalAuthentication / Linux dialog), `ServeHID` sends `CTAPHID_KEEPALIVE` (`UPNEEDED`) every 200ms so guest browsers do not time out.

### Launch time

`pvm app` took 6 seconds to show Thunar and 9 to show Firefox with the client running, and 16 to 19 seconds when it had to start the Xpra server and client (e2e img2 on WHPX, Windows host). Where it went, and what changed:

- Five ssh sessions in a row through the gateway, at 0.6 to 1.8 s each: the check for Xpra, the running apps, the install check, the server script and the launch. The daemon now runs these scripts through the guest agent, as the VM's user with its systemd manager (`guestrun.go`), at 40 to 150 ms each. The windows reach the host through the agent anyway. Installing Xpra still goes over ssh for its streamed output.
- The launch script waited a fixed 2 s for an app to fail at once. It now ends as soon as a new window shows, and fails when the unit ends within the 2 s without one. A second Thunar, which hands its window to the running one and exits, counts as started; before, it was reported as having exited right away.
- The CLI ran `Xpra_cmd --version` before anything else, 0.6 s; it runs alongside the daemon calls now, and still before the app starts.
- The Windows client spent 4 of its 8 s testing its video decoders (Media Foundation made a D3D11 device for each codec and size). The server sends pictures only (`--video-encoders=none`), so the client starts with `--video-decoders=none`.
- A client that has to start is started before the app (`/apps/attach?serve=1` starts the server) and connects while the app starts. The server and the client still take about 4 s each to start: Python and Xvfb in the VM, Python, GTK and the audio query on the host.

| Window shown after | before | after |
|---|---|---|
| Thunar, client running | 6 s | 0.9 to 1 s |
| Firefox, client running | 9 s | 2.8 to 3.1 s |
| Thunar, no server or client | 17 to 19 s | 9 to 10 s |
| Firefox, no server or client | 19 s | 11 to 17 s |

The rest of Firefox's time is its own start in the VM (snap, about 2 s warm). Starting the server when the VM boots would take the first app down to the client's start; not done, as it costs every VM memory whether it runs apps or not.

The first app in a VM installs what came after the VM's Xpra: `gtk3-nocsd`, `xpra-audio-server` and the Noto fonts for all major scripts and color emoji (about 25 MB). Packages the release lacks do not block, and an install that fails leaves a warning. `pvm app` shows the install's output.

## Clipboard

Measured: the Xpra Windows client sends the host clipboard to the server even while none of its windows has focus, so anything copied on the host, including passwords, would enter the VM. pvm therefore splits the directions:

- Guest to host: Xpra's own clipboard, `--clipboard-direction=to-client` on both ends. Text and images.
- Host to guest: pvm's bridge, `pvm app __clipboard`, started with the client. It sends the host clipboard only when one of the VM's windows comes to the front, and when the clipboard changes while it is there. It skips content the Xpra client or the bridge put on the clipboard, which came from the guest, and content marked `ExcludeClipboardContentFromMonitorProcessing` by password managers. Text and images (PNG, or DIB converted to PNG) go to the `clip` target, which sets the guest clipboard with xclip.

On macOS hosts the bridge does the same through AppKit, run as JavaScript by `osascript`:

- One long-running `osascript` reports the pasteboard's change count and the frontmost process; the content is read only when it is to be sent. An `osascript` per check, five a second, cost the host 4 to 5 percent of its CPU; the long-running one used 0.4 s of CPU in 20 s.
- Only the VM's own Xpra client, by process id, counts as its window, so with two VMs attached a copy goes only to the one whose window comes forward.
- Xpra marks nothing it puts on the pasteboard, so a change while the VM's window is in front counts as the guest's and is not sent back. Unlike on Windows, a host program that changes the clipboard while the VM's window is in front is not sent until it changes again with another app in front.
- Password managers' `org.nspasteboard` markers (`ConcealedType`, `TransientType`, `AutoGeneratedType`) keep content on the host.
- Files from the guest go on the pasteboard as the `NSFilenamesPboardType` list. `writeObjects` with several file URLs kept only the first once `osascript` exited.

Measured on an M1 with Xpra 6.5.6: text, a PNG, and a file with a folder reach the guest when its window comes forward and not before; a concealed copy stays on the host; guest text reaches the host and is not sent back; two guest files reach the host when focus leaves and are not sent back; with a second VM's window in front, the first VM's clipboard stays unchanged.

Files, which neither Xpra nor xclip carries, go through the same bridge on Windows and macOS hosts, as a tar of folders and regular files, up to 256 MB and 20000 entries; links and special files are left out.

- Host to guest: files copied in Explorer (`CF_HDROP`) or Finder (file URLs) go to `clip:files`. The agent unpacks them as the VM user into a new folder under `~/.cache/pvm/clipboard`, removing the previous copy, and `clip_files.py` owns the clipboard with them as `x-special/gnome-copied-files` (Thunar, file dialogs), `text/uri-list` (browsers, Electron) and their paths as text. xclip offers one target only, and GTK's API for several is not available from Python.
- Guest to host: when guest content reaches the host clipboard, and when focus leaves the VM's windows, the bridge opens `clipout:files`. The agent answers with a fingerprint of the files on the clipboard, by path, size and time; the bridge asks for them only when that changed, so a host copy made since is not overwritten by the same files. It unpacks them under `vms/<vm>/app/clipboard` in pvm's data, keeping only the latest copy, and puts them on the host clipboard as `CF_HDROP`, owned by a message-only window. Names Windows cannot hold, reserved device names and paths leaving the folder are skipped. Files that came from the host are not offered back.

`pvm app config <vm> --clipboard off|to-guest|to-host|both` sets the policy per VM; the default is `off`. The daemon refuses `clip` streams unless the policy allows host to guest, and `clipout` streams unless it allows guest to host.

## Drops

Xpra uses one setting for both directions of file transfer. The server always accepts uploads (`--file-transfer=yes --open-files=no --file-size-limit=100M`), and the client decides:

- `--drop off` (default): the client runs with `--file-transfer=no`, so drops do nothing and files the guest sends are refused.
- `--drop on`: the client runs with `--file-transfer=ask`. Files dropped on a VM window upload into `~/Downloads` in the VM and are never opened. A file the guest sends waits for the user to accept it in a host dialog.

A dropped file lands in the VM's download folder, not in the application under the pointer; Xpra does not support that yet. Dragging out of the VM is not supported.

## Commands

```bash
pvm app dev1 -- gedit                      # an X11 program
pvm app dev1 https://mail.example.com      # a web app; --kiosk for full screen
pvm app dev1 --name notes --no-attach -- gedit notes.txt
pvm app ls [dev1]
pvm app attach dev1                        # reopen the windows after closing the client
pvm app stop dev1 notes | --all
pvm app config dev1 --clipboard both --drop on --audio both
```

Closing a host window closes that app in the guest. Quitting the client detaches without stopping apps. `pvm stop` and `pvm rm` stop the VM's Xpra server first, so the client hears it shut down and closes its windows; before, it kept reconnecting with the windows left on the host. The server's unit has `KillMode=mixed`: a stop signals only the Xpra server, which says goodbye to its clients and then ends its X server. With the default, the X server got the signal too and went first, the Xpra server died on the X error, and clients saw a lost connection and retried for 20 seconds. That was measured with the Linux client on WSL; on a native Windows host the client closed within 5 seconds of `pvm stop` or `pvm app stop` with either kill mode, for a reason not looked into. A VM restart ends its apps; `pvm app ls` reports them as exited once.

## Desktop window

`pvm desktop --modern` shows the VM's XFCE desktop in one Xpra window on the host. A second Xpra server runs in desktop mode (`start-desktop`) on `:101`, as the user unit `pvm-xpra-desktop`, with the app server's options and `xpra-start.py`, `--start-child=startxfce4 --exit-with-children=yes` and `--resize-display`, so that the window's size is the desktop's. Its socket is `$XDG_RUNTIME_DIR/pvm/xpra-desktop.sock`, and the daemon's listener reaches it through the stream target `xpradesk:<uid>`. Xpra starts a D-Bus session of its own for the display, as the VNC desktop's `startxfce4` did, apart from the app server's. The client takes the VM's app settings, and `pvm app config` reopens a connected desktop window as it does the app windows.

- Clipboard: the bridge serves the desktop's display through the targets `clip:<kind>:desktop` and `clipout:files:desktop`, which the agent maps to `:101`. On Windows it took the foreground window for the VM's by the suffix ` [<vm>]` of its title, which the desktop window lacks; it now takes the client's own windows by process id, as on macOS. Content any Xpra client of the VM put on the host clipboard still counts as the VM's: the clients pass it to their servers and take the clipboard back, the other client possibly last.
- Input method: the image's XFCE autostart ran `ibus-daemon -drx`, whose `-r` replaced the ibus Xpra starts with pvm's engine, and whose panel then set `xkb:us::eng`. The autostart now leaves out sessions with `XPRA_SESSION_DIR`; `--modern` rewrites a user's autostart file that is still the image's.
- Logging out ends `startxfce4`, so the server, and the client with it; the next `pvm desktop --modern` starts a new session. `pvm desktop --stop`, `pvm stop` and stopping the daemon stop the server, which closes the client. The daemon stops every VM's Xpra servers before any VM, as they are reached through the gateways, which stop with the VMs; a server left running had its clients reconnecting.
- The noVNC desktop and this one can run at once, as two XFCE sessions of the same user. TigerVNC 1.15 reads its files from `~/.config/tigervnc` and moves `~/.vnc` there only while that does not exist, so the noVNC desktop's password went unread and `vncserver` asked for one; pvm now names its password and startup files on the command line.
- Snap apps: snapd tracks every app it starts in a scope of the user's systemd manager, which it asks for over the session bus. Both desktops have a session bus of their own, which has no systemd manager, so a snap app, Ubuntu's Firefox included, failed with `cannot track application process`, and from the menu without a word. Sharing the user bus instead would put the desktop's single-instance services on the app display: on that bus `pvm app` already owns `org.xfce.Thunar` and `org.freedesktop.IBus` for `:100`, and only one XFCE session manager, panel and desktop can own their names. Mozilla's deb was tried before and did not stay: unattended-upgrades, which looks only at Ubuntu's archives, put Ubuntu's package, and with it the snap, back over it. So snap apps stay `pvm app` only, and say so: the desktops mark their sessions with `PVM_DESKTOP=1`, and a guard in front of `/usr/bin/snap` (dpkg-divert, so snapd's upgrades keep it) shows a GTK dialog with the `pvm app` command when a snap app starts on a session bus that is not the user bus. Measured in img2 (noVNC) and e2e2 (`--modern`): the menu's `/snap/bin/firefox`, `firefox` in a terminal, `snap run firefox` and the web browser helper showed the dialog; `snap list` in the desktop, `pvm app firefox`, snap outside the desktops, and reinstalling snapd were unaffected.

Measured in e2e img2 (golden ubuntu 26.04 v2, Windows host): the window shows the desktop about 15 s after the command; resizing it to 1400x900 made the display 1382x853; text and files copied in the desktop reached the host and host text reached it; typing reached a GTK entry through ibus with pvm's engine active; sound reached the client; the client closed on logout, `--stop`, `pvm stop`, and when the daemon stopped, and reconnected after the daemon was killed and restarted. Host input method text (Chinese) into the desktop was not tried.

## Touchscreen

Stock Xpra 6.5.5 on Windows does not handle `WM_POINTER*` or touch events, so direct finger input falls through `DefWindowProcW` into legacy mouse events (dragging selects text instead of scrolling). On the guest side, `Xtigervnc` normally exposes XInput 2.4 with `Virtual core XTEST pointer` only (no `XITouchClass`), so apps never activate native touch scrolling or text-selection handles.

To give every X11 app (including strictly confined snaps such as Ubuntu's Firefox) true multitouch, `pvm` runs `Xtigervnc` in both GPU and software modes whenever `Xtigervnc` is installed (falling back to `Xvfb` only if absent) and preloads `internal/daemon/xinput/pvm_xinput.c` (compiled once by `gcc` into `~/.cache/pvm/pvm-xinput-<arch>.so` and cleared from `LD_PRELOAD` in its constructor so child processes stay clean). On the X server's first `epoll_wait`, it registers a virtual XInput 2.2 `XIDirectTouch` device (`"PVM Touchscreen"`, 16 contacts, absolute axes `[0..65535]` plus `Abs MT Touch Major` contact diameter) and a relative smooth-scroll slave pointer (`"PVM Smooth Scroll"`, `SetScrollValuator` vertical/horizontal axes with `120.0` increment, fed by `op=5`) over a private `0600` Unix datagram socket (`$PVM_TOUCH_SOCK`). Because `Xtigervnc` does not update `screenInfo.{x,y,width,height}` on RandR screen resizes, `pvm_xinput.c` validates the LP64 `ScreenInfo` layout at startup and keeps desktop bounds synchronized from live `ScreenRec` dimensions before scaling contacts. It also installs an `XACE_RECEIVE_ACCESS` hook (`XaceHooks[6]`) that drops redundant pointer-emulated `XI_Motion` (`XIPointerEmulated`) and synchronous touch-dispatch `MotionNotify`/`EnterNotify`/`LeaveNotify`/`XI_Enter`/`XI_Leave` events only for Chromium/Electron clients (identified via `GetClientPid`/`GetClientCmdName` and `/proc/<pid>/exe` markers), working around Chromium/Electron `< M160` omitting `SlavePointer` touchscreens from `TouchFactory::touch_device_lookup_` while leaving GTK3 clients (such as Thunar) with intact pointer-emulated motion. Smooth-scroll packets (`op=5`) are flushed outside `g_in_touch_dispatch` so legacy scroll delivery is never suppressed. `xpra_start.py` advertises `"pvm.touch": true` in its hello capabilities when that socket exists, handles `"pvm-touch"` packets (converting `0.01 px` fixed-point coordinates to normalized `[0, 1)` against live display dimensions, panning inside mapped non-passthrough `override_redirect` popup menus via `"PVM Smooth Scroll"` with inertial coast so menu items are not accidentally toggled on finger lift, dismissing open popup menus via synthetic `NotifyGrab`/`NotifyUngrab` on the first outside tap while preserving underlying selection handles, synthesizing `Button 3` on a stationary `550 ms` hold for non-web/legacy X11 apps such as Thunar before ending the touch so multi-file selections stay intact and retrying once if no menu opens until `XI_TouchEnd`, raising `Net/DoubleClickDistance` to at least `24` in XSETTINGS, suppressing `Control_R` cursor nudges during touch selection, and sending `op=4` reset on client disconnect), exports `"pvm-pass-input"` metadata for empty-`ShapeInput` X11 windows so Windows makes them `WS_EX_LAYERED | WS_EX_TRANSPARENT` click-through, and launches Chromium/Electron apps with `--touch-events=enabled --touch-selection-strategy=direction --enable-features=TouchTextEditingRedesign` and Firefox web apps with `layout.accessiblecaret.enabled_on_touch` and `layout.accessiblecaret.use_long_tap_injector`. For all Firefox profiles (including Ubuntu's snap via its `etc-firefox` plug and Debian's `firefox-esr`), the server script also installs `/etc/firefox/policies/policies.json` (and `/etc/firefox-esr/policies/policies.json` when present) setting default `dom.w3c_touch_events.enabled`, `layout.accessiblecaret.enabled_on_touch`, and `layout.accessiblecaret.use_long_tap_injector`, while app and desktop units pass `MOZ_USE_XINPUT2=1`.

The Windows installers add `xpra/client/gui/pvm_touch.py` next to `window_base.py` (`script/windows/xpra-patch`). It registers a `Win32Hooks` handler for client-area `WM_POINTERDOWN`, `WM_POINTERUPDATE`, `WM_POINTERUP` and `WM_POINTERCAPTURECHANGED` only (`PT_TOUCH` == 2), suppresses touch-promoted Win32 mouse messages (`MI_WP_SIGNATURE | 0x80` and active-touch `WM_MOUSEMOVE`), widens bottom-right/bottom-left `WM_NCHITTEST` diagonal resize corners (plus a small touch-context triangle inside the bottom client corners when a window sits flush against the taskbar), aligns `override_redirect` popup Z-order with the owner PVM window (`GWLP_HWNDPARENT` without global `WS_EX_TOPMOST` unless the owner is `keep-above`, placed below any covering host window via `GW_HWNDPREV` and `WM_WINDOWPOSCHANGING`), and automatically clamps normal resizable windows larger than the host monitor `rcWork` (minus visible DWM frame chrome, respecting `minimum-size`) on initial map, server resize, and `WM_DISPLAYCHANGE`/`WM_DPICHANGED`/`WM_SETTINGCHANGE`. Mouse, precision touchpad, stylus (`PT_PEN`) and non-client window chrome (titlebar drag, resize borders, window buttons) return `None` and go straight to Windows untouched. On `WM_POINTERDOWN`, override-redirect popup windows get `WS_EX_NOACTIVATE` and `PA_NOACTIVATE`/`MA_NOACTIVATE` so tapping floating menus never steals Win32 focus. Both `NativeTouchForwarder` and the fallback `TouchController` (plus the popup Z-order, corner resize, and workarea-clamping helpers) are pure Python and unit-tested in `script/windows/xpra-patch/test_pvm_touch.py`:

- `--touch scroll` (default, via `PVM_TOUCH`):
  - When the server advertises `"pvm.touch": true`, `NativeTouchForwarder` streams contacts in real time as `"pvm-touch"` packets (`op` `1=begin`, `2=update`, `3=end`, `4=reset`), suppresses sub-slop `op=2` jitter (fixing GTK3 tab taps), zeroes the horizontal offset on vertical-breakout updates (so `GtkScrolledWindow` claims vertical scrolling before `GtkTextView` claims drag-selection), and snaps nearby double-taps within `max(24 DIP, double_click_dist)` to the first tap coordinates. Apps provide native 1:1 continuous scrolling, pinch-zoom, teardrop text-selection handles with floating Copy/Select All menus, and long-press context menus.
  - On `Xvfb`-only guests without `"pvm.touch"`, `TouchController` falls back automatically to client-side natural panning (`Button 4/5/6/7`, `~42 DIP` per step, 60 Hz exponential coast), 250 ms hold-drag / double-tap-drag, 550 ms hold or two-finger tap right-click, and two-finger pinch-to-`Ctrl+wheel` zoom.
  - `SetWindowFeedbackSetting` disables Windows' conflicting press-and-hold visual ring delay on the window when supported.
- `--touch mouse`: returns `None` from the `WM_POINTER*` hook so finger input falls through to legacy left-button drag (useful for drawing canvases).
- `--touch off`: swallows client-area `PT_TOUCH` (`0`) without sending guest events.

To avoid popping up the Windows touch keyboard for mouse clicks, stylus taps or focus changes, `xpra_start.py` sends window metadata `pvm-ime` `(editable, seq)` gated on an active caret (`do_set_cursor_location` with `w >= 0` and `h > 0`, cleared on `do_focus_in`, `do_focus_out`, `do_disable`, `h <= 0`, or an uneaten `Control_R` nudge) and re-confirms it `110 ms` after a left-button release or a single-finger native touch tap (bumping `seq` so tapping an already-focused text field after dismissing the keyboard still notifies the client). On Windows, when a `PT_TOUCH` tap was recorded within the last `450 ms`, the host is in tablet/slate posture (`SM_CONVERTIBLESLATEMODE == 0`) or `EnableDesktopModeAutoInvoke == 1`, and no uncloaked large `IPTip_Main_Window`, `TextInputHost.exe` or `TabTip.exe` `CoreWindow` is currently visible, `pvm_touch.py` invokes COM `ITipInvocation::Toggle(GetDesktopWindow())` (falling back to `TabTip.exe`).

## Not done

- Linux hosts: the clipboard bridge carries text only, reads the host clipboard with `xclip` or `wl-paste` every 300 ms while a VM window is in front, sends guest text that Xpra put on the host clipboard back to the guest, ignores password managers' markers, and carries no files. Not run end to end.
- WSL2 backend: not supported.
- Drops into a specific application, and dragging out of the VM.
- Firefox memory caps per web app.
- A video encoder for video. In a 4-vCPU VM without AVX, a 2560x1440 fullscreen animation went out at 10 to 15 frames a second as rgb24 or jpeg, 4 with x264 (165 ms a frame) and 3 with openh264, and `--video-scaling` did not shrink it.

# Roadmap

Planned work for the next release of this fork. Items move to the release notes once they ship; the Roadmap sections of README.md and README.zh-CN.md list the next few in one line each and are updated in the same release.

## High priority

Next in line, each written to be picked up on its own.

- **`pvm app`: Xpra encoding speed.** Measured on WHPX with PerfVM (AVX2), Xpra 6.5.6 and the Windows client, software drawing is no longer the main bottleneck in most apps; latency and stutter come primarily from per-frame pixel encoding, especially now that default `--scale 1` renders native HiDPI frames in the guest (`2.2-3.5 Mpx`, `9-14 MB` raw `BGRX` per frame) while treating same-host delivery like a bandwidth-constrained remote link. Proposals in recommended landing order (quick-win `xpra_start.py` / flag changes first, then app compositing, then zero-encoding shared memory), measured and adopted one at a time:
  1. *Enable `scroll` encoding.* Add `scroll` to `--encodings` (`internal/daemon/app.go`) and benchmark Xpra's line-hash scroll detection under PerfVM AVX2 so scrolling sends motion vectors (`BitBlt` on the client) for the 85-95% shifted region and encodes only the newly exposed 5-15% edge strip instead of re-encoding the full window.
  2. *Drop `webp` from lossy fallback.* Remove `webp` from `--encodings` and keep `jpeg` (`libjpeg-turbo` with AVX2) as the only lossy picture fallback, avoiding 55-65 ms `webp` encode spikes on mixed-content windows that inflate Xpra's adaptive `batch_delay`.
  3. *Send native `rgb32` (`BGRX` + `lz4`) instead of `rgb24`.* Opaque X11 windows report `image_depth == 24` even though XShm pixels are 32-bpp `BGRX`, so `xpra_start.py` picks `rgb24` and pays a full-frame `BGRX -> RGB24` repack on the server plus an `RGB24 -> BGRX` unpack in the Windows GDI/Cairo (`--opengl=no`) client before frame acknowledgement; benchmark `rgb32` directly (`lz4` compresses the constant padding byte nearly for free over the 171 MB/s `pvm.stream`).
  4. *Widen `_RGB_GOOD_RATIO` (`0.25 -> ~0.40-0.45`) and streamline `_lz4_ratio` sampling.* Over `pvm.stream` (171 MB/s), sending mixed text-and-image updates as `lz4`-compressed `rgb` up to ~0.40-0.45 ratio stays faster than lossy `jpeg` and eliminates the secondary 100-200 ms lossless auto-refresh re-encode after motion stops.
  5. *Re-evaluate PerfVM AVX2 video subregions, `jpeg` tuning, and batch-delay cap.* `--video-encoders=none` predates PerfVM AVX2; benchmark `libjpeg-turbo` quality/chroma settings and Xpra video-subregion encoding (`x264` `ultrafast` `zerolatency`, paired with a single explicit client decoder so Windows client startup does not spend 4 s probing all decoders) for uncompressible animation/video regions (`ratio > 0.50`), and cap max batch delay so isolated slow frames do not throttle subsequent interaction.
  6. *Composited scrolling in Chromium apps.* Evaluate `--enable-prefer-compositing-to-lcd-text` and guest fontconfig so Chromium scrolls by moving layers instead of repainting them.
  7. *`mmap` over `ivshmem` (follow-up with `pvm-qemu`, zero encoding).* Pixels go through shared memory (`CreateFileMapping`-backed `ivshmem-plain` in `pvm-qemu` + Xpra `--mmap`) instead of `lz4`/`jpeg` encoding and `pvm.stream`, removing image encoding altogether.

  Measure delivered fps as the window's `total_pixels` delta divided by its size (`xpra info`), plus server encode time and client ack latency, never Chromium's own frame counter. Check GPU paths with `xpra screenshot`. Keep only proposals that gain and record numbers in [docs/design/app.md](design/app.md).

- **WHPX cold-start speed on battery and balanced power plans.** Measured undocked on battery on an ASUS ROG Flow Z13 (2022) (`i9-12900H`, `whpx,kernel-irqchip=off`), cold-starting `dev1` with a stopped `pvm-gw1` took ~236 s before v1.7.0 because `startVMWithProgress` serialized `dev1` behind `pvm-gw1` (~114 s on 1 vCPU). Parallel gateway + user VM cold boot and `pvm daemon start --at-login` background `eco` gateway pre-warming shipped in v1.7.0. Remaining proposals, measured and adopted in order of payoff:
  1. *2-vCPU gateway and fewer pre-created `pcie-root-port` devices.* Give gateways 2 vCPUs instead of 1 (the Windows load scheduler still parks idle gateways in `eco` on efficiency cores) and lower default `HotplugPorts` from 64 to a practical cluster bound (such as 16) to cut `kernel-irqchip=off` PCI enumeration, zstd initramfs decompression, and `udev` coldplug contention on battery clocks.
  2. *Minimal gateway userspace.* Evaluate skipping OVMF/GRUB/heavy Ubuntu server units on `pvm-gw1` (which only runs the Linux kernel, `nft`/`ip`, and `pvm-gateway`).
  3. *Leaner guest boot services and Windows start-window priority boost.* Mask virtualization-irrelevant boot units (`multipathd`, `plymouth-quit-wait`, `sysstat`, `ModemManager`) in gateway cloud-init and golden image baking, and evaluate raising QEMU to `ABOVE_NORMAL_PRIORITY_CLASS` during `reasonStart` holds on balanced/power-saver Windows power plans.

- **Cross-VM controlled access for isolated network regions (browser MCP/CDP, VNC desktop, and scoped exec).** Some workflows in an exit-isolated VM (`dev1` on `my-exit`, running agents such as Claude Cowork or Claude Code) need to interact with sites or apps that require another network identity (such as a dedicated `direct` or domain-allowlisted VM `dev2` using the host's regional public IP) without split-tunneling `dev1`, without exposing a SOCKS/HTTP proxy across VMs (which leaks cookies, headers, and correlates both IPs in one session), and never connecting back to the host OS:
  1. *One-way grant substrate and `br0` lateral-movement guard.* Default-deny unsolicited VM-to-VM connections on the gateway bridge and broker explicit, revocable one-way grants (`source VM -> target VM`, per capability) through the host daemon over `pvm.stream` (or daemon-managed ephemeral SSH credentials with port-forwarding/`-D` disabled), so a compromised target VM cannot initiate connections back to `dev1` or the host, and revoking a grant or pausing either VM fails closed immediately.
  2. *Mode A - Structured remote browser (`browser`: Playwright MCP / controlled CDP).* Run an isolated browser instance on loopback inside the target VM (`dev2` with its own disk, cookies, timezone, locale, DNS, TLS, and WebRTC boundary) and expose a local loopback MCP / controlled browser-automation endpoint inside `dev1` (navigation, DOM snapshot, input actions, screenshots, and explicit file staging) with raw proxy primitives disabled.
  3. *Mode B - Visual remote desktop (`desktop`: loopback VNC / Computer-Use bridge).* Expose an isolated virtual X11 display in `dev2` (`Xtigervnc` on `127.0.0.1`) into `dev1` as a loopback VNC endpoint (plus an optional Computer-Use MCP wrapper for screen capture and pointer/keyboard actions) so visual agents and desktop apps transfer pixels and HID events only, never network packets.
  4. *Mode C - Scoped command execution (`exec`: least-privilege command profile).* Allow `dev1` to invoke explicitly allowlisted commands or scripts in `dev2` (stdin/stdout/stderr and exit status only, under a dedicated non-sudo account or `ForceCommand`-style argv policy, with arbitrary TCP/SOCKS forwarding refused).
  5. *CLI and PVM Desktop grant management.* Expose grant creation, inspection, audit logs, and one-click revocation in `pvm` CLI and PVM Desktop so every cross-VM capability between `dev1` and `dev2` is visible and controllable in one place.

## Planned

- **`pvm app` beyond native Windows, and input method text in programs without ibus.** WSL2 support, and the clipboard bridge on Linux hosts, which carries text only, sends guest text back to the guest and ignores password managers' markers (the macOS bridge was run end to end and fixed in v1.5.1; see [docs/design/app.md](design/app.md#clipboard)). Input method text now goes in through an ibus engine in the Xpra server; the `xdotool` fallback for programs without ibus could still lose a character from the first word. See [docs/design/app.md](design/app.md#input-methods).

- **`pvm app`: input method candidates beyond Windows.** Since v1.3.4 the candidates of a host input method open at the app's text cursor on Windows hosts. Left: the macOS and Linux clients, and a Chromium app's cursor moved without a click or a key, as by scrolling. See [docs/design/app.md](design/app.md#input-methods).

- **`pvm-exit`: after v1.5.0.**
  - A short pairing code in place of the invite string, for when there is no SSH and no safe channel for a long string: a PAKE such as SPAKE2 or CPace binds a few words read aloud to the server's fingerprint, so a guessed code allows one attempt only. Needs a vetted Go implementation.
  - Homebrew for Linux, if asked for.

- **WHPX: PerfVM, and the upstream CET fix.** Every VM on a build `pvmqemu.json` declares `whpx_avx_ok` is a PerfVM on WHPX (`perfvm: off` in `config.yaml` turns it off for all): `host,-cet-ss,-cet-ibt` with the guest kernel arg `clearcpuid=user_shstk,ibt` ([qemu-project/qemu#5031](https://gitlab.com/qemu-project/qemu/-/work_items/5031)). Left: a soak on an AMD host (phase 2c of [docs/design/qemu.md](design/qemu.md#phase-2c-v15x)); and once upstream fixes the bug, a build declaring `whpx_cpuid_cet`, on which the AVX profile needs no guest kernel args.

- **Windows CI.** The `Windows · CLI and Desktop` job runs `go vet ./...`, builds `pvm.exe` and `pvm-desktop.exe` natively, and runs the tests of every package except the Unix-only parts of `internal/cli`. Left: the rest of `cli`, which spawns itself. In `.github/workflows/installers.yml`, when `Release · Resolve Tag` is skipped, GitHub Actions does not expand the downstream matrix and renders the literal `${{ matrix.label }} · Install Script` check name; split it into explicit `Linux · Install Script` and `macOS · Install Script` jobs.

- **`pvm desktop` as a host window.** `pvm desktop --modern` opens the VM's XFCE desktop in one Xpra window on the host on `:101` next to the app display, with the VM's `pvm app config` settings and host input method text; `--public` and `--open` stay with the noVNC page, which stays the default as `--legacy` ([docs/design/app.md](design/app.md#desktop-window)). Left: `--modern` as the default, PVM Desktop's desktop button, and inside a workspace, the file manager opening on the workspace folder.

- **PVM Desktop, the graphical app.** Ships on macOS, Linux, and Windows with self-update downloads, Images management, Exit protocol/speed tests, step-by-step progress/recovery views, and Windows Explorer context menu integration. Left:
  - A tray icon with VM state.
  - Screens for snapshots, port maps, mounts and logs.
  - The WSL2 backend, which today only gets an explanation page.

## Candidates

Not yet scheduled.

- **Stefan Weil's QEMU for Windows as another official build.** qemu.org links his installers next to MSYS2. Against it today: expired signing certificate, no package manager record, custom patches, and tracking major releases rather than bugfix releases. Requires changing the two-source rule in AGENTS.md and SECURITY.md.
- **UDP port maps without the gateway VM (optional).** Move UDP maps off the gateway's QEMU user network onto `pvm.stream` datagram framing to remove the 64-socket Windows QEMU limit.
- **WHPX end-to-end tests.** Create, `pvm ssh`, workspace mount and `pvm app` on a self-hosted WHPX runner (manually dispatched only, never on pull requests).
- **`pvm app`: fewer frames while the VM's windows are in the background.** The maintainer leans against doing this unless needed.

# Personal Virtual Machine

English | [简体中文](README.zh-CN.md)

pvm (Personal Virtual Machine) runs isolated QEMU VMs whose traffic leaves only through the exit you choose, and that go offline when that exit is down. One binary creates a Linux development machine with one command and routes all of its traffic through your own VPS.

## Highlights

- **A dev box in one command.** Docker, common tools, Firefox and a desktop come preinstalled. After a one-time image bake, a new VM is ready in about 30 seconds.
- **Traffic leaves only through your exit.** Route a VM through your VPS over WireGuard, Cloudflare WARP, or an imported Clash/Mihomo/Surge node. If the tunnel drops, the VM goes offline instead of using your host's connection.
- **Split routing.** Send chosen domains or networks direct or through another exit; rules apply at once.
- **Checks you can run.** `pvm check dev1` measures the real exit IP on the VM's path, and `pvm route require-check` keeps a VM offline until a check passes.
- **VM programs as host windows.** `pvm app dev1 -- gedit` opens one program as its own window on your desktop; its cookies, fingerprint and traffic stay in the VM.
- **Your project folders in the VM.** Mount a folder, keep two synced copies, or upload once and download the result.
- **Made for scripts and agents.** `--json` output, `pvm capabilities`, `pvm job` and a read-only `pvm dashboard`.
- **PVM Desktop on macOS, Linux and Windows.** Manage VMs, apps, workspaces and exits from a native window on all three desktop platforms.
- **Windows without administrator rights.** One installer brings pvm, the PVM Desktop app and the Xpra client; PVM Desktop or `pvm qemu install` then sets up QEMU.

## Installation

pvm runs on macOS on arm64, Linux on amd64, and Windows on amd64.

### Windows

1. Download `pvm_windows_amd64_setup.exe` or `pvm_windows_amd64_setup.msi` from [Releases](../../releases). To verify it first: `gh attestation verify pvm_windows_amd64_setup.exe --repo huangzheng2016/pvm`.
2. Run it. No administrator rights are needed.
3. Open **PVM Desktop** from the Start menu and set up QEMU there, or open a new terminal and run `pvm qemu install`.

Both installers put `pvm.exe` and `pvm-desktop.exe` in `%LOCALAPPDATA%\pvm`, add that folder to the user `PATH`, add a Start menu shortcut and install the Xpra client. They carry no QEMU: see [QEMU](#qemu) for the two sources. Your pvm data folder is `%USERPROFILE%\.pvm`, or `PVM_HOME`.

- Stay with the installer type you started with; each refuses to run over the other. To switch, uninstall in Settings > Apps first.
- `pvm upgrade` updates only `pvm.exe`. Run the new installer to update PVM Desktop.
- Uninstalling keeps your VMs, keys, configuration and QEMU builds under `~/.pvm`. The builds are in `~/.pvm\runtime\qemu\builds`; delete them yourself if you no longer need them.
- pvm v1.5.0 and later no longer take over the QEMU that v1.4.0 placed. If `pvm qemu ls` shows no build after an upgrade, set QEMU up again in PVM Desktop or with `pvm qemu install`, and remove the old folder with `pvm qemu gc`.

<details>
<summary>More about the Windows installers</summary>

- Files in use cannot be replaced. Interactive runs offer to close PVM Desktop and stop the daemon, which also stops running VMs; silent runs (`/S`, `msiexec /qn`) refuse, so close PVM Desktop and run `pvm daemon stop` first.
- Silent MSI install: `msiexec /i pvm_windows_amd64_setup.msi /qn`. Pass `PVMHOME=D:\pvm-home` to choose the data folder; upgrades and uninstalls reuse it.
- The last page of the `.exe` installer offers "Open PVM Desktop". The MSI has no such page.
- Uninstalling removes pvm, PVM Desktop with its shortcut and its "open at login" entry, the Xpra client and the `PATH` entry.

Known limitations:

- The prompt that offers to stop a running daemon has not been tested end to end. If it does not appear, cancel, run `pvm daemon stop`, and run setup again.
- Stopping the daemon from setup waits up to about three minutes for VMs to shut down, without showing progress.
- Setup cannot stop VMs left running without a daemon. It lists them and refuses; shut them down first.
- Antivirus software can briefly lock new files. Setup retries for 10 seconds, then stops and keeps the previous version.
- After `pvm upgrade`, Settings > Apps still shows the installer's version.

</details>

Windows has two backends, set with `PVM_BACKEND` or `backend` in `~/.pvm/config.yaml`:

- `native`: Windows QEMU with WHPX. No Windows QEMU has virtio-9p, so `/share` is off; use [workspaces](#workspaces) for host folders.
- `wsl`: commands go to `pvm` inside WSL2, with `/share`, extra mounts and KVM.
- `auto` (default): native when a native daemon runs or a native QEMU is set up, else WSL2 when pvm is installed there, else native.

Acceleration, DNS and WSL2 settings are in [SKILL.md](SKILL.md).

### macOS and Linux

Install GitHub CLI (`gh`), then:

```bash
curl -fsSL https://raw.githubusercontent.com/huangzheng2016/pvm/master/scripts/install.sh | sh
```

The script installs `pvm` to `~/.local/bin` (`INSTALL_DIR` changes it). It checks the checksum and the GitHub build attestation before replacing anything, and keeps the previous version. The attestation lookups are anonymous; when a shared address has used up GitHub's hourly limit for them, set `GH_TOKEN` to a GitHub token. Then it sets up QEMU as `PVM_QEMU` says: `project` (the default) runs `pvm qemu install -y`, `official` runs `pvm qemu use official -y` with the QEMU you installed from Homebrew or your distribution, and `none` only prints those commands. If QEMU setup fails, pvm stays installed and the script exits non-zero. It installs v1.4.0 and later; for an older `TAG`, it prints the URL of that version's own script.

### Quickstart

The daemon starts on demand. The first `create` downloads and bakes an image, which takes about ten minutes once.

```bash
pvm create --image ubuntu:26.04 --name dev1 --user dev
pvm ssh dev1
pvm desktop dev1
pvm map dev1 8080:80
pvm exit add-warp my-warp
pvm route dev1 --via my-warp
```

`pvm list` shows each VM as `stopped`, `starting` (with its stage), `ready` or `failed`. `pvm image default ubuntu:26.04` lets later creates leave out `--image`; `pvm image list`, `pvm image rm`, and `pvm image prune` inspect and reclaim cached base and golden images while refusing to delete images still backing a VM.

## Features

### Exit routing that fails closed

Register an exit and route the whole VM through it. TCP, UDP and ICMP go through WireGuard over UDP or TCP. If the tunnel goes down, traffic is dropped, never sent through the host.

```bash
pvm exit add my-exit --server vps.example.com:18443 --token YOUR_TOKEN   # your own VPS
pvm exit add-warp my-warp                                                # Cloudflare WARP, nothing to deploy
pvm exit import my-sub --file clash.yaml --select NODE                   # a Clash/Mihomo/Surge node
pvm exit import my-sub --subscription - --select NODE < link.txt         # from a subscription link, updated daily
pvm exit test my-sub                                                     # each node: TCP latency + UDP (add --speed for bandwidth)
pvm exit set my-sub --chain RELAY,NODE                                   # switch node or chain
pvm route dev1 --via my-exit
pvm route default --via my-exit                       # every VM without its own route
pvm route dev1 --via noexit                           # no external network; SSH and maps stay up
pvm route dev1 --via default                          # follow the cluster default again
pvm route group create work-rules                     # named split-rule group (unmatched traffic is blocked)
pvm route group add work-rules direct --domain-suffix example.com
pvm route group add work-rules proxy --domain-suffix example.net --via noexit
pvm route group add work-rules proxy --any --via my-exit
pvm route dev1 --via work-rules                       # attach to one VM (or `pvm route default --via work-rules` for VMs following default)
pvm route ls
```

`direct`, `noexit` and `default` are route names, not exits, and no exit can take them. Split routing uses named rule groups; setting `pvm route default --via <group>` applies that rule group only to VMs following the cluster default, and any traffic unmatched by a rule group's rules is blocked. Only explicit `direct` and `internal` rules bypass the exit. Direct-routed VMs cannot reach the host LAN unless a rule allows it. To run your own exit, see [Deploy an exit on a VPS](#deploy-an-exit-on-a-vps).

### Checks and automation

- `pvm check dev1` samples the public exit IP on both the VM and gateway paths and cross-checks blocked probes against the gateway's counters.
- `pvm route require-check dev1` keeps a VM offline until a check passes, then holds it to a 90-second lease that the daemon renews; if the daemon goes away, the VM goes offline. `pvm exit set my-exit --ip-mode static` cuts an exit whose IP or region changes.
- `pvm route pause` and `resume` cut and restore a VM's external traffic.
- Read-only commands take `--json`; `pvm capabilities` describes the contract offline; `pvm job` follows long operations.
- `pvm dashboard` serves a read-only status page on loopback; `pvm diag` writes a redacted diagnostic zip.
- `pvm audit dev1 --privacy`, `pvm doctor` and `pvm route explain dev1 example.com` inspect the local setup without network probes.

### Apps as host windows

`pvm app` shows single programs or web pages from a VM as host windows through [Xpra](https://xpra.org). The host needs the Xpra 6.5 client, which the Windows installers include; on Linux, pin xpra.org's repository to 6.5, as `pvm skill` shows.

```bash
pvm app dev1 -- gedit
pvm app dev1 https://mail.example.com --kiosk
pvm app config dev1 --clipboard both --drop on --audio both
pvm app source sync
pvm app install dev1 claude-code codex claude-desktop
pvm app upgrade dev1 --all
pvm app ls
pvm app stop dev1 --all
```

- **Clipboard and drops** are off until enabled per VM. Host content enters the VM only while one of its windows is in front, and never content that password managers mark as excluded.
- **Input methods**: text from a host input method, such as Microsoft Pinyin or the emoji panel, reaches the app.
- **Sound** plays on the host; `--audio both` also lends the VM the microphone.
- **Speed**: `--render-cpus N` limits the renderers of Chromium and Electron apps (2 by default), `--gpu gl` has them draw on the VM's virgl GPU, with less CPU but fewer frames reaching the host (the default, `off`, draws in software), and `--scale 1.25|1.5|2` draws fewer pixels in the VM. `--motion reduce|full|system` sets whether apps animate: reduce drops sliding and zooming, system follows the host's own setting, and the default reduces on the slower compatible CPU of Windows and follows the host on a PerfVM.
- **Keyring**: `--keyring host` encrypts the VM's login keyring with a password kept on the host, so apps such as Claude Desktop stay signed in. The default, `off`, leaves it to the VM.
- **Notifications**: `--notifications on` forwards guest desktop notifications to the host OS notification center, prefixed with `[<vm>]` (default `off`).
- **Passkeys**: `--passkeys host` exposes a per-VM virtual FIDO2/WebAuthn authenticator backed by an encrypted vault on the host, requiring host OS verification (Windows Hello, Touch ID, or confirmation dialog) on every registration and sign-in. Default is `off`.
- **Catalog & plugins**: `firefox`, `gedit`, and `thunar` are built into `pvm`; vendor apps (`claude-code`, `claude-desktop`, `codex`, and third-party plugins) are distributed as signed `.pvmapp` plugins from subscribed index sources (`official` by default, verified with OpenSSH `SSHSIG` ECDSA P-384 + SHA-256). Manage sources and plugins with `pvm app source` / `pvm app plugin`, install with `pvm app install`, and explicitly upgrade inside a VM with `pvm app upgrade`; all guest package downloads leave strictly through the VM's exit. See [docs/plugin-spec/v1.md](docs/plugin-spec/v1.md).

Changes made with `pvm app config` apply to open windows at once. See [docs/design/app.md](docs/design/app.md).

### Desktop

`pvm desktop dev1` opens the VM's XFCE desktop in one window on the host through Xpra (the default; `--modern` is accepted as an alias), with the VM's `pvm app config` settings for the clipboard, file drops and sound, and the host input method. Resizing the window resizes the desktop; run from inside a workspace, it also opens the file manager on the workspace folder.

`pvm desktop dev1 --legacy` opens the same desktop in a browser tab through noVNC on a loopback URL (`--open` opens the browser; `--public` listens on all interfaces and still requires the VNC password). `pvm desktop dev1 --stop` stops either.

Snap apps, such as Ubuntu's Firefox, cannot start in either desktop; trying shows a dialog that names the `pvm app` command to use instead.

### Workspaces

A workspace binds a host folder to one VM at `/workspace/<id>`:

- `mount`: one shared copy (9p, or reverse sshfs on native Windows). File watchers need polling, such as `CHOKIDAR_USEPOLLING=1`.
- `sync`: a copy on each side; `push` and `pull` move changes and stop on conflicts.
- `copy`: upload once, then download the result with `clone`.

```bash
cd ~/src/web
pvm workspace create web dev1 --mode sync
pvm ssh 'npm install && npm test'
pvm workspace pull web
```

Uploads skip `.gitignore` matches and `node_modules`; `.pvmignore` adds rules. pvm refuses to share your home folder, a file system root, its own data folder, or folders with credentials such as `.ssh`, `.aws` or `.env` (`pvm mount --allow-sensitive` overrides this). `pvm workspace rm` never deletes host files. See [docs/design/workspace.md](docs/design/workspace.md).

**The VM name can be left out.** Inside a workspace folder, `pvm ssh`, `pvm exec`, `pvm app` and `pvm map` use the workspace's VM, and `pvm ssh`, `pvm app` and (outside Windows SFTP workspaces) `pvm exec` start in the matching folder. Symbolic links such as `/tmp` on macOS resolve to the same workspace. Elsewhere they use the VM set with `pvm default dev1`, else the only VM. At a terminal, pvm asks before starting a stopped VM.

### PVM Desktop

A native desktop window for the common tasks on **macOS**, **Linux** and **Windows** (native backend). Install it from `pvm_desktop_darwin_arm64.dmg` (`PVM Desktop.app`, which also bundles the matching `pvm` CLI), `pvm_desktop_linux_amd64.deb` / `.tar.gz`, or the Windows installers.

- **Apps**: the graphical programs of every VM in one grid, with favorites, recently used and a search; a stopped VM starts first. One-click shortcuts on the Desktop or in the app menu (`Start menu`, `Applications` or `~/.local/share/applications`) launch an app or desktop directly.
- **VMs**: state and startup stage; start, stop, delete, resize; open a terminal, an app or the file manager. Each VM has its own page with a snapshot, port maps, mounts, installed apps and the QEMU build.
- **Create**: a new VM with its size, exit, app settings and apps to preinstall.
- **Exits**: the exits and the default exit; per exit its connection, a test, time zone and locale, IP drift protection and a WireGuard config for another device; import a Clash or Mihomo config; edit the routing rules and see where a VM's traffic to a domain goes.
- **Workspaces**, **QEMU**, **Diagnostics** (`pvm doctor`, `pvm check`, `pvm audit` and a redacted diagnostic zip) and **Settings** (language, light or dark, default VM, start at login, and the update notice).

Every change runs the `pvm` CLI with an argument array, so the app can do nothing the CLI cannot. When launched from the Finder, Dock or a desktop menu it recovers your login shell's `PATH`, then finds `pvm` next to the app bundle, in `~/.local/bin`, `/opt/homebrew/bin`, `/usr/local/bin` or on `PATH` (`PVM_BINARY` overrides). It uses the system's webview: WKWebView on macOS, WebKitGTK 4.1/4.0 on Linux, and Microsoft Edge WebView2 on Windows. See [docs/design/gui.md](docs/design/gui.md).

### Power and starting at sign-in

On Windows the daemon schedules every running VM and gateway by load. An idle one runs in **eco**: its vCPUs on the efficiency cores of a hybrid CPU, under Windows' power saving, and QEMU's 1 ms timer requests ignored, which takes an idle VM's QEMU from about a quarter of a core to under a tenth. A VM that is busy, that just had an app, the desktop or a command opened, or that you are typing into over `pvm ssh` or one of its windows runs in **perf**: its vCPUs on the performance cores, at full speed. It returns to eco after a minute of idle. `pvm ls` shows the mode in its POWER column, and only VMs out of eco keep the host awake. `pvm power off` (or `power: off` in `~/.pvm/config.yaml`) runs every VM at full speed.

In both modes QEMU's own threads, which carry the disk, the network and the streams of `pvm ssh` and `pvm app`, run ahead of its vCPUs, so a busy VM keeps answering. `pvm ssh` reaches a VM over its `pvm.stream` channel instead of through the gateway: keystrokes echo in about 3 ms instead of 23. On Windows, idle vms give the memory they freed back to Windows on pvm-qemu `11.1.3-pvm3` and later; older builds cannot, and run without the balloon's free page reports, which froze the whole guest for seconds while its memory churned.

`pvm autostart dev1 on` starts a VM when the daemon starts at sign-in, in eco until it is ready; `pvm autostart` lists them. The sign-in service of `pvm daemon install` starts them; on Windows the daemon updates a task from an earlier version by itself.

### Architecture

The host `pvm` binary is the CLI and the daemon, and also runs as the VPS exit agent. VMs run a separate small guest agent. A managed gateway VM provides DNS, routing, the WireGuard tunnels and the kill switch.

```text
Control: pvm CLI -> pvm daemon -> gateway VM and dev VMs
Data:    dev VM -> gateway VM -> WireGuard tunnel -> exit on VPS, Cloudflare WARP or Mihomo node -> Internet
```

## QEMU

pvm runs QEMU only from the build you select with `pvm qemu`, by absolute path. It never searches `PATH` and never switches builds on its own. There are two sources:

- **Project build**: built from QEMU's signed source by [pvm-qemu](https://github.com/BitterOrange/pvm-qemu), with the complete source in each release. pvm installs it only when its SHA-256 matches a digest pinned in the pvm release. These are not official QEMU releases.
- **Official build**: your platform's own QEMU: Homebrew on macOS, your distribution's packages on Linux (8.2 or newer), or MSYS2 UCRT64 on Windows.

```bash
pvm qemu                    # builds, the default and the recommended pin
pvm qemu install -y         # the recommended project build
pvm qemu use official       # Homebrew, your distribution or MSYS2
pvm qemu check --default    # exit 0 ok, 3 not set up, 1 failing
pvm qemu gc -y              # remove folders left by older versions
pvm qemu use official --vm dev1   # pin one stopped VM; "default" follows the default again
pvm qemu use --vm dev1 --virgl    # Windows: a virgl GPU for one VM, a running one from its next start; --no-virgl removes it
```

Every build must pass version, accelerator, device, test-start and firmware checks before first use and after its binary changes; a project build whose files changed is refused. RAM snapshots restore only into the build that wrote them. The daemon runs without QEMU and picks up a new build without a restart.

Each VM runs on the default build unless you pin it, with `pvm create --qemu <tag>|official` or `pvm qemu use ... --vm`. A pinned build that is missing or fails its checks stops that VM with an error; pvm never runs it on another build, and `pvm qemu rm` refuses a build a VM is pinned to.

On Windows (WHPX), every VM on a build this pvm validated for it (the PERFVM column of `pvm qemu ls`: the pvm-qemu builds) is a **PerfVM**: it gets the host's CPU features, AVX among them. pvm sets the guest kernel args, checks them on a restart, and restarts the VM as a PerfVM. On other builds, such as the official one, VMs run a compatible CPU without AVX. There is no per-VM switch: a VM's build decides, so `pvm qemu use <tag>|official --vm dev1` changes it. `perfvm: off` in `~/.pvm/config.yaml` is the way out if PerfVMs misbehave on your host: every VM runs the compatible CPU from its next start. A RAM snapshot restores only into the CPU it was taken with: pvm refuses to move a VM that holds one to another build, and after `perfvm: off` its restore fails until you drop it (`pvm snapshot rm dev1`).

On Windows, a VM can have a virgl GPU (off by default): `pvm create --virgl`, or `pvm qemu use --vm dev1 --virgl`, which a running VM gets at its next start. The guest's OpenGL then runs on the host's GPU, through virglrenderer and ANGLE (Direct3D 11) in QEMU, on a build that has it (the VIRGL column of `pvm qemu ls`; `11.1.3-pvm2` and later on Windows). Apps started with `pvm app` and the desktop of `pvm desktop` then run on an X server that renders OpenGL on that GPU through DRI3 (TigerVNC's Xtigervnc, which needs TigerVNC 1.14 or newer in the VM: Ubuntu 26.04 and Debian 13 have it; on an older one apps refuse to start and say how to turn the GPU off), so every X client uses it, snaps included. A VM with a virgl GPU has no RAM snapshots, as QEMU cannot save its GPU state. Chromium and Electron apps, such as Chrome, VS Code and Claude Desktop, draw on it with `pvm app config dev1 --gpu gl`, through ANGLE on the guest's OpenGL: they take less CPU, but each frame is read back from the GPU, so fewer frames reach the host than when they draw in software, the default. Limits: the guest sees OpenGL 2.1, which pvm raises to 3.3 for Chromium apps alone (WebGL 1 and 2 work in Firefox).

## Supported images and hosts

- Images: `ubuntu:26.04`, `ubuntu:24.04`, `debian:13`, `debian:12`.
- Hosts: macOS arm64, Linux amd64, Windows amd64 (native WHPX or WSL2).
- VMs use the host's architecture; there is no cross-architecture emulation. Linux arm64 builds are for VPS exits only.

## Deploy an exit on a VPS

The VPS runs `pvm-exit`, a server-only binary. One command on your host installs it over SSH, starts it and adds the exit:

```bash
pvm exit deploy my-exit --ssh root@vps.example.com
```

SSH authenticates the VPS, so the certificate fingerprint comes with a one-time invite and no token is copied by hand. With a sudo user the system service is installed; `--user-mode` installs a systemd user service with userspace NAT and no root at all; it needs lingering for that user (`sudo loginctl enable-linger USER`, once, by an administrator), or the service stops at logout.

The system service runs as the `pvm-exit` user, with `CAP_NET_ADMIN` and `CAP_NET_RAW` for kernel NAT and no capabilities for userspace NAT. Its settings are in `/etc/pvm-exit/config.yaml`. To set up the VPS yourself instead, use the `.deb` from the release (`sudo apt install ./pvm-exit_<version>_amd64.deb`) or `scripts/install-exit.sh` (it checks the release attestation with `gh`, which needs no GitHub login), then create an invite there:

```bash
sudo pvm-exit invite laptop        # prints: pvm exit add my-exit --invite pvmx1:...
```

From a host that reaches the VPS over SSH, `pvm exit invite my-exit laptop` makes the invite there and prints the `pvm exit add` line for the other computer; it remembers the SSH destination of `pvm exit deploy`, or takes `--ssh root@vps.example.com` once, and `--ttl` sets how long the invite lasts (at most 24h). PVM Desktop has the same as "Create an invite" on a pvm-exit's page.

An invite works once and expires after 15 minutes. It gives the host its own token, which can register peers but not manage the server; `pvm-exit token ls` and `pvm-exit token rm <id>` list and revoke them, and `pvm exit rm` revokes the host's own token once it has no peer left. A VPS deployed with `pvm exit-agent install` by pvm v1.4.x or earlier moves over with `pvm-exit init --migrate` (or `pvm exit deploy ... --migrate`), keeping its token, fingerprint and peers. pvm v1.5.0 no longer has `pvm exit-agent`, so migrate such a VPS before upgrading the pvm on it. [SKILL.md](SKILL.md#standard-flow-deploy-an-exit-over-ssh) has the details.

The VPS firewall must accept TCP 18443 (control), UDP 18443 (WireGuard over UDP) and TCP 18444 (WireGuard over TCP), and must forward traffic from the `pvmexit0` and `pvmexit1` devices. ufw's default `deny (routed)` blocks that forwarding; allow it, with `eth0` replaced by the internet-facing interface:

```bash
ufw allow in on pvmexit0
ufw allow in on pvmexit1
ufw route allow in on pvmexit0 out on eth0
ufw route allow in on pvmexit1 out on eth0
```

For a phone or laptop with a standard WireGuard client, `pvm exit client-config my-exit --output phone.conf` exports a profile and shows a QR code. Use one profile per device. It is a plain IPv4 full tunnel, without pvm's DNS or split routing.

## Upgrade

`pvm upgrade` verifies the release, checks that the new version accepts your QEMU, saves a recovery point, replaces the binary, restarts the daemon and starts the VMs that were running. It never changes QEMU or PVM Desktop. `pvm upgrade --rollback` goes back; `--no-backup` keeps no copy of the old binary to go back to.

Update checks are off by default; set `update_check: true` in `~/.pvm/config.yaml` to turn them on.

## Roadmap

High priority:

- `pvm app`: faster window encoding (`scroll` motion vectors, dropping `webp`, native `rgb32`, wider `lz4` lossless threshold, AVX2 video subregions, composited scrolling, `ivshmem` shared memory)
- WHPX cold-start speed on battery and balanced power plans (2-vCPU gateway with fewer pre-created PCIe root ports, minimal gateway userspace, leaner guest boot services)

Next:

- PVM Desktop: a tray icon
- `pvm desktop --modern`, the desktop as a host window, by default (1.6.x)
- `pvm app` on WSL2
- PerfVM on WHPX: a long soak on an AMD host

Details and candidates are in [docs/roadmap.md](docs/roadmap.md).

## Documentation

- [SKILL.md](SKILL.md): the full manual for people and agents; `pvm skill` prints it.
- [SECURITY.md](SECURITY.md) ([简体中文](SECURITY.zh-CN.md)): trust boundaries, credentials, images, QEMU and network checks; `pvm security` prints the English version.
- [AGENTS.md](AGENTS.md): repository map, build and test workflow, and development rules.

## Development

Builds use Go 1.27.5 and garble v0.18.0, both pinned in CI.

```bash
go install mvdan.cc/garble@v0.18.0
./script/build.sh
go test ./...
```

- On Windows, install Git for Windows, Go and garble, then run `.\script\build.ps1` from PowerShell; it writes `pvm.exe`.
- `./script/build-desktop.sh` builds PVM Desktop for the host OS (or `PVM_DESKTOP_TARGET=darwin|linux|windows`) into `dist/desktop/`, and needs Node.js 24 (plus GTK/WebKitGTK headers on Linux). `script/desktop/package-darwin.sh` and `script/desktop/package-linux.sh` assemble the DMG and `.deb`. `cmd/pvm-desktop` sits behind the `desktop` build tag, so plain `go build ./...` and `go test ./...` need neither Node.js nor GUI headers.
- Do not run the full `go test ./...` on Windows: the suite is written for Unix and many tests fail there for unrelated reasons. Run targeted tests, such as `go test ./internal/qemu -run Accel`, and the full suite on Linux, macOS or WSL2.
- No build includes QEMU. CI checks the pinned pvm-qemu builds against their releases and attestations.

## License

pvm is released under the [MIT License](LICENSE). Third-party licenses are listed in [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).

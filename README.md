<div align="center">

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/header-en-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/header-en-light.svg" />
    <img alt="Personal Virtual Machine - Native windows on your desktop. Strict exit isolation underneath." src="docs/assets/header-en-light.svg" width="640" />
  </picture>
</p>

<p align="center">
  <img src="docs/assets/hero-banner.jpg" alt="Personal Virtual Machine (PVM): Run Linux apps and AI agents in isolated QEMU VMs as native desktop windows, with fail-closed WireGuard/WARP exit routing." width="780" />
</p>

<p align="center">
  <strong>Personal Virtual Machine (PVM)</strong> runs Linux apps and AI agents in isolated QEMU VMs as native desktop windows - whose traffic leaves only through the exit you choose and goes offline the instant that exit drops.<br />
  Manage them from a cross-platform desktop app or a single CLI built for both people and AI agents.
</p>

<p align="center">
  <a href="../../releases"><img alt="Latest release" src="https://img.shields.io/github/v/release/huangzheng2016/pvm?style=flat-square&color=D97757" /></a>
  <a href="#dual-source-qemu-images-and-hosts"><img alt="Platforms" src="https://img.shields.io/badge/platforms-macOS%20arm64%20%7C%20Linux%20amd64%20%7C%20Windows%20amd64-5E5D59?style=flat-square" /></a>
  <a href="SECURITY.md"><img alt="SLSA build provenance" src="https://img.shields.io/badge/SLSA-attested%20builds-4A7C3A?style=flat-square" /></a>
  <a href="LICENSE"><img alt="MIT License" src="https://img.shields.io/github/license/huangzheng2016/pvm?style=flat-square&color=141413" /></a>
</p>

<p align="center">
  <a href="#why-pvm">Why PVM</a> &middot;
  <a href="#preview">Preview</a> &middot;
  <a href="#quickstart">Quickstart</a> &middot;
  <a href="#capabilities">Capabilities</a> &middot;
  <a href="#isolation-architecture">Architecture</a> &middot;
  <a href="#boundaries--documentation">Docs</a>
</p>

<p align="center"><strong>English</strong> | <a href="README.zh-CN.md">简体中文</a></p>

</div>

---

## Why PVM

Most workflows force an uncomfortable trade-off between **safety** and **ergonomics**: running tools directly on your host leaks your real IP and credentials when a proxy drops, while traditional VMs trap your daily apps inside a sluggish browser tab.

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM (**Personal Virtual Machine**, used throughout below) is built around three principles:

1. **Fail-closed by architecture.** Every VM routes through a dedicated managed gateway VM (`pvm-gw1`). TCP, UDP, ICMP, and Fake-IP DNS travel strictly through the exit you assign; if a tunnel drops or a check lease expires, packets are dropped at the gateway with zero fallback to your host NIC.
2. **Native windows, isolated personas.** Individual Linux apps (Firefox, Claude Desktop, VS Code, terminals) appear as independent native windows on your desktop with host IME, HiDPI scaling, audio, notifications, and per-VM FIDO2 passkeys confirmed via Windows Hello or Touch ID - while disks, cookies, timezones, and keyrings stay strictly separated per VM.
3. **Built for both humans and AI agents.** A native cross-platform <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** app guides every daily flow visually. Underneath, every action executes the deterministic `pvm` CLI with an argument array, `--json` output, `pvm capabilities`, and `pvm skill`.

| What You Care About | Running on Host + System Proxy | Traditional VM / Browser VNC | <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM |
| :--- | :--- | :--- | :--- |
| **What if the tunnel drops?** | Easily falls back and leaks your host IP / DNS | Unless you hand-write firewall lock rules | Goes offline immediately - never falls back to your host network |
| **Do multiple identities mix?** | Files, cookies, and timezones all share one OS | Separate disks, but network and timezone are manual | Separate disk, exit, timezone, locale, and login keyring per VM |
| **Does daily use feel native?** | Native host windows | Stuck inside a browser tab or full remote desktop | Browsers and editors open as individual desktop windows with host IME |
| **Can I sign in with Passkeys?** | Only by sharing your host's own credentials | Usually unavailable inside a VM | Each VM gets its own Passkeys, confirmed with Windows Hello / Touch ID |
| **Is sharing code folders safe?** | Programs can touch your entire filesystem | Easy to expose sensitive folders by mistake | Shares only chosen folders; blocks your home dir and `.ssh` / `.env` |
| **Is setup heavy or power-hungry?** | Lightest | Often needs admin rights and drains battery while idle | Double-click install without admin on Windows; parks on E-cores and returns RAM when idle |
| **Can AI agents drive it safely?** | Too much access to mess up your host OS | Lacks a clean CLI contract | First-class `--json`, `pvm check`, and `pvm skill` an agent can follow |

## Preview

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-create-en-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-create-en-light.png" />
    <img alt="PVM Desktop multi-step Create VM wizard" src="docs/assets/desktop-create-en-light.png" width="900" />
  </picture>
  <br />
  <sub><em>Horizontal multi-step Create VM wizard with exit-routed downloads and resumable background creation.</em></sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-apps-en-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-apps-en-light.png" />
        <img alt="PVM Desktop Apps workbench" src="docs/assets/desktop-apps-en-light.png" />
      </picture>
      <br />
      <sub><strong>Apps Workbench</strong> - Launch VM programs as native host windows, pin favorites, or create desktop/menu shortcuts.</sub>
    </td>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-exits-en-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-exits-en-light.png" />
        <img alt="PVM Desktop Exits and routing rules" src="docs/assets/desktop-exits-en-light.png" />
      </picture>
      <br />
      <sub><strong>Exits &amp; Failover Groups</strong> - Manage VPS exits, WARP, Mihomo subscriptions, IP drift protection, and parallel protocol tests.</sub>
    </td>
  </tr>
</table>

## Quickstart

### Option A: Paste this to your AI agent

```markdown
Install and verify PVM (Personal Virtual Machine) from https://github.com/huangzheng2016/pvm on this machine:
1. Verify the release binary with `gh attestation verify --repo huangzheng2016/pvm` (or use `scripts/install.sh` on macOS/Linux, which verifies SHA-256 and attestations automatically).
2. Read `pvm skill` before running commands.
3. Set up QEMU with `pvm qemu install -y` (ask me first if I prefer official Homebrew/distro/MSYS2 QEMU).
4. Create `dev1` using `ubuntu:26.04` and configure a starter exit (ask whether I want `pvm exit add-warp my-warp`, a VPS exit, or a Clash/Mihomo subscription).
5. Route `dev1` through that exit and run `pvm check dev1` to confirm the public exit IP and blocked-probe counters.
```

### Option B: Three steps for humans

#### Windows (no administrator rights)

1. Download `pvm_windows_amd64_setup.exe` or `pvm_windows_amd64_setup.msi` from [Releases](../../releases). Verify first if you like: `gh attestation verify pvm_windows_amd64_setup.exe --repo huangzheng2016/pvm`.
2. Run the installer. No administrator rights are required.
3. Open <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** from the Start menu to set up QEMU, or open a new terminal and run `pvm qemu install`.

Both installers place `pvm.exe` and `pvm-desktop.exe` in `%LOCALAPPDATA%\pvm`, add that folder to your user `PATH`, create a Start menu shortcut, and install the Xpra 6.5 client. They carry no QEMU (see [QEMU](#dual-source-qemu-images-and-hosts)). Your data folder is `%USERPROFILE%\.pvm` (or `PVM_HOME`).

<details>
<summary>Windows installer details, backends, and known limitations</summary>

- Stay with the installer type you started with; each refuses to run over the other. To switch, uninstall in Settings > Apps first.
- `pvm upgrade` updates only `pvm.exe`. Run the new installer (or use Settings > Updates in <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop) to update <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop.
- Uninstalling keeps your VMs, keys, configuration, and QEMU builds under `~/.pvm`. The builds live in `~/.pvm\runtime\qemu\builds`; delete them yourself if you no longer need them.
- <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM v1.5.0 and later no longer take over the QEMU placed by v1.4.0. If `pvm qemu ls` shows no build after upgrading, set QEMU up again in <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop or with `pvm qemu install`, and remove the old folder with `pvm qemu gc`.
- Files in use cannot be replaced. Interactive runs offer to close <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop and stop the daemon (which stops running VMs); silent runs (`/S`, `msiexec /qn`) refuse, so close <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop and run `pvm daemon stop` first.
- Silent MSI install: `msiexec /i pvm_windows_amd64_setup.msi /qn`. Pass `PVMHOME=D:\pvm-home` to choose the data folder; upgrades and uninstalls reuse it.
- The last page of the `.exe` installer offers "Open <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop". The MSI has no such page.
- Uninstalling removes `pvm`, <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop with its shortcut and "open at login" entry, the Xpra client, and the `PATH` entry.

Known limitations:

- The prompt that offers to stop a running daemon has not been tested end to end. If it does not appear, cancel, run `pvm daemon stop`, and run setup again.
- Stopping the daemon from setup waits up to about three minutes for VMs to shut down, without showing progress.
- Setup cannot stop VMs left running without a daemon. It lists them and refuses; shut them down first.
- Antivirus software can briefly lock new files. Setup retries for 10 seconds, then stops and keeps the previous version.
- After `pvm upgrade`, Settings > Apps still shows the installer's version.

Windows has two backends, set with `PVM_BACKEND` or `backend` in `~/.pvm/config.yaml`:

- `native`: Windows QEMU with WHPX. No Windows QEMU has virtio-9p, so `/share` is off; use [workspaces](#controlled-workspaces) for host folders.
- `wsl`: commands go to `pvm` inside WSL2, with `/share`, extra mounts, and KVM.
- `auto` (default): native when a native daemon runs or a native QEMU is set up, else WSL2 when <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM is installed there, else native.

Acceleration, DNS, and WSL2 settings are in [SKILL.md](SKILL.md).

</details>

#### macOS and Linux

Install GitHub CLI (`gh`), then run:

```bash
curl -fsSL https://raw.githubusercontent.com/huangzheng2016/pvm/master/scripts/install.sh | sh
```

Prefer a window? Grab `pvm_desktop_darwin_arm64.dmg` (bundles the matching `pvm` CLI inside `PVM Desktop.app`) or `pvm_desktop_linux_amd64.deb` / `.tar.gz` from [Releases](../../releases).

<details>
<summary>Installer script options (INSTALL_DIR, GH_TOKEN, PVM_QEMU)</summary>

The script installs `pvm` to `~/.local/bin` (`INSTALL_DIR` changes it). It checks the SHA-256 checksum and the GitHub build attestation before replacing anything, and keeps the previous version. Attestation lookups are anonymous; when a shared address hits GitHub's hourly limit, set `GH_TOKEN` to a GitHub token.

It then sets up QEMU according to `PVM_QEMU`:
- `project` (default): runs `pvm qemu install -y`
- `official`: runs `pvm qemu use official -y` using the QEMU you installed from Homebrew or your distribution
- `none`: only prints those commands

If QEMU setup fails, `pvm` stays installed and the script exits non-zero. The script installs v1.4.0 and later; for an older `TAG`, it prints the URL of that version's own script.

</details>

#### Your first VM in six commands

The daemon starts on demand. The first `create` downloads and bakes a golden image once (about 10 minutes); every VM after that is ready in roughly 30 seconds.

```bash
pvm create --image ubuntu:26.04 --name dev1 --user dev
pvm ssh dev1
pvm desktop dev1
pvm map dev1 8080:80
pvm exit add-warp my-warp
pvm route dev1 --via my-warp
pvm check dev1
```

`pvm list` reports each VM as `stopped`, `starting` (with its stage), `ready`, or `failed`. `pvm image default ubuntu:26.04` lets later creates omit `--image`; `pvm image list`, `pvm image rm`, and `pvm image prune` manage cached base and golden images while refusing to delete any image backing a VM.

## Capabilities

### Exit routing that fails closed & checks

Route an entire VM through your own VPS, Cloudflare WARP, an imported Clash/Mihomo/Surge node, or a named failover exit group. TCP, UDP, and ICMP all traverse WireGuard over UDP or TCP; if the tunnel drops, packets are dropped at `pvm-gw1` and never leak through your host.

```bash
pvm exit add my-exit --server vps.example.com:18443 --token YOUR_TOKEN   # your own VPS
pvm exit add-warp my-warp                                                # Cloudflare WARP, zero setup
pvm exit import my-sub --file clash.yaml --select NODE                   # Clash/Mihomo/Surge node
pvm exit import my-sub --subscription - --select NODE < link.txt         # daily-updated subscription
pvm exit test my-sub                                                     # parallel TCP/UDP/ICMP (add --speed for bandwidth)
pvm exit set my-sub --chain RELAY,NODE                                   # switch node or chain
pvm route dev1 --via my-exit
pvm route default --via my-exit                       # every VM without its own route
pvm route dev1 --via noexit                           # offline; SSH and port maps stay up
pvm route dev1 --via default                          # follow the cluster default again
pvm route group create work-rules                     # named split-rule group (unmatched traffic is blocked)
pvm route group add work-rules direct --domain-suffix example.com
pvm route group add work-rules proxy --domain-suffix example.net --via noexit
pvm route group add work-rules proxy --any --via my-exit
pvm route dev1 --via work-rules                       # attach to one VM (or `pvm route default --via work-rules`)
pvm route ls
```

`direct`, `noexit`, and `default` are reserved route names, not exits. Setting `pvm route default --via <group>` applies that rule group only to VMs following the cluster default, and unmatched traffic in a rule group is blocked. Only explicit `direct` and `internal` rules bypass the exit, and direct-routed VMs cannot reach the host LAN unless allowed by a rule.

- `pvm check dev1` samples the public exit IP on both VM and gateway paths and cross-checks blocked probes against gateway counters.
- `pvm route require-check dev1` keeps a VM offline until a check passes, then holds it to a daemon-renewed 90-second lease; if the daemon stops, the VM goes offline. `pvm exit set my-exit --ip-mode static` cuts an exit whose IP or region changes.
- `pvm route pause` and `resume` cut and restore external traffic immediately.
- Read-only commands support `--json`; `pvm capabilities` describes the contract offline; `pvm job` tracks long operations.
- `pvm dashboard` serves a read-only loopback status page; `pvm diag` writes a redacted diagnostic zip; `pvm audit dev1 --privacy`, `pvm doctor`, and `pvm route explain dev1 example.com` inspect local state without network probes.

### Apps as native host windows, passkeys & `.pvmapp` plugins

`pvm app` shows individual Linux programs or web pages as native windows on your desktop via [Xpra](https://xpra.org). The host needs the Xpra 6.5 client (bundled in Windows installers; pinned via xpra.org on Linux as shown in `pvm skill`).

```bash
pvm app dev1 -- gedit
pvm app dev1 https://mail.example.com --kiosk
pvm app config dev1 --clipboard both --drop on --audio both --notifications on --passkeys host
pvm app source sync
pvm app install dev1 claude-code codex claude-desktop
pvm app upgrade dev1 --all
pvm app ls
pvm app stop dev1 --all
```

- **Clipboard & multi-file/folder drops**: Off until enabled per VM. Host content enters the VM only while one of its windows is focused, and password-manager-excluded items are never sent.
- **Host IME & audio**: Text from host input methods (e.g. Microsoft Pinyin, emoji panel) reaches guest apps; sound plays on the host, and `--audio both` shares the microphone.
- **Windows touchscreen & host window integration**: `--touch scroll` (default on Windows; also `mouse` or `off`) forwards native XInput 2.2 multitouch for 1:1 continuous scrolling, pinch-zoom, teardrop selection handles, and tablet touch-keyboard invocation; popup menus align with their owner window's Z-order on the host desktop, and resizable windows larger than the host monitor workarea clamp automatically to fit.
- **Notifications**: `--notifications on` forwards guest desktop notifications to the host OS notification center with a `[<vm>]` prefix (default `off`).
- **Keyring**: `--keyring host` encrypts the VM's login keyring with a host-held password so apps like Claude Desktop stay signed in (default `off`).
- **Per-VM Passkeys / WebAuthn**: `--passkeys host` attaches a virtual USB FIDO2 authenticator (`1209:F1D0`) backed by an encrypted per-VM vault on the host. Every registration and sign-in requires host verification (Windows Hello, Touch ID, or confirmation dialog). Default is `off`.
- **Signed `.pvmapp` plugin ecosystem**: `firefox`, `gedit`, and `thunar` are built in. Vendor apps (`claude-code`, `claude-desktop`, `codex`, and third-party plugins) arrive as signed `.pvmapp` packages from subscribed sources (`official` by default, verified with OpenSSH `SSHSIG` ECDSA P-384 + SHA-256). Guest downloads leave strictly through the VM's exit. See [docs/plugin-spec/v1.md](docs/plugin-spec/v1.md).
- **Full desktop (`pvm desktop`)**: Opens the VM's XFCE desktop in one native host window via Xpra by default (`--modern` alias), inheriting `pvm app config`. Pass `--legacy` for a loopback noVNC browser tab (`--open` or `--public` with VNC password), or `--stop` to close either. Snap apps (like Ubuntu's Firefox) cannot run inside either full desktop; trying displays a dialog naming the `pvm app` command to use instead.

Changes from `pvm app config` apply to open windows immediately. See [docs/design/app.md](docs/design/app.md).

<details>
<summary>Rendering & performance tuning flags (`--render-cpus`, `--gpu`, `--scale`, `--motion`)</summary>

- `--render-cpus N`: limits Chromium and Electron renderer processes (default `2`).
- `--gpu gl`: draws Chromium and Electron apps on the VM's virgl GPU (less CPU usage, fewer frames read back to host; default `off` draws in software).
- `--scale 1.25|1.5|2`: renders fewer pixels inside the VM for smoother throughput.
- `--motion reduce|full|system`: controls guest UI animations (`reduce` drops sliding/zooming, `system` follows the host; defaults to `reduce` on the slower compatible CPU of Windows and `system` on a PerfVM).

</details>

### Controlled workspaces

A workspace binds one host folder to a single VM at `/workspace/<id>`:

- `mount`: one shared copy (9p, or reverse sshfs on native Windows). File watchers need polling such as `CHOKIDAR_USEPOLLING=1`.
- `sync`: a copy on each side; `push` and `pull` move changes and stop on conflicts.
- `copy`: upload once, then download the result with `clone`.

```bash
cd ~/src/web
pvm workspace create web dev1 --mode sync
pvm ssh 'npm install && npm test'
pvm workspace pull web
```

Uploads skip `.gitignore` matches and `node_modules`; `.pvmignore` adds rules. <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM refuses to share your home folder, filesystem roots, its own data folder, or folders containing credentials such as `.ssh`, `.aws`, or `.env` (`pvm mount --allow-sensitive` overrides). `pvm workspace rm` never deletes host files. See [docs/design/workspace.md](docs/design/workspace.md).

**Leave out the VM name inside a workspace.** Inside a workspace folder, `pvm ssh`, `pvm exec`, `pvm app`, and `pvm map` target that workspace's VM and start inside the matching folder (outside Windows SFTP workspaces for `exec`; symlinks such as `/tmp` on macOS resolve properly). Elsewhere they use `pvm default dev1`, or the sole VM.

### PVM Desktop, hybrid CPU power & sign-in autostart

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** runs natively on **macOS** (WKWebView), **Linux** (WebKitGTK 4.1/4.0), and **Windows** (Edge WebView2) and covers Apps, VMs, Create (horizontal multi-step wizard with resumable background jobs), Exits, Workspaces, Images, Plugins, QEMU, Diagnostics, and Settings. Every change runs the `pvm` CLI with an argument array, recovering your login shell's `PATH` when launched from Finder, Dock, or desktop menus (`PVM_BINARY` overrides). See [docs/design/gui.md](docs/design/gui.md).

- **Hybrid CPU scheduling (`eco` / `perf`) on Windows**: Idle VMs and gateways run in **eco** on efficiency cores with Windows power saving and ignored 1 ms timer requests (dropping idle QEMU usage from ~25% of a core to under 10%). Active VMs switch to **perf** on performance cores and return to eco after one idle minute. `pvm ls` shows the mode in `POWER`; only VMs outside `eco` keep the host awake. Disable with `pvm power off` (or `power: off` in `~/.pvm/config.yaml`).
- **`~3 ms` SSH & memory return**: `pvm ssh` traverses `pvm.stream` instead of the gateway (echo in ~3 ms instead of ~23 ms). QEMU's I/O and stream threads stay prioritized ahead of vCPUs. On Windows with pvm-qemu `11.1.3-pvm3` and later, idle VMs return freed memory to Windows.
- **Sign-in autostart & upgrades**: `pvm autostart dev1 on` starts a VM when the daemon launches at sign-in (in `eco` until ready). `pvm upgrade` verifies the release, checks QEMU compatibility, saves a recovery point, replaces `pvm`, restarts the daemon, and brings back running VMs (`--rollback` reverts; `--no-backup` omits the copy). Update checks are off by default (`update_check: true` enables them).

### Deploy an exit on a VPS (`pvm-exit`)

The VPS runs `pvm-exit`, a dedicated server-only binary. One command installs it over SSH, starts it, and registers the exit:

```bash
pvm exit deploy my-exit --ssh root@vps.example.com
```

SSH authenticates the VPS and returns its certificate fingerprint inside a one-time 15-minute invite - no manual token copying. With a sudo user, the system service is installed; `--user-mode` installs a rootless systemd user service with userspace NAT (requires `sudo loginctl enable-linger USER` once).

Create one-time invites for another machine or export a standard WireGuard profile (with QR code) for a phone or laptop:

```bash
pvm exit invite my-exit laptop                          # runs over SSH and prints the `pvm exit add` line
sudo pvm-exit invite laptop                             # directly on the VPS
pvm exit client-config my-exit --output phone.conf      # plain IPv4 full tunnel (no PVM DNS/split rules)
```

<details>
<summary>VPS service hardening, firewall (`ufw`), manual install & v1.4.x migration</summary>

- The system service runs as the `pvm-exit` user with `CAP_NET_ADMIN` and `CAP_NET_RAW` for kernel NAT, and no capabilities for userspace NAT. Settings live in `/etc/pvm-exit/config.yaml`.
- Manual install options: release `.deb` (`sudo apt install ./pvm-exit_<version>_amd64.deb`) or `scripts/install-exit.sh` (verifies release attestation with `gh`, no login needed).
- Invites expire after 15 minutes and issue a peer-registration-only token (`--ttl` up to 24h). List/revoke tokens with `pvm-exit token ls` and `pvm-exit token rm <id>`; `pvm exit rm` revokes the host's own token once no peers remain.
- VPS deployed with `pvm exit-agent install` (<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM v1.4.x or earlier) migrates with `pvm-exit init --migrate` (or `pvm exit deploy ... --migrate`), preserving token, fingerprint, and peers. Migrate before upgrading <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM to v1.5.0+.
- Open TCP `18443` (control), UDP `18443` (WireGuard over UDP), and TCP `18444` (WireGuard over TCP), and allow forwarding from `pvmexit0` and `pvmexit1`. Replace `eth0` with your public interface:

```bash
ufw allow in on pvmexit0
ufw allow in on pvmexit1
ufw route allow in on pvmexit0 out on eth0
ufw route allow in on pvmexit1 out on eth0
```

Details: [SKILL.md](SKILL.md#standard-flow-deploy-an-exit-over-ssh).

</details>

### Dual-source QEMU, images, and hosts

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM runs QEMU strictly from the build you select with `pvm qemu`, by absolute path. It never searches `PATH` and never switches builds silently.

- **Project build**: built from QEMU's signed source by [pvm-qemu](https://github.com/BitterOrange/pvm-qemu) with full corresponding source in each release; installed only when SHA-256 matches the digest pinned in this <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM release.
- **Official build**: Homebrew on macOS, distro packages on Linux (8.2+), or MSYS2 UCRT64 on Windows.

```bash
pvm qemu                           # installed builds, default, and recommended pin
pvm qemu install -y                # recommended project build
pvm qemu use official              # Homebrew, distro, or MSYS2
pvm qemu check --default           # exit 0 ok, 3 not set up, 1 failing
pvm qemu gc -y                     # remove folders left by older versions
pvm qemu use official --vm dev1    # pin one stopped VM; "default" follows default again
pvm qemu use --vm dev1 --virgl     # Windows: enable virgl GPU (or --no-virgl)
```

- **Supported images**: `ubuntu:26.04`, `ubuntu:24.04`, `debian:13`, `debian:12`.
- **Supported hosts**: macOS arm64, Linux amd64, Windows amd64 (native WHPX or WSL2).
- VMs always match the host architecture (no cross-architecture emulation). Linux arm64 builds are for VPS exits only.

<details>
<summary>Verification gates, Windows PerfVM (AVX) & virgl GPU details</summary>

Every build must pass version, accelerator, device, smoke-start, and firmware checks before first use and whenever binaries change; modified project builds are refused. RAM snapshots restore only into the build and CPU configuration that wrote them. Pinned builds that fail stop their VM with an error rather than switching builds.

On Windows (WHPX), every VM on a validated pvm-qemu build (see the `PERFVM` column of `pvm qemu ls`) is a **PerfVM** with host CPU features including AVX. Official builds run a compatible CPU without AVX. Set `perfvm: off` in `~/.pvm/config.yaml` to revert all VMs to the compatible CPU on their next start (drop any RAM snapshot first with `pvm snapshot rm dev1`).

On Windows, a VM can enable a **virgl GPU** (off by default) with `pvm create --virgl` or `pvm qemu use --vm dev1 --virgl` on builds showing `VIRGL` (`11.1.3-pvm2`+ on Windows) and images with TigerVNC 1.14+ (Ubuntu 26.04 and Debian 13). Both `--virgl` and `--no-virgl` can be run while a VM is running and take effect on its next cold start. On older images that already have `virgl` enabled, `pvm app` and `pvm desktop` fall back to `Xvfb` in software and suggest `--no-virgl`. OpenGL runs on the host GPU through virglrenderer and ANGLE (Direct3D 11); by default on Windows, QEMU and Xpra prefer the integrated GPU (`pvm host-gpu [igpu|dgpu|system]`) to avoid discrete GPU wakeup stalls on dual-GPU laptops. VMs with virgl have no RAM snapshots. Chromium/Electron apps draw on it with `pvm app config dev1 --gpu gl` (lower CPU, fewer readback frames than software default). The guest sees OpenGL 2.1, raised to 3.3 for Chromium apps (WebGL 1 and 2 work in Firefox).

</details>

## Isolation Architecture

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-en-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-en-light.svg" />
    <img alt="PVM Isolation and Fail-Closed Architecture" src="docs/assets/architecture-en-light.svg" width="960" />
  </picture>
</p>

- **Control plane**: `pvm` CLI and <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop talk to `pvm daemon` over a local socket; the daemon manages `pvm-gw1` and dev VMs.
- **Host-initiated `pvm.stream`**: carries `~3 ms` SSH, Xpra native app windows, notifications, and virtual USB FIDO2 passkey requests (`1209:F1D0`) over `virtio-serial`.
- **Fail-closed data plane**: dev VMs have no direct path to the host NIC. All traffic enters `pvm-gw1` for Fake-IP DNS, split-rule group matching, and `nftables` enforcement before leaving over WireGuard, WARP, or Mihomo.

## Boundaries & Documentation

Before relying on <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM for sensitive workloads, keep these boundaries in mind:

- **Hypervisor boundary, not magic anonymity**: VMs are isolated from the host and each other at the QEMU/kernel boundary. Browser behavior, account identifiers, and content you explicitly paste or upload remain your responsibility.
- **Host-native architecture only**: no x86/ARM cross-architecture emulation on desktop hosts.
- **Windows native vs WSL2**: native Windows WHPX has no virtio-9p (`/share`); use [workspaces](#controlled-workspaces) instead.
- **Rule groups block unmatched traffic**: unlike legacy global rules, any connection not matched by a rule group is dropped.

| What You Want to Do | Start Here |
| :--- | :--- |
| Full CLI and agent manual (`pvm skill`) | [SKILL.md](SKILL.md) |
| Threat model, credentials, QEMU & network checks (`pvm security`) | [SECURITY.md](SECURITY.md) ([简体中文](SECURITY.zh-CN.md)) |
| Build or sign `.pvmapp` plugins (OpenSSH `SSHSIG` ECDSA P-384) | [docs/plugin-spec/v1.md](docs/plugin-spec/v1.md) ([简体中文](docs/plugin-spec/v1.zh-CN.md)) |
| Explore architecture & design specs | [gui.md](docs/design/gui.md) · [app.md](docs/design/app.md) · [workspace.md](docs/design/workspace.md) · [qemu.md](docs/design/qemu.md) |
| Check roadmap and release notes | [docs/roadmap.md](docs/roadmap.md) · [docs/release-notes](docs/release-notes) |
| Contribute or review repository rules | [AGENTS.md](AGENTS.md) |

## Roadmap

**High priority:**
- `pvm app`: faster window encoding (`scroll` motion vectors, dropping `webp`, native `rgb32`, wider `lz4` lossless threshold, AVX2 video subregions, composited scrolling, `ivshmem` shared memory)
- WHPX cold-start speed on battery and balanced power plans (2-vCPU gateway with fewer pre-created PCIe root ports, minimal gateway userspace, leaner guest boot services)
- Cross-VM controlled access (`browser` Playwright MCP/CDP, `desktop` VNC, and scoped `exec` over one-way grants without split-tunneling or host exposure)

**Next:**
- <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop: system tray icon
- `pvm desktop --modern` as default host window
- `pvm app` on WSL2
- PerfVM on WHPX: long soak on an AMD host

**Recent releases** (see [Releases](../../releases) for full notes):

- **v2.0.1** (upcoming / `master`): signed `.pvmapp` plugin ecosystem (`sshsig`), named failover exit groups (`pvm exit group`) and split-rule groups (`pvm route group`), resumable exit-routed VM creation and horizontal multi-step Create wizard, per-VM Passkeys/WebAuthn (`--passkeys host`) and host notification forwarding (`--notifications on`), multi-file/folder copy and drop, `pvm image` lifecycle and parallel protocol exit tests, Windows `pvm host-gpu` iGPU preference and symmetric `--virgl`/`--no-virgl` scheduling, native Windows touchscreen support (`--touch scroll|mouse|off`) via guest `Xtigervnc` XInput 2.2 `pvm-xinput` with host popup Z-order and monitor workarea clamping, and gateway exit-tunnel teardown deadlock and New-workspace dialog fixes.
- **v2.0.0**: <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop across macOS, Linux and Windows (with self-update, Images screen, Exit tests, and Windows Explorer menu); `pvm qemu` pinned `pvm-qemu` and official QEMU selection, WHPX PerfVM AVX CPU profile, Windows `eco`/`perf` load-based power scheduling and `pvm autostart`, Windows `virgl` GPU over `Xtigervnc` DRI3, `pvm-exit` with SSH deploy and one-time invites, Mihomo subscription exits, `pvm.stream` low-latency SSH/Xpra multiplexing, `pvm workspace`, and `pvm check`/`audit`/`diag`/`doctor`/`dashboard`.
- **v1.3.x**: initial CLI, fail-closed WireGuard/WARP exit routing, golden image baking, app catalog, window scale/IME, port mapping, snapshots and clones.

## Development

Builds use Go 1.27.5 and garble v0.18.0, both pinned in CI.

```bash
go install mvdan.cc/garble@v0.18.0
./script/build.sh
go test ./...
```

- On Windows, install Git for Windows, Go, and garble, then run `.\script\build.ps1` from PowerShell to write `pvm.exe`.
- `./script/build-desktop.sh` builds <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop for the host OS (or `PVM_DESKTOP_TARGET=darwin|linux|windows`) into `dist/desktop/` and needs Node.js 24 (plus GTK/WebKitGTK headers on Linux). `script/desktop/package-darwin.sh` and `script/desktop/package-linux.sh` assemble the DMG and `.deb`. `cmd/pvm-desktop` sits behind the `desktop` build tag, so plain `go build ./...` and `go test ./...` need neither Node.js nor GUI headers.
- Do not run the full `go test ./...` on Windows: the suite is written for Unix and many tests fail there for unrelated reasons. Run targeted tests such as `go test ./internal/qemu -run Accel`, and run the full suite on Linux, macOS, or WSL2.
- No build includes QEMU. CI checks the pinned pvm-qemu builds against their releases and attestations.

## License

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM is released under the [MIT License](LICENSE). Third-party licenses are listed in [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES).

<div align="center">

<p align="center">
  <a href="https://www.star-history.com/#huangzheng2016/pvm&Date">
    <picture>
      <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/svg?repos=huangzheng2016/pvm&type=Date&theme=dark" />
      <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/svg?repos=huangzheng2016/pvm&type=Date" />
      <img alt="Star History Chart" src="https://api.star-history.com/svg?repos=huangzheng2016/pvm&type=Date" width="680" />
    </picture>
  </a>
</p>

</div>

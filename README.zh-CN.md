# pvm

[English](README.md) | 简体中文

单个二进制的个人 QEMU 开发虚拟机：一条命令创建隔离的 Linux 开发机，并让它的全部流量经由你自己的 VPS 出网。

## 亮点

- **一条命令得到开发机。** 预装 Docker、常用工具、Firefox 和桌面。首次烘焙镜像之后，新虚拟机约 30 秒就绪。
- **流量只从你的出口走。** 虚拟机可以经 WireGuard 走你的 VPS、Cloudflare WARP，或导入的 Clash/Mihomo/Surge 节点。隧道断开时虚拟机直接断网，不会改走宿主机的网络。
- **分流。** 指定的域名或网段可以直连或走另一个出口，规则即时生效。
- **可以自己检查。** `pvm check dev1` 实测虚拟机这条路径的真实出口 IP；`pvm route require-check` 让虚拟机在检查通过前保持断网。
- **虚拟机里的程序作为宿主机窗口。** `pvm app dev1 -- gedit` 把一个程序作为独立窗口显示在桌面上；它的 cookie、指纹和流量都留在虚拟机里。
- **把项目目录带进虚拟机。** 挂载目录、两边各保留一份同步，或上传一次再下载结果。
- **适合脚本和 agent。** `--json` 输出、`pvm capabilities`、`pvm job`，以及只读的 `pvm dashboard`。
- **Windows 无需管理员权限。** 一个安装包装好 pvm 和 Xpra 客户端；之后由 `pvm qemu install` 设置 QEMU。

## 路线图

已完成：

- [x] 按用户安装的 Windows 安装包（v1.1.6）
- [x] 工作区：`mount`、`sync` 和 `copy`（v1.1.7）
- [x] golden 镜像自带 Firefox 和 sshfs（v1.1.7）
- [x] `pvm app`：虚拟机里的程序和网页作为宿主机窗口（v1.2.0）
- [x] `pvm.stream` 通道，以及更快的 `pvm desktop`（v1.2.0）
- [x] 原生 Windows 上的 UDP 和 UDP 出口（v1.2.0）
- [x] Windows 安装包自带 Xpra 客户端（v1.2.0）
- [x] `pvm diag` 脱敏诊断包、日志有界轮转、挂载凭据守卫与 direct 路由宿主机局域网隔离
- [x] `--json` 输出、`pvm capabilities`、`pvm job`、就绪状态持久化（daemon 重启/宿主重启自动恢复）与 `pvm dashboard` 只读面板
- [x] `pvm check` 主动检测、出口漂移基线、可选 90 秒准入租约、DoH 主备、物理网卡绑定、Mihomo 订阅与链式代理出口
- [x] `pvm exit-agent install|uninstall`、默认镜像/默认虚拟机、已停止虚拟机询问启动、`pvm ssh-config`、端口映射走 `pvm.stream`
- [x] `pvm app` 在 macOS 和 Linux 上的宿主机到虚拟机剪贴板、更稳定的输入法输入、QMP 动态内存 balloon、golden 烘焙断点续做与可迁移 `PVM_HOME`

## 安装

pvm 支持 arm64 的 macOS、amd64 的 Linux 和 amd64 的 Windows。

### Windows

1. 从 [Releases](../../releases) 下载 `pvm_windows_amd64_setup.exe` 或 `pvm_windows_amd64_setup.msi`。如需先校验：`gh attestation verify pvm_windows_amd64_setup.exe --repo huangzheng2016/pvm`。
2. 运行安装包，不需要管理员权限。
3. 打开新的终端运行 `pvm qemu install`。

两种安装包都会把 `pvm.exe` 放到 `%LOCALAPPDATA%\pvm`，把该目录加入用户 `PATH`，并安装 Xpra 客户端。安装包不带 QEMU，两种来源见 [QEMU](#qemu)。pvm 数据目录是 `%USERPROFILE%\.pvm`，或 `PVM_HOME`。

- 一台机器只用一种安装包：两者都会拒绝覆盖另一种。要换用另一种，先在“设置 > 应用”里卸载。
- 卸载会保留 `~/.pvm` 下的虚拟机、密钥、配置和 QEMU 构建。构建在 `~/.pvm\runtime\qemu\builds`，不再需要时自行删除。
- pvm v1.4.0 起不再使用 v1.3.x 及其安装包自带的 QEMU。升级后请用 `pvm qemu install` 设置 QEMU，并用 `pvm qemu gc` 删除旧目录。

<details>
<summary>关于 Windows 安装包的更多说明</summary>

- 正在使用的文件无法替换。交互式安装会提示停止 daemon（运行中的虚拟机也会停止）；静默安装（`/S`、`msiexec /qn`）会直接拒绝，请先运行 `pvm daemon stop`。
- 静默安装 MSI：`msiexec /i pvm_windows_amd64_setup.msi /qn`。传入 `PVMHOME=D:\pvm-home` 可指定数据目录，升级和卸载会沿用它。
- 卸载会移除 pvm、Xpra 客户端和 `PATH` 条目。

已知限制：

- 提示停止运行中 daemon 的流程还没有完整测试过。如果没有出现提示，取消安装，运行 `pvm daemon stop` 后重试。
- 安装程序停止 daemon 时最多等待约三分钟让虚拟机关机，期间不显示进度。
- 没有 daemon 却仍在运行的虚拟机，安装程序无法停止。它会列出这些虚拟机并拒绝继续，请先关掉它们。
- 杀毒软件可能短暂锁定新解压的文件。安装程序会重试 10 秒，仍失败就停止并保留旧版本。
- `pvm upgrade` 之后，“设置 > 应用”里显示的仍是安装包的版本。

</details>

Windows 有两种后端，用 `PVM_BACKEND` 或 `~/.pvm/config.yaml` 中的 `backend` 选择：

- `native`：Windows 版 QEMU 加 WHPX。Windows 版 QEMU 都没有 virtio-9p，所以 `/share` 不可用；宿主机目录请用[工作区](#工作区)。
- `wsl`：命令交给 WSL2 里的 `pvm`，支持 `/share`、额外挂载和 KVM。
- `auto`（默认）：有原生 daemon 在运行或已配置原生 QEMU 时用 native，否则 WSL2 里装了 pvm 就用 wsl，再否则用 native。

加速、DNS 和 WSL2 的设置见 [SKILL.md](SKILL.md)。

### macOS 和 Linux

先安装 GitHub CLI（`gh`），然后：

```bash
curl -fsSL https://raw.githubusercontent.com/huangzheng2016/pvm/master/scripts/install.sh | sh
```

脚本把 `pvm` 安装到 `~/.local/bin`（可用 `INSTALL_DIR` 修改）。替换任何文件之前，它会校验校验和以及 GitHub 构建证明，并保留上一个版本。查询构建证明不需要登录；共享出口用完了 GitHub 每小时的匿名额度时，可以把 `GH_TOKEN` 设为一个 GitHub token。之后按 `PVM_QEMU` 设置 QEMU：`project`（默认）运行 `pvm qemu install -y`；`official` 运行 `pvm qemu use official -y`，使用你从 Homebrew 或发行版装好的 QEMU；`none` 只打印这两条命令。QEMU 设置失败时 pvm 仍保持安装，脚本以非零退出码结束。脚本只安装 v1.4.0 及以后的版本；`TAG` 更早时，它会给出那个版本自己的脚本地址。

### 快速开始

daemon 按需启动。第一次 `create` 会下载并烘焙镜像，只需一次，大约十分钟。

```bash
pvm create --image ubuntu:26.04 --name dev1 --user dev
pvm ssh dev1
pvm desktop dev1
pvm map dev1 8080:80
pvm exit add-warp my-warp
pvm route dev1 --via my-warp
```

`pvm list` 把每台虚拟机显示为 `stopped`、`starting`（附当前阶段）、`ready` 或 `failed`。`pvm image default ubuntu:26.04` 之后，创建时可以省略 `--image`。

## 功能

### 失败即断网的出口路由

注册一个 VPS 出口，让整台虚拟机经由它上网。TCP、UDP 和 ICMP 经 WireGuard（UDP 或 TCP 承载）转发；隧道断开时流量直接丢弃，不会回落到宿主机的网络。

```bash
pvm exit add my-exit --server vps.example.com:18443 --token YOUR_TOKEN
pvm route dev1 --via my-exit
pvm ssh dev1 'curl -s ipinfo.io'
pvm route dev1 --via direct
```

也可以使用 Cloudflare WARP，无需部署 VPS，也不用在虚拟机里安装任何东西：

```bash
pvm exit add-warp my-warp
pvm route dev1 --via my-warp
```

让所有未显式设置路由的虚拟机都走某个出口，并按域名或网段添加分流规则：

```bash
pvm route default --via my-exit
pvm route add direct --domain-suffix example.com
pvm route add proxy --domain-suffix example.com --via my-exit
pvm route ls
```

只有显式的 direct 和 internal 规则可以绕过所选出口。自己部署出口见[在 VPS 上部署出口](#在-vps-上部署出口)。

### 检查与自动化

- `pvm check dev1` 在虚拟机和网关两条路径上采样公网出口 IP，并用网关的计数器核对被拦截的探测。
- `pvm route require-check dev1` 让虚拟机在检查通过前保持断网，之后靠 daemon 续期的 90 秒租约维持联网；daemon 不在了，虚拟机就断网。`pvm exit set my-exit --ip-mode static` 会在出口的 IP 或地区变化时切断它。
- `pvm route pause` 和 `resume` 切断和恢复虚拟机的外部流量。
- 只读命令支持 `--json`；`pvm capabilities` 离线给出接口约定；`pvm job` 跟踪耗时操作。
- `pvm dashboard` 在本机回环地址上提供只读状态页；`pvm diag` 导出脱敏的诊断压缩包。
- `pvm audit dev1 --privacy`、`pvm doctor` 和 `pvm route explain dev1 example.com` 只检查本地配置，不做网络探测。

### 虚拟机应用作为宿主机窗口

`pvm app` 通过 [Xpra](https://xpra.org) 把虚拟机里的单个程序或网页显示为宿主机窗口。宿主机需要 Xpra 6.5 客户端，Windows 安装包已自带；虚拟机里第一次运行 app 时，会从 xpra.org 的仓库安装 Xpra 服务端。

```bash
pvm app dev1 -- gedit
pvm app dev1 https://mail.example.com --kiosk
pvm app ls
pvm app config dev1 --clipboard both --drop on --audio both
pvm app attach dev1
pvm app stop dev1 --all
```

剪贴板和拖放默认关闭，需按虚拟机单独开启。使用 `--clipboard to-guest` 或 `both` 时，宿主机内容只在该虚拟机的窗口切到前台、或窗口在前台时复制，才会进入虚拟机；被密码管理器标记为排除的内容永远不会发送。文本、图片，以及在 Windows 宿主机上的文件和文件夹，都可以双向复制粘贴。用宿主机输入法（比如微软拼音）输入的中文，或表情面板里的 emoji，也能正常输入到应用里。声音从宿主机扬声器播放；`--audio both` 还会把宿主机的麦克风借给虚拟机。

### 浏览器桌面

`pvm desktop dev1` 通过 TigerVNC 和 noVNC 在回环地址上提供虚拟机自己的 XFCE 桌面，分辨率随浏览器窗口调整。新虚拟机通过 `pvm.stream` 传输；没有该端口的虚拟机继续使用原有 gateway 映射和中继，并在重启后自动迁移。`--public` 会监听 `0.0.0.0`，但仍需 VNC 认证。

### 工作区

工作区把一个宿主机目录绑定到一台虚拟机的 `/workspace/<id>`：

- `mount`：共享一份（9p，原生 Windows 上为反向 sshfs）。文件监听需要轮询，比如 `CHOKIDAR_USEPOLLING=1`。
- `sync`：两边各一份；`push` 和 `pull` 搬运改动，遇到冲突会停下。
- `copy`：上传一次，之后用 `clone` 下载结果。

```bash
cd ~/src/web
pvm workspace create web dev1 --mode sync
pvm ssh 'npm install && npm test'
pvm workspace pull web
```

上传会跳过 `.gitignore` 匹配的路径和 `node_modules`，`.pvmignore` 可追加规则。pvm 拒绝共享主目录、文件系统根目录、它自己的数据目录，以及含 `.ssh`、`.aws`、`.env` 等凭据的目录（`pvm mount --allow-sensitive` 可覆盖）。`pvm workspace rm` 从不删除宿主机文件。详见 [docs/design/workspace.md](https://github.com/BitterOrange/pvm/blob/4e14241/docs/design/workspace.md)。

**可以省略虚拟机名。** `pvm ssh`、`pvm exec`、`pvm app` 和 `pvm map` 使用 `pvm default dev1` 设置的虚拟机，没有设置就用唯一的那台。在终端里，虚拟机没启动时 pvm 会先问你。

### 按负载调度与登录时启动

在 Windows 上，daemon 按负载调度每台运行中的虚拟机和网关。空闲时运行在**能效**模式：vCPU 放到混合架构 CPU 的能效核上，启用 Windows 节能，并忽略 QEMU 的 1 ms 定时器请求，空闲虚拟机的 QEMU 占用因此从约四分之一个核降到十分之一以下。繁忙、刚打开过应用、桌面或命令，或者你正在通过 `pvm ssh` 或它的窗口输入的虚拟机，运行在**性能**模式：vCPU 放到性能核上全速运行；空闲一分钟后回到能效模式。`pvm ls` 的 POWER 列显示当前模式，只有不在能效模式的虚拟机会阻止宿主机睡眠。`pvm power off`（或在 `~/.pvm/config.yaml` 中设置 `power: off`）让所有虚拟机全速运行。

两种模式下，QEMU 自己的线程（负责磁盘、网络以及 `pvm ssh` 和 `pvm app` 的数据流）都排在 vCPU 之前，所以繁忙的虚拟机也能及时响应。`pvm ssh` 改经虚拟机的 `pvm.stream` 通道连接，不再经过网关：按键回显从约 23 ms 降到约 3 ms。在 Windows 上，使用 pvm-qemu `11.1.3-pvm3` 及更新版本时，空闲的虚拟机会把释放的内存还给 Windows；更旧的构建做不到，因此不启用 balloon 的空闲页上报，因为这些上报曾在客户机内存频繁变动时让整台客户机卡住数秒。

`pvm autostart dev1 on` 让虚拟机在 daemon 随登录启动时一起启动，就绪前以能效模式运行；`pvm autostart` 列出这些虚拟机。由 `pvm daemon install` 安装的登录服务负责启动它们；在 Windows 上，daemon 会自动更新旧版本留下的登录任务。

### 架构

宿主机上的 `pvm` 二进制既是命令行也是 daemon，还可以在 VPS 上作为出口 agent 运行。虚拟机里运行单独的小型 guest agent。由 pvm 管理的网关虚拟机负责 DNS、路由、WireGuard 隧道和 kill switch。

```text
控制：pvm CLI -> pvm daemon -> 网关虚拟机和开发虚拟机
数据：开发虚拟机 -> 网关虚拟机 -> WireGuard 隧道 -> VPS 出口、Cloudflare WARP 或 Mihomo 节点 -> 互联网
```

## QEMU

pvm 只按绝对路径运行你用 `pvm qemu` 选定的构建，从不在 `PATH` 里查找，也不会自行换用其他构建。来源有两种：

- **项目构建**：由 [pvm-qemu](https://github.com/huangzheng2016/pvm-qemu) 从 QEMU 签名源码构建，每个发布都附完整源码。只有 SHA-256 与 pvm 发布中固定的摘要一致，pvm 才会安装。它不是 QEMU 官方发布。
- **官方构建**：本平台自己的 QEMU：macOS 的 Homebrew、Linux 发行版的软件包（8.2 或更新），或 Windows 上的 MSYS2 UCRT64。

```bash
pvm qemu                    # 已有构建、默认构建和推荐版本
pvm qemu install -y         # 安装推荐的项目构建
pvm qemu use official       # 使用 Homebrew、发行版或 MSYS2 的 QEMU
pvm qemu check --default    # 退出码 0 正常，3 未配置，1 不合格
pvm qemu gc -y              # 清理旧版本留下的目录
pvm qemu use official --vm dev1   # 固定一台已停止的虚拟机；用 default 恢复跟随默认构建
pvm qemu use --vm dev1 --virgl    # Windows：给一台虚拟机加 virgl GPU，运行中的从下次启动起生效；--no-virgl 去掉
```

每个构建在首次使用前和二进制变化后，都必须通过版本、加速器、设备、试启动和固件检查；文件被改动的项目构建会被拒绝。RAM 快照只能恢复到写入它的同一构建。没有 QEMU 时 daemon 照常运行，装好新构建后无需重启即可使用。

每台虚拟机默认使用默认构建，也可以用 `pvm create --qemu <tag>|official` 或 `pvm qemu use ... --vm` 固定到某个构建。固定的构建缺失或检查不通过时，这台虚拟机会报错无法启动；pvm 绝不换用其他构建运行它，`pvm qemu rm` 也会拒绝删除被固定的构建。

在 Windows（WHPX）上，运行在本 pvm 验证过的构建上（见 `pvm qemu ls` 的 PERFVM 列，即 pvm-qemu 构建）的虚拟机都是 **PerfVM**：它使用宿主机的 CPU 特性，包括 AVX。pvm 会设置客户机内核参数，重启一次检查参数，再以 PerfVM 重启虚拟机。在其他构建（例如官方构建）上，虚拟机使用不带 AVX 的兼容 CPU。没有单台虚拟机的开关：由虚拟机的构建决定，所以用 `pvm qemu use <tag>|official --vm dev1` 切换。如果 PerfVM 在你的主机上出问题，在 `~/.pvm/config.yaml` 里设置 `perfvm: off`，所有虚拟机下次启动时都改用兼容 CPU。RAM 快照只能恢复到拍摄时的 CPU 配置：虚拟机有快照时 pvm 拒绝把它换到另一个构建；设置 `perfvm: off` 后，快照会恢复失败，需要先删除（`pvm snapshot rm dev1`）。

在 Windows 上，虚拟机可以带 virgl GPU（默认不带）：`pvm create --virgl`，或执行 `pvm qemu use --vm dev1 --virgl`（运行中的虚拟机从下次启动起生效）。客户机的 OpenGL 随后通过 QEMU 里的 virglrenderer 和 ANGLE（Direct3D 11）在宿主机 GPU 上运行，前提是构建带有它（见 `pvm qemu ls` 的 VIRGL 列；Windows 上为 `11.1.3-pvm2` 及之后的构建）。带 virgl GPU 的虚拟机没有 RAM 快照，因为 QEMU 无法保存它的 GPU 状态。限制：客户机看到的是 OpenGL 2.1。

## 支持的镜像和宿主机

- 镜像：`ubuntu:26.04`、`ubuntu:24.04`、`debian:13`、`debian:12`。
- 宿主机：arm64 的 macOS、amd64 的 Linux、amd64 的 Windows（原生 WHPX 或 WSL2）。
- 虚拟机使用宿主机的架构，不支持跨架构模拟。Linux arm64 版本只用于 VPS 出口。

## 在 VPS 上部署出口

先校验对应 VPS 架构的发布包，并创建仅所有者可读的 token 文件，然后把出口 agent 作为常驻服务运行：

```bash
pvm exit-agent --listen :18443 --token-file /etc/pvm-exit/token
```

然后在宿主机上用 `pvm exit add` 注册它。完整的 SSH 部署流程（包括 systemd unit、指纹校验、测速和回滚）见 [SKILL.md](SKILL.md#standard-flow-deploy-an-exit-over-ssh)。

VPS 防火墙必须放行 TCP 18443（控制面，`--listen`）、UDP 18443（WireGuard over UDP，`--udp-port`）和 TCP 18444（WireGuard over TCP，`--tcp-port`）。使用 `nft` 或 `iptables` NAT 后端时，还必须允许转发出口 agent 的 TUN 设备流量：UDP 传输为 `pvmexit0`，TCP 传输为 `pvmexit1`（前缀随 `--tun-prefix` 变化）。出口 agent 自己的 nftables 表无法覆盖转发路径上其他地方的丢弃规则，例如 ufw 默认的 `deny (routed)`。这种情况下 `pvm exit test` 仍然通过，因为它只探测出口 agent 本身，但经该出口路由的虚拟机无法向互联网建立连接，ping 却可能仍然正常。使用 ufw 时放行转发，并把 `eth0` 换成 VPS 的公网网卡：

```bash
ufw route allow in on pvmexit0 out on eth0
ufw route allow in on pvmexit1 out on eth0
```

要让手机或笔记本用标准 WireGuard 客户端连接，可从 UDP 出口导出一份独立的客户端配置：

```bash
pvm exit client-config my-exit --output phone.conf
```

该命令会生成新的客户端密钥、在出口 agent 上登记，以 `0600` 权限写出配置文件，并显示供手机 App 扫描的二维码。每台设备执行一次。标准客户端只支持 UDP，得到的是全隧道 IPv4 VPN，不包含 pvm gateway 的 DNS 或分流规则。IPv6 不走隧道。

## 升级

`pvm upgrade` 校验新版本，检查它能否使用你当前的 QEMU，保存恢复点，替换二进制，重启 daemon，并启动之前在运行的虚拟机。它从不改动 QEMU。`pvm upgrade --rollback` 可回退；加 `--no-backup` 则不保留旧二进制，也就无法回退。

自动检查更新默认关闭；在 `~/.pvm/config.yaml` 里设置 `update_check: true` 开启。

## 文档

- [SKILL.md](SKILL.md)：面向人和 agent 的完整手册；`pvm skill` 打印同一内容。
- [SECURITY.md](SECURITY.md)：信任边界、凭据、镜像、QEMU 和网络检查；`pvm security` 打印同样的内容。
- [AGENTS.md](AGENTS.md)：仓库地图、构建测试流程和开发规则。

## 开发

构建使用 Go 1.27.5 和 garble v0.18.0，两者版本都在 CI 中固定。

```bash
go install mvdan.cc/garble@v0.18.0
./script/build.sh
go test ./...
```

- Windows 上先安装 Git for Windows、Go 和 garble，然后在 PowerShell 里运行 `.\script\build.ps1`，它会生成 `pvm.exe`。
- 不要在 Windows 上运行全量 `go test ./...`：测试套件按 Unix 编写，许多测试会因无关原因失败。请只运行相关的定向测试（如 `go test ./internal/qemu -run Accel`），全量测试放在 Linux、macOS 或 WSL2 上。
- 任何构建都不包含 QEMU。CI 会对照 pvm-qemu 的发布和构建证明核对固定的构建。

## 许可证

pvm 以 [MIT 许可证](LICENSE)发布。第三方许可证见 [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES)。

# 个人虚拟机（PVM）

[English](README.md) | 简体中文

pvm（Personal Virtual Machine，个人虚拟机）运行隔离的 QEMU 虚拟机：它们的流量只从你选定的出口出去，出口断开时虚拟机随之断网，不会改走宿主机的网络。单个二进制，一条命令创建 Linux 开发机，并让它的全部流量经由你自己的 VPS 出网。

## 亮点

- **一条命令得到开发机。** 预装 Docker、常用工具、Firefox 和桌面。首次烘焙镜像之后，新虚拟机约 30 秒就绪。
- **流量只从你的出口走。** 虚拟机可以经 WireGuard 走你的 VPS、Cloudflare WARP，或导入的 Clash/Mihomo/Surge 节点。隧道断开时虚拟机直接断网，不会改走宿主机的网络。
- **分流。** 指定的域名或网段可以直连或走另一个出口，规则即时生效。
- **可以自己检查。** `pvm check dev1` 实测虚拟机这条路径的真实出口 IP；`pvm route require-check` 让虚拟机在检查通过前保持断网。
- **虚拟机里的程序作为宿主机窗口。** `pvm app dev1 -- gedit` 把一个程序作为独立窗口显示在桌面上；它的 cookie、指纹和流量都留在虚拟机里。
- **把项目目录带进虚拟机。** 挂载目录、两边各保留一份同步，或上传一次再下载结果。
- **适合脚本和 agent。** `--json` 输出、`pvm capabilities`、`pvm job`，以及只读的 `pvm dashboard`。
- **覆盖 macOS、Linux 与 Windows 的 PVM Desktop。** 在三个桌面平台上都能用原生窗口管理虚拟机、应用、工作区和出口。
- **Windows 无需管理员权限。** 一个安装包装好 pvm、PVM Desktop 应用和 Xpra 客户端；之后由 PVM Desktop 或 `pvm qemu install` 设置 QEMU。

## 安装

pvm 支持 arm64 的 macOS、amd64 的 Linux 和 amd64 的 Windows。

### Windows

1. 从 [Releases](../../releases) 下载 `pvm_windows_amd64_setup.exe` 或 `pvm_windows_amd64_setup.msi`。如需先校验：`gh attestation verify pvm_windows_amd64_setup.exe --repo huangzheng2016/pvm`。
2. 运行安装包，不需要管理员权限。
3. 从开始菜单打开 **PVM Desktop**，在里面设置 QEMU；或打开新的终端运行 `pvm qemu install`。

两种安装包都会把 `pvm.exe` 和 `pvm-desktop.exe` 放到 `%LOCALAPPDATA%\pvm`，把该目录加入用户 `PATH`，添加开始菜单快捷方式，并安装 Xpra 客户端。安装包不带 QEMU，两种来源见 [QEMU](#qemu)。pvm 数据目录是 `%USERPROFILE%\.pvm`，或 `PVM_HOME`。

- 一台机器只用一种安装包：两者都会拒绝覆盖另一种。要换用另一种，先在“设置 > 应用”里卸载。
- `pvm upgrade` 只更新 `pvm.exe`。更新 PVM Desktop 需要运行新的安装包。
- 卸载会保留 `~/.pvm` 下的虚拟机、密钥、配置和 QEMU 构建。构建在 `~/.pvm\runtime\qemu\builds`，不再需要时自行删除。
- pvm v1.5.0 起不再收编 v1.4.0 放置的 QEMU。如果升级后 `pvm qemu ls` 里没有构建，请在 PVM Desktop 里或用 `pvm qemu install` 重新设置 QEMU，并用 `pvm qemu gc` 删除旧目录。

<details>
<summary>关于 Windows 安装包的更多说明</summary>

- 正在使用的文件无法替换。交互式安装会提示关闭 PVM Desktop 并停止 daemon（运行中的虚拟机也会停止）；静默安装（`/S`、`msiexec /qn`）会直接拒绝，请先关闭 PVM Desktop 并运行 `pvm daemon stop`。
- 静默安装 MSI：`msiexec /i pvm_windows_amd64_setup.msi /qn`。传入 `PVMHOME=D:\pvm-home` 可指定数据目录，升级和卸载会沿用它。
- `.exe` 安装包的最后一页提供“打开 PVM Desktop”；MSI 没有这一页。
- 卸载会移除 pvm、PVM Desktop 及其快捷方式和“登录时打开”设置、Xpra 客户端和 `PATH` 条目。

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

`pvm list` 把每台虚拟机显示为 `stopped`、`starting`（附当前阶段）、`ready` 或 `failed`。`pvm image default ubuntu:26.04` 之后，创建时可以省略 `--image`；`pvm image list`、`pvm image rm` 与 `pvm image prune` 用于查看并清理缓存的基础镜像和 golden 镜像，并在仍有虚拟机依赖该镜像时拒绝删除。

## 功能

### 失败即断网的出口路由

注册一个出口，让整台虚拟机经它出网。TCP、UDP 和 ICMP 都经 WireGuard（UDP 或 TCP 传输）。隧道断开时流量被丢弃，绝不改走宿主机。

```bash
pvm exit add my-exit --server vps.example.com:18443 --token YOUR_TOKEN   # 自己的 VPS
pvm exit add-warp my-warp                                                # Cloudflare WARP，无需部署
pvm exit import my-sub --file clash.yaml --select NODE                   # Clash/Mihomo/Surge 节点
pvm exit import my-sub --subscription - --select NODE < link.txt         # 来自订阅链接，每天更新
pvm exit test my-sub                                                     # 每个节点：TCP 延迟与 UDP（加 --speed 测带宽）
pvm exit set my-sub --chain RELAY,NODE                                   # 切换节点或链路
pvm route dev1 --via my-exit
pvm route default --via my-exit                       # 所有没有单独设置路由的虚拟机
pvm route dev1 --via noexit                           # 断开外部网络，SSH 和端口映射保留
pvm route dev1 --via default                          # 重新跟随集群默认出口
pvm route group create work-rules                     # 命名分流规则组（未命中的流量会被拦截）
pvm route group add work-rules direct --domain-suffix example.com
pvm route group add work-rules proxy --domain-suffix example.net --via noexit
pvm route group add work-rules proxy --any --via my-exit
pvm route dev1 --via work-rules                       # 绑定到单个虚拟机（或 `pvm route default --via work-rules` 供跟随默认线路的虚拟机使用）
pvm route ls
```

`direct`、`noexit` 和 `default` 是路由名而不是出口，出口不能使用这几个名字。分流使用命名规则组；执行 `pvm route default --via <group>` 只对跟随集群默认线路的虚拟机生效，且规则组中未命中的流量会被拦截。只有显式的 `direct` 和 `internal` 规则会绕过出口。直连的虚拟机默认访问不到宿主机局域网，除非有规则放行。自己部署出口见[在 VPS 上部署出口](#在-vps-上部署出口)。

### 检查与自动化

- `pvm check dev1` 在虚拟机和网关两条路径上采样公网出口 IP，并用网关的计数器核对被拦截的探测。
- `pvm route require-check dev1` 让虚拟机在检查通过前保持断网，之后靠 daemon 续期的 90 秒租约维持联网；daemon 不在了，虚拟机就断网。`pvm exit set my-exit --ip-mode static` 会在出口的 IP 或地区变化时切断它。
- `pvm route pause` 和 `resume` 切断和恢复虚拟机的外部流量。
- 只读命令支持 `--json`；`pvm capabilities` 离线给出接口约定；`pvm job` 跟踪耗时操作。
- `pvm dashboard` 在本机回环地址上提供只读状态页；`pvm diag` 导出脱敏的诊断压缩包。
- `pvm audit dev1 --privacy`、`pvm doctor` 和 `pvm route explain dev1 example.com` 只检查本地配置，不做网络探测。

### 应用作为宿主机窗口

`pvm app` 通过 [Xpra](https://xpra.org) 把虚拟机里的单个程序或网页显示为宿主机窗口。宿主机需要 Xpra 6.5 客户端，Windows 安装包已自带；Linux 上要把 xpra.org 的软件源固定到 6.5，写法见 `pvm skill`。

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

- **剪贴板和拖放**默认关闭，需按虚拟机开启。宿主机内容只在该虚拟机的窗口位于前台时进入虚拟机，被密码管理器标记为排除的内容永远不会发送。
- **输入法**：宿主机输入法（比如微软拼音或表情面板）输入的文字能到达应用。
- **声音**在宿主机播放；`--audio both` 还会把麦克风借给虚拟机。
- **速度**：`--render-cpus N` 限制 Chromium 和 Electron 应用的渲染进程（默认 2 个），`--gpu gl` 让它们用虚拟机的 virgl GPU 绘制，更省 CPU，但传到宿主机的帧数更少（默认 `off` 为软件绘制），`--scale 1.25|1.5|2` 让虚拟机少画像素。`--motion reduce|full|system` 设置应用是否播放动画：reduce 去掉滑动和缩放，system 跟随宿主机自己的设置；默认值在 Windows 较慢的兼容 CPU 上为减少，在 PerfVM 上跟随宿主机。
- **密钥环**：`--keyring host` 用保存在宿主机上的密码加密虚拟机的 login 密钥环，Claude Desktop 等应用因此保持登录。默认的 `off` 交给虚拟机自己管理。
- **通知**：`--notifications on` 将虚拟机内应用的桌面通知转发到宿主机系统通知中心，并自动加上 `[<vm>]` 前缀（默认 `off`）。
- **通行密钥**：`--passkeys host` 为虚拟机提供一个由宿主机加密凭据库驱动的虚拟 FIDO2/WebAuthn 认证器，每次创建与登录均需宿主机系统验证（Windows Hello、Touch ID 或确认弹窗），与其他虚拟机及宿主机凭据完全隔离（默认 `off`）。
- **应用目录与插件**：`firefox`、`gedit` 和 `thunar` 内置于 `pvm`；第三方/厂商应用（`claude-code`、`claude-desktop`、`codex` 及自定义插件）通过已订阅源中的签名 `.pvmapp` 插件包分发（默认启用官方源 `official`，使用 OpenSSH `SSHSIG` ECDSA P-384 与 SHA-256 校验）。通过 `pvm app source` / `pvm app plugin` 管理源和插件，`pvm app install` 在虚拟机内安装，`pvm app upgrade` 显式升级虚拟机内应用；所有客户机软件包下载均经虚拟机出口出网。规范见 [docs/plugin-spec/v1.zh-CN.md](docs/plugin-spec/v1.zh-CN.md)。

用 `pvm app config` 修改的设置对已打开的窗口立即生效。详见 [docs/design/app.md](docs/design/app.md)。

### 桌面

`pvm desktop dev1` 默认通过 Xpra 把虚拟机的 XFCE 桌面作为宿主机上的一个窗口打开（`--modern` 保留为同义参数），沿用该虚拟机 `pvm app config` 的剪贴板、文件拖放和声音设置，并支持宿主机输入法。调整窗口大小时桌面随之改变；在工作区目录下运行时还会在桌面中直接打开对应工作区文件夹。

`pvm desktop dev1 --legacy` 通过 noVNC 在浏览器标签页里打开同一个桌面（回环地址；`--open` 自动打开浏览器，`--public` 监听所有网卡且仍需 VNC 密码）。`pvm desktop dev1 --stop` 停止任一种。

snap 应用（例如 Ubuntu 的 Firefox）在两种桌面里都无法启动；尝试启动时会弹窗说明，并给出改用的 `pvm app` 命令。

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

上传会跳过 `.gitignore` 匹配的路径和 `node_modules`，`.pvmignore` 可追加规则。pvm 拒绝共享主目录、文件系统根目录、它自己的数据目录，以及含 `.ssh`、`.aws`、`.env` 等凭据的目录（`pvm mount --allow-sensitive` 可覆盖）。`pvm workspace rm` 从不删除宿主机文件。详见 [docs/design/workspace.md](docs/design/workspace.md)。

**可以省略虚拟机名。** 在工作区目录里，`pvm ssh`、`pvm exec`、`pvm app` 和 `pvm map` 使用该工作区的虚拟机，其中 `pvm ssh`、`pvm app` 以及非 Windows SFTP 工作区下的 `pvm exec` 会从对应目录开始；macOS 的 `/tmp` 等符号链接也会解析到同一工作区。在别处则使用 `pvm default dev1` 设置的虚拟机，没有设置就用唯一的那台。在终端里，虚拟机没启动时 pvm 会先问你。

### PVM Desktop

覆盖 **macOS**、**Linux** 和 **Windows**（原生后端）的常用操作图形窗口。可安装 `pvm_desktop_darwin_arm64.dmg`（`PVM Desktop.app`，内含同版本 `pvm` 命令行）、`pvm_desktop_linux_amd64.deb` / `.tar.gz` 或 Windows 安装包。

- **应用**：所有虚拟机的图形程序放在一起，有收藏、最近使用和搜索；虚拟机没开会先启动。可一键在桌面或应用菜单（开始菜单、`Applications` 或 `~/.local/share/applications`）创建快捷方式直接打开应用或桌面。
- **虚拟机**：状态和启动阶段；启动、停止、删除、调整大小；打开终端、应用或文件管理器。每台虚拟机有自己的详情页，包括快照、端口映射、挂载、已装程序和 QEMU 构建。
- **创建**：新建虚拟机，设置大小、出口、应用设置和预装的应用。
- **出口**：出口和默认出口；每个出口的连接信息、测试、时区和语言、IP 漂移保护，以及给其他设备用的 WireGuard 配置；导入 Clash 或 Mihomo 配置；编辑路由规则，并查看虚拟机访问某个域名时走哪条路。
- **工作区**、**QEMU**、**诊断**（`pvm doctor`、`pvm check`、`pvm audit` 和去除敏感信息的诊断包）和**设置**（界面语言、浅色或深色、默认虚拟机、登录时启动和更新提示）。

每个改动都以参数数组运行 `pvm` 命令行，所以应用做不了命令行做不了的事。从访达、程序坞或桌面菜单启动时，它会恢复登录 shell 的 `PATH`，依次在应用同目录、`~/.local/bin`、`/opt/homebrew/bin`、`/usr/local/bin` 和 `PATH` 中查找 `pvm`（可用 `PVM_BINARY` 指定）。窗口使用系统自带的 WebView：macOS 为 WKWebView，Linux 为 WebKitGTK 4.1/4.0，Windows 为 Microsoft Edge WebView2。详见 [docs/design/gui.md](docs/design/gui.md)。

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

- **项目构建**：由 [pvm-qemu](https://github.com/BitterOrange/pvm-qemu) 从 QEMU 签名源码构建，每个发布都附完整源码。只有 SHA-256 与 pvm 发布中固定的摘要一致，pvm 才会安装。它不是 QEMU 官方发布。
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

在 Windows 上，虚拟机可以带 virgl GPU（默认不带）：`pvm create --virgl`，或执行 `pvm qemu use --vm dev1 --virgl`（运行中的虚拟机从下次启动起生效）。客户机的 OpenGL 随后通过 QEMU 里的 virglrenderer 和 ANGLE（Direct3D 11）在宿主机 GPU 上运行，前提是构建带有它（见 `pvm qemu ls` 的 VIRGL 列；Windows 上为 `11.1.3-pvm2` 及之后的构建）。随后用 `pvm app` 启动的应用和 `pvm desktop` 的桌面运行在一个通过 DRI3 在这个 GPU 上渲染 OpenGL 的 X 服务器上（TigerVNC 的 Xtigervnc，需要虚拟机里有 TigerVNC 1.14 或更新版本：Ubuntu 26.04 和 Debian 13 都有；版本更旧时应用会拒绝启动，并说明如何关闭 GPU），因此所有 X 客户端都会用到它，snap 也不例外。带 virgl GPU 的虚拟机没有 RAM 快照，因为 QEMU 无法保存它的 GPU 状态。Chrome、VS Code、Claude Desktop 等 Chromium 和 Electron 应用可以用 `pvm app config dev1 --gpu gl` 在它上面绘制，经由 ANGLE 使用客户机的 OpenGL：更省 CPU，但每一帧都要从 GPU 读回，传到宿主机的帧数比默认的软件绘制少。限制：客户机看到的是 OpenGL 2.1，pvm 只对 Chromium 应用把它报成 3.3（Firefox 里 WebGL 1 和 2 可用）。

## 支持的镜像和宿主机

- 镜像：`ubuntu:26.04`、`ubuntu:24.04`、`debian:13`、`debian:12`。
- 宿主机：arm64 的 macOS、amd64 的 Linux、amd64 的 Windows（原生 WHPX 或 WSL2）。
- 虚拟机使用宿主机的架构，不支持跨架构模拟。Linux arm64 版本只用于 VPS 出口。

## 在 VPS 上部署出口

VPS 上运行的是只含服务端功能的 `pvm-exit`。在宿主机上一条命令即可经 SSH 安装、启动并添加出口：

```bash
pvm exit deploy my-exit --ssh root@vps.example.com
```

SSH 已经验证了 VPS 的身份，所以证书指纹随一次性邀请串一起传回，不需要手动复制 token。用有 sudo 权限的用户时安装系统服务；`--user-mode` 安装 systemd 用户服务，使用用户态 NAT，完全不需要 root；但需要管理员为该用户开启 linger（执行一次 `sudo loginctl enable-linger USER`），否则用户退出登录后服务就会停止。

系统服务以 `pvm-exit` 用户运行：内核 NAT 只授予 `CAP_NET_ADMIN` 和 `CAP_NET_RAW`，用户态 NAT 不授予任何 capability。配置在 `/etc/pvm-exit/config.yaml`。如果想在 VPS 上自己安装，可以用发布页的 `.deb`（`sudo apt install ./pvm-exit_<version>_amd64.deb`）或 `scripts/install-exit.sh`（它用 `gh` 校验发布的 attestation，不需要登录 GitHub），然后在 VPS 上生成邀请串：

```bash
sudo pvm-exit invite laptop        # 输出：pvm exit add my-exit --invite pvmx1:...
```

能经 SSH 连到 VPS 的宿主机上，`pvm exit invite my-exit laptop` 会在 VPS 上生成邀请串，并打印给另一台电脑用的 `pvm exit add` 命令；它记得 `pvm exit deploy` 用过的 SSH 地址，否则第一次用 `--ssh root@vps.example.com` 指定；`--ttl` 设置有效期（最长 24 小时）。PVM Desktop 在 pvm-exit 出口页面的"生成邀请"里提供同样的功能。

邀请串只能用一次，15 分钟后过期。它给宿主机发放一个独立的 token，只能注册 peer，不能管理服务器；用 `pvm-exit token ls` 和 `pvm-exit token rm <id>` 查看和吊销；`pvm exit rm` 在本机 token 不再有 peer 时也会吊销它。用 pvm v1.4.x 或更早版本的 `pvm exit-agent install` 部署的 VPS，用 `pvm-exit init --migrate`（或 `pvm exit deploy ... --migrate`）迁移，token、指纹和 peer 都保留。pvm v1.5.0 已没有 `pvm exit-agent`，所以要先迁移这样的 VPS，再升级它上面的 pvm。详见 [SKILL.md](SKILL.md#standard-flow-deploy-an-exit-over-ssh)。

VPS 防火墙需要放行 TCP 18443（控制面）、UDP 18443（WireGuard over UDP）和 TCP 18444（WireGuard over TCP），并允许转发 `pvmexit0`、`pvmexit1` 设备的流量。ufw 默认的 `deny (routed)` 会拦截这种转发，需要放行（把 `eth0` 换成 VPS 的公网网卡）：

```bash
ufw allow in on pvmexit0
ufw allow in on pvmexit1
ufw route allow in on pvmexit0 out on eth0
ufw route allow in on pvmexit1 out on eth0
```

手机或笔记本可以用标准 WireGuard 客户端连接：`pvm exit client-config my-exit --output phone.conf` 导出配置并显示二维码。每台设备用一份配置。它是普通的 IPv4 全局隧道，没有 pvm 的 DNS 和分流。

## 升级

`pvm upgrade` 校验新版本，检查它能否使用你当前的 QEMU，保存恢复点，替换二进制，重启 daemon，并启动之前在运行的虚拟机。它从不改动 QEMU 或 PVM Desktop。`pvm upgrade --rollback` 可回退；加 `--no-backup` 则不保留旧二进制，也就无法回退。

自动检查更新默认关闭；在 `~/.pvm/config.yaml` 里设置 `update_check: true` 开启。

## 路线图

高优先级：

- `pvm app`：更快的窗口编码（`scroll` 滚动矢量复用、移除 `webp`、原生 `rgb32` 直发、放宽 `lz4` 无损阈值、AVX2 视频子区域、合成滚动、`ivshmem` 共享内存）
- WHPX 在电池与非高性能电源计划下的冷启动提速（2 核网关并精简预建 PCIe 根端口、精简网关用户态、精简客户机启动服务）

接下来：

- PVM Desktop：托盘图标
- `pvm desktop --modern`（桌面作为宿主机窗口）成为默认（1.6.x）
- WSL2 上的 `pvm app`
- WHPX 上的 PerfVM：在 AMD 主机上做长时间测试

细节和候选项见 [docs/roadmap.md](docs/roadmap.md)。

## 文档

- [SKILL.md](SKILL.md)：面向人和 agent 的完整手册；`pvm skill` 打印同一内容。
- [SECURITY.md](SECURITY.md)（[简体中文](SECURITY.zh-CN.md)）：信任边界、凭据、镜像、QEMU 和网络检查；`pvm security` 打印英文版。
- [AGENTS.md](AGENTS.md)：仓库地图、构建测试流程和开发规则。

## 开发

构建使用 Go 1.27.5 和 garble v0.18.0，两者版本都在 CI 中固定。

```bash
go install mvdan.cc/garble@v0.18.0
./script/build.sh
go test ./...
```

- Windows 上先安装 Git for Windows、Go 和 garble，然后在 PowerShell 里运行 `.\script\build.ps1`，它会生成 `pvm.exe`。
- `./script/build-desktop.sh` 为当前宿主系统（或 `PVM_DESKTOP_TARGET=darwin|linux|windows`）把 PVM Desktop 构建到 `dist/desktop/`，需要 Node.js 24（Linux 另需 GTK/WebKitGTK 开发包）；`script/desktop/package-darwin.sh` 和 `script/desktop/package-linux.sh` 分别组装 DMG 与 `.deb`。`cmd/pvm-desktop` 由 `desktop` build tag 隔离，普通 `go build ./...` 和 `go test ./...` 不需要 Node.js 或图形开发包。
- 不要在 Windows 上运行全量 `go test ./...`：测试套件按 Unix 编写，许多测试会因无关原因失败。请只运行相关的定向测试（如 `go test ./internal/qemu -run Accel`），全量测试放在 Linux、macOS 或 WSL2 上。
- 任何构建都不包含 QEMU。CI 会对照 pvm-qemu 的发布和构建证明核对固定的构建。

## 许可证

pvm 以 [MIT 许可证](LICENSE)发布。第三方许可证见 [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES)。

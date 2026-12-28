<div align="center">

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/header-zh-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/header-zh-light.svg" />
    <img alt="个人虚拟机（PVM） - 应用像原生窗口一样顺手，网络与身份像物理隔绝一样干净。" src="docs/assets/header-zh-light.svg" width="560" />
  </picture>
</p>

<p align="center">
  <img src="docs/assets/hero-banner.jpg" alt="个人虚拟机（Personal Virtual Machine，PVM）：在相互隔离的 QEMU 虚拟机中以原生桌面窗口运行 Linux 应用与 AI Agent，提供架构级断网保护的 WireGuard/WARP 出口路由。" width="780" />
</p>

<p align="center">
  <strong>个人虚拟机（Personal Virtual Machine，PVM）</strong> 在相互隔离的 Linux QEMU 虚拟机中以原生桌面窗口运行应用与 AI Agent - 流量只从你选定的出口出去，出口断开时立即断网。<br />
  通过跨平台桌面应用或单个命令行统一管理，兼顾人类体验与 AI Agent 自动化。
</p>

<p align="center">
  <a href="../../releases"><img alt="最新版本" src="https://img.shields.io/github/v/release/huangzheng2016/pvm?style=flat-square&color=D97757" /></a>
  <a href="#双源-qemu镜像与宿主机"><img alt="支持平台" src="https://img.shields.io/badge/platforms-macOS%20arm64%20%7C%20Linux%20amd64%20%7C%20Windows%20amd64-5E5D59?style=flat-square" /></a>
  <a href="SECURITY.zh-CN.md"><img alt="SLSA 构建证明" src="https://img.shields.io/badge/SLSA-attested%20builds-4A7C3A?style=flat-square" /></a>
  <a href="LICENSE"><img alt="MIT 许可证" src="https://img.shields.io/github/license/huangzheng2016/pvm?style=flat-square&color=141413" /></a>
</p>

<p align="center">
  <a href="#为什么选-pvm">为什么选 PVM</a> &middot;
  <a href="#界面预览">界面预览</a> &middot;
  <a href="#快速开始">快速开始</a> &middot;
  <a href="#核心能力">核心能力</a> &middot;
  <a href="#隔离架构">隔离架构</a> &middot;
  <a href="#使用边界与文档导航">文档导航</a>
</p>

<p align="center"><a href="README.md">English</a> | <strong>简体中文</strong></p>

</div>

---

## 为什么选 PVM

日常使用常常要在**安全性**和**顺手程度**之间妥协：在宿主机上直接挂代理，一旦代理断开就容易暴露真实 IP 和凭据；而传统虚拟机又把所有应用困在卡顿的浏览器远程桌面标签页里。

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM（**Personal Virtual Machine，个人虚拟机**，下同）围绕三条核心设计理念构建：

1. **架构级断网保护（Fail-Closed）。** 每台虚拟机都经过独立的托管网关虚拟机（`pvm-gw1`）出网。TCP、UDP、ICMP 与 Fake-IP DNS 严格走指定出口；隧道断开或校验租约失效时，封包直接在网关丢弃，绝不回退宿主机网卡。
2. **原生桌面窗口，独立身份人格。** Firefox、Claude Desktop、VS Code 和终端等 Linux 程序直接作为宿主机独立窗口运行，支持宿主输入法、HiDPI 缩放、音频、系统通知与按虚拟机隔离的 FIDO2 通行密钥（经 Windows Hello / Touch ID 确认）；同时磁盘、cookie、时区和密钥环彻底隔离。
3. **为人类与 AI Agent 双重设计。** 原生跨平台 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** 覆盖日常全部向导与监控；底层每一步操作都以参数数组调用确定性的 `pvm` CLI，提供 `--json` 输出、`pvm capabilities` 与 `pvm skill`。

| 你关心的问题 | 本机直跑 + 系统代理 | 传统虚拟机 / 网页远程桌面 | <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 个人虚拟机 |
| :--- | :--- | :--- | :--- |
| **线路掉了会漏 IP 吗？** | 很容易切回本机网络漏出去 | 除非自己手写防火墙死锁规则 | 线路一断立刻断网，不会走本机网卡偷跑 |
| **开多个身份会串吗？** | 文件、Cookie、时区全混在一起 | 磁盘分开了，网络和时区还得手调 | 磁盘、出口、时区语言、登录密钥环按机器彻底分开 |
| **日常用起来顺手吗？** | 就是本机窗口 | 隔着网页或全屏桌面操作，输入法和缩放别扭 | 里面的浏览器、编辑器像本机软件一样单独开窗口，直接用本机输入法 |
| **能用 Passkey 登录吗？** | 只能共用本机那一套 | 虚拟机里一般没法用 | 每台机器有自己的 Passkey，刷一下本机 Windows Hello / Touch ID 就行 |
| **挂代码目录安全吗？** | 本机所有目录都能碰 | 一不小心就把敏感目录一起挂进去了 | 只给选定的项目目录，误选主目录或带 `.ssh` / `.env` 的目录会直接拦下 |
| **装起来重不重、费电吗？** | 最轻 | 动辄要管理员权限，挂后台风扇一直转 | Windows 普通用户双击就装；闲着自动省电并归还内存，干活再满速跑 |
| **适合让 AI Agent 操作吗？** | 权限太大，怕把宿主机搞乱 | 缺少干净的命令行接口 | 原生支持 `--json`、`pvm check` 和 `pvm skill`，Agent 照着就能用 |

## 界面预览

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-create-zh-dark.png" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-create-zh-light.png" />
    <img alt="PVM Desktop 多步创建虚拟机向导" src="docs/assets/desktop-create-zh-light.png" width="900" />
  </picture>
  <br />
  <sub><em>横向多步"新建虚拟机"向导，全程经选定出口下载，支持断点续建后台任务。</em></sub>
</p>

<table>
  <tr>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-apps-zh-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-apps-zh-light.png" />
        <img alt="PVM Desktop 应用工作台" src="docs/assets/desktop-apps-zh-light.png" />
      </picture>
      <br />
      <sub><strong>应用工作台</strong> - 将虚拟机程序作为原生窗口一键启动，支持收藏夹与桌面/菜单快捷方式。</sub>
    </td>
    <td width="50%" align="center">
      <picture>
        <source media="(prefers-color-scheme: dark)" srcset="docs/assets/desktop-exits-zh-dark.png" />
        <source media="(prefers-color-scheme: light)" srcset="docs/assets/desktop-exits-zh-light.png" />
        <img alt="PVM Desktop 出口与分流规则" src="docs/assets/desktop-exits-zh-light.png" />
      </picture>
      <br />
      <sub><strong>出口与故障转移组</strong> - 管理 VPS 出口、WARP、Mihomo 订阅、IP 漂移保护与并行分协议测速。</sub>
    </td>
  </tr>
</table>

## 快速开始

### 方式 A：把这段话发给你的 AI Agent

```markdown
请在当前机器上安装并验证 https://github.com/huangzheng2016/pvm （个人虚拟机 PVM）：
1. 用 `gh attestation verify --repo huangzheng2016/pvm` 校验发布包构建证明（macOS/Linux 可直接运行 `scripts/install.sh`，它会自动校验 SHA-256 和构建证明）。
2. 执行命令前先阅读 `pvm skill`。
3. 运行 `pvm qemu install -y` 配置推荐 QEMU（如果我希望使用 Homebrew/发行版/MSYS2 官方 QEMU，请先确认）。
4. 使用 `ubuntu:26.04` 创建虚拟机 `dev1`，并询问我接入哪种出口（`pvm exit add-warp my-warp`、自建 VPS 或 Clash/Mihomo 订阅）。
5. 将 `dev1` 路由到该出口，并运行 `pvm check dev1` 验证公网出口 IP 与拦截计数器。
```

### 方式 B：人类用户三步安装

#### Windows（无需管理员权限）

1. 从 [Releases](../../releases) 下载 `pvm_windows_amd64_setup.exe` 或 `pvm_windows_amd64_setup.msi`。如需先校验：`gh attestation verify pvm_windows_amd64_setup.exe --repo huangzheng2016/pvm`。
2. 双击运行安装包，不需要管理员权限。
3. 从开始菜单打开 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** 并设置 QEMU；或打开新的终端运行 `pvm qemu install`。

两种安装包都会把 `pvm.exe` 和 `pvm-desktop.exe` 放到 `%LOCALAPPDATA%\pvm`，将该目录加入用户 `PATH`，添加开始菜单快捷方式，并安装 Xpra 6.5 客户端。安装包不自带 QEMU（两种来源见 [QEMU](#双源-qemu镜像与宿主机)）。数据目录为 `%USERPROFILE%\.pvm`（或 `PVM_HOME`）。

<details>
<summary>Windows 安装包进阶说明、后端模式与已知限制</summary>

- 一台机器只用一种安装包：两者都会拒绝覆盖另一种。要切换，先在"设置 > 应用"里卸载。
- `pvm upgrade` 只更新 `pvm.exe`。更新 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 请运行新的安装包（或在 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop"设置 > 更新"中操作）。
- 卸载会保留 `~/.pvm` 下的虚拟机、密钥、配置和 QEMU 构建。构建位于 `~/.pvm\runtime\qemu\builds`，不再需要时自行删除。
- <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM v1.5.0 起不再收编 v1.4.0 放置的 QEMU。如果升级后 `pvm qemu ls` 为空，请在 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 或用 `pvm qemu install` 重新设置 QEMU，并用 `pvm qemu gc` 删除旧目录。
- 正在使用的文件无法替换。交互式安装会提示关闭 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 并停止 daemon（运行中的虚拟机也会停止）；静默安装（`/S`、`msiexec /qn`）会直接拒绝，请先关闭 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 并运行 `pvm daemon stop`。
- 静默安装 MSI：`msiexec /i pvm_windows_amd64_setup.msi /qn`。传入 `PVMHOME=D:\pvm-home` 可指定数据目录，升级和卸载会沿用它。
- `.exe` 安装包最后一页提供"打开 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop"；MSI 没有这一页。
- 卸载会移除 `pvm`、<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 及其快捷方式和"登录时打开"设置、Xpra 客户端和 `PATH` 条目。

已知限制：

- 提示停止运行中 daemon 的流程尚未完整端到端测试。如未出现提示，取消安装，运行 `pvm daemon stop` 后重试。
- 安装程序停止 daemon 时最多等待约三分钟让虚拟机关机，期间不显示进度。
- 没有 daemon 却仍在运行的虚拟机，安装程序无法停止。它会列出这些虚拟机并拒绝继续，请先关掉它们。
- 杀毒软件可能短暂锁定新解压的文件。安装程序会重试 10 秒，仍失败则停止并保留旧版本。
- `pvm upgrade` 之后，"设置 > 应用"里显示的仍是安装包的版本。

Windows 有两种后端，通过 `PVM_BACKEND` 或 `~/.pvm/config.yaml` 的 `backend` 选择：

- `native`：Windows 版 QEMU 加 WHPX。Windows 版 QEMU 没有 virtio-9p，所以 `/share` 不可用；宿主机目录请用[受控工作区](#受控工作区)。
- `wsl`：命令交给 WSL2 里的 `pvm`，支持 `/share`、额外挂载和 KVM。
- `auto`（默认）：有原生 daemon 在运行或已配置原生 QEMU 时用 native，否则 WSL2 里装了 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 就用 wsl，再否则用 native。

加速、DNS 和 WSL2 的设置见 [SKILL.md](SKILL.md)。

</details>

#### macOS 和 Linux

先安装 GitHub CLI（`gh`），然后运行：

```bash
curl -fsSL https://raw.githubusercontent.com/huangzheng2016/pvm/master/scripts/install.sh | sh
```

想直接用图形窗口？可从 [Releases](../../releases) 下载 `pvm_desktop_darwin_arm64.dmg`（`PVM Desktop.app` 内含同版本 `pvm` CLI）或 `pvm_desktop_linux_amd64.deb` / `.tar.gz`。

<details>
<summary>安装脚本参数（INSTALL_DIR、GH_TOKEN、PVM_QEMU）</summary>

脚本把 `pvm` 安装到 `~/.local/bin`（可用 `INSTALL_DIR` 修改）。替换任何文件前，它会校验 SHA-256 校验和与 GitHub 构建证明，并保留上一个版本。查询构建证明无需登录；共享出口用完 GitHub 每小时匿名额度时，可设置 `GH_TOKEN`。

之后按 `PVM_QEMU` 设置 QEMU：
- `project`（默认）：运行 `pvm qemu install -y`
- `official`：运行 `pvm qemu use official -y`，使用你从 Homebrew 或发行版装好的 QEMU
- `none`：只打印这两条命令

QEMU 设置失败时 `pvm` 仍保持安装，脚本以非零退出码结束。脚本支持 v1.4.0 及以后的版本；`TAG` 更早时，它会给出对应版本自己的脚本地址。

</details>

#### 六条命令体验第一台虚拟机

daemon 按需启动。首次 `create` 会下载并烘焙 golden 镜像（仅一次，约 10 分钟），之后新建虚拟机约 30 秒就绪。

```bash
pvm create --image ubuntu:26.04 --name dev1 --user dev
pvm ssh dev1
pvm desktop dev1
pvm map dev1 8080:80
pvm exit add-warp my-warp
pvm route dev1 --via my-warp
pvm check dev1
```

`pvm list` 把每台虚拟机显示为 `stopped`、`starting`（附当前阶段）、`ready` 或 `failed`。`pvm image default ubuntu:26.04` 之后创建时可省略 `--image`；`pvm image list`、`pvm image rm` 与 `pvm image prune` 管理缓存的基础镜像和 golden 镜像，并在仍有虚拟机依赖时拒绝删除。

## 核心能力

### 失败即断网的出口路由与检查

注册一个出口，让整台虚拟机经你的 VPS、Cloudflare WARP、导入的 Clash/Mihomo/Surge 节点或命名故障转移出口组出网。TCP、UDP 和 ICMP 都经 WireGuard（UDP 或 TCP 传输）。隧道断开时封包在 `pvm-gw1` 直接丢弃，绝不改走宿主机。

```bash
pvm exit add my-exit --server vps.example.com:18443 --token YOUR_TOKEN   # 自己的 VPS
pvm exit add-warp my-warp                                                # Cloudflare WARP，无需部署
pvm exit import my-sub --file clash.yaml --select NODE                   # Clash/Mihomo/Surge 节点
pvm exit import my-sub --subscription - --select NODE < link.txt         # 订阅链接，每天自动更新
pvm exit test my-sub                                                     # 并行测 TCP/UDP/ICMP（加 --speed 测带宽）
pvm exit set my-sub --chain RELAY,NODE                                   # 切换节点或链路
pvm route dev1 --via my-exit
pvm route default --via my-exit                       # 所有没有单独设置路由的虚拟机
pvm route dev1 --via noexit                           # 断开外部网络，SSH 和端口映射保留
pvm route dev1 --via default                          # 重新跟随集群默认出口
pvm route group create work-rules                     # 命名分流规则组（未命中的流量会被拦截）
pvm route group add work-rules direct --domain-suffix example.com
pvm route group add work-rules proxy --domain-suffix example.net --via noexit
pvm route group add work-rules proxy --any --via my-exit
pvm route dev1 --via work-rules                       # 绑定到单个虚拟机（或 `pvm route default --via work-rules`）
pvm route ls
```

`direct`、`noexit` 和 `default` 是保留路由名而非出口。`pvm route default --via <group>` 只对跟随集群默认线路的虚拟机生效，且规则组中未命中的流量会被拦截。只有显式的 `direct` 和 `internal` 规则会绕过出口；直连虚拟机默认无法访问宿主机局域网，除非规则明确放行。

- `pvm check dev1` 在虚拟机和网关两条路径上采样公网出口 IP，并用网关计数器核对被拦截的探测。
- `pvm route require-check dev1` 让虚拟机在检查通过前保持断网，之后靠 daemon 续期的 90 秒租约维持联网；daemon 停止则立即断网。`pvm exit set my-exit --ip-mode static` 在出口 IP 或地区变化时切断它。
- `pvm route pause` 和 `resume` 立即切断和恢复虚拟机外部流量。
- 只读命令支持 `--json`；`pvm capabilities` 离线给出接口约定；`pvm job` 跟踪耗时操作。
- `pvm dashboard` 在本机回环地址提供只读状态页；`pvm diag` 导出脱敏诊断包；`pvm audit dev1 --privacy`、`pvm doctor` 与 `pvm route explain dev1 example.com` 仅检查本地配置，不发网络探测。

### 原生应用窗口、通行密钥与签名 `.pvmapp` 插件

`pvm app` 通过 [Xpra](https://xpra.org) 把虚拟机里的单个程序或网页显示为宿主机原生窗口。宿主机需要 Xpra 6.5 客户端（Windows 安装包已自带；Linux 上固定 xpra.org 源到 6.5，写法见 `pvm skill`）。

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

- **剪贴板与多文件/文件夹拖放**：默认关闭，按虚拟机开启。宿主机内容仅在该虚拟机窗口位于前台时传入，密码管理器标记为排除的内容永不发送。
- **输入法与声音**：宿主机输入法（如微软拼音、表情面板）输入的文字直达应用；声音在宿主机播放，`--audio both` 同时借出麦克风。
- **Windows 触屏与宿主窗口融合**：`--touch scroll`（Windows 默认；可选 `mouse` 或 `off`）转发原生 XInput 2.2 多点触控，支持 1:1 连续滚屏、双指缩放、水滴文本选择手柄与平板模式自动唤起触摸键盘；右键菜单等悬浮弹窗与宿主窗口 Z 轴层级一致，超出宿主屏幕工作区的可缩放窗口会自动适配大小。
- **系统通知转发**：`--notifications on` 将客户机桌面通知转发到宿主机系统通知中心，自动加上 `[<vm>]` 前缀（默认 `off`）。
- **密钥环**：`--keyring host` 用宿主机保存的密码加密虚拟机 login 密钥环，让 Claude Desktop 等应用保持登录（默认 `off`）。
- **按虚拟机隔离的通行密钥 / WebAuthn**：`--passkeys host` 为虚拟机提供由宿主机加密凭据库驱动的虚拟 USB FIDO2 认证器（`1209:F1D0`），每次创建与登录均需宿主机系统验证（Windows Hello、Touch ID 或确认弹窗），与其他虚拟机及宿主机凭据完全隔离（默认 `off`）。
- **签名 `.pvmapp` 插件生态**：`firefox`、`gedit` 和 `thunar` 内置于 `pvm`；厂商与第三方应用（`claude-code`、`claude-desktop`、`codex` 等）以签名 `.pvmapp` 插件从订阅源分发（默认启用官方源 `official`，使用 OpenSSH `SSHSIG` ECDSA P-384 + SHA-256 验签）。客户机安装包下载严格经虚拟机出口出网。规范见 [docs/plugin-spec/v1.zh-CN.md](docs/plugin-spec/v1.zh-CN.md)。
- **完整桌面（`pvm desktop`）**：默认经 Xpra 将 XFCE 桌面作为宿主机单个窗口打开（`--modern` 为同义参数），沿用 `pvm app config` 设置。加 `--legacy` 可在回环 noVNC 浏览器标签页打开（支持 `--open` 或带密码的 `--public`），`--stop` 停止任一种。snap 应用（如 Ubuntu 的 Firefox）无法在完整桌面里启动，尝试时会弹窗提示改用的 `pvm app` 命令。

`pvm app config` 的修改对已打开的窗口立即生效。详见 [docs/design/app.md](docs/design/app.md)。

<details>
<summary>渲染与性能调优参数（`--render-cpus`、`--gpu`、`--scale`、`--motion`）</summary>

- `--render-cpus N`：限制 Chromium 和 Electron 应用的渲染进程数（默认 `2`）。
- `--gpu gl`：让 Chromium 和 Electron 应用使用虚拟机 virgl GPU 绘制（更省 CPU，但传到宿主机的帧数更少；默认 `off` 为软件绘制）。
- `--scale 1.25|1.5|2`：让虚拟机少画像素以换取更流畅体验。
- `--motion reduce|full|system`：控制应用是否播放动画（`reduce` 去掉滑动和缩放，`system` 跟随宿主机设置；默认在 Windows 较慢的兼容 CPU 上为减少，在 PerfVM 上跟随宿主机）。

</details>

### 受控工作区

工作区把一个宿主机目录绑定到单台虚拟机的 `/workspace/<id>`：

- `mount`：共享一份（9p，原生 Windows 上为反向 sshfs）。文件监听需开启轮询，如 `CHOKIDAR_USEPOLLING=1`。
- `sync`：两边各一份；`push` 和 `pull` 搬运改动，遇到冲突会停下。
- `copy`：上传一次，之后用 `clone` 下载结果。

```bash
cd ~/src/web
pvm workspace create web dev1 --mode sync
pvm ssh 'npm install && npm test'
pvm workspace pull web
```

上传自动跳过 `.gitignore` 匹配的路径和 `node_modules`，`.pvmignore` 可追加规则。<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 拒绝共享主目录、文件系统根目录、自身数据目录，以及含 `.ssh`、`.aws`、`.env` 等凭据的目录（`pvm mount --allow-sensitive` 可覆盖）。`pvm workspace rm` 从不删除宿主机文件。详见 [docs/design/workspace.md](docs/design/workspace.md)。

**工作区内可省略虚拟机名。** 在工作区目录里，`pvm ssh`、`pvm exec`、`pvm app` 和 `pvm map` 自动使用该工作区的虚拟机，并从对应目录开始（`exec` 在 Windows SFTP 工作区外适用；macOS 的 `/tmp` 等符号链接也会正确解析）。在其他目录则使用 `pvm default dev1` 设置的虚拟机，否则使用唯一的那台。

### PVM Desktop、混合架构节能与登录自启

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> **PVM Desktop** 在 **macOS**（WKWebView）、**Linux**（WebKitGTK 4.1/4.0）和 **Windows**（Edge WebView2）上原生运行，涵盖应用、虚拟机、新建（支持断点续建的横向多步向导）、出口、工作区、镜像、插件、QEMU、诊断与设置。每个操作都以参数数组调用 `pvm` CLI，从访达/程序坞/桌面菜单启动时自动恢复登录 shell 的 `PATH`（`PVM_BINARY` 可指定）。详见 [docs/design/gui.md](docs/design/gui.md)。

- **Windows 混合大小核调度（`eco` / `perf`）**：空闲的虚拟机和网关运行在**能效**模式，vCPU 停靠在能效核上、启用 Windows 节能并忽略 1 ms 定时器请求（空闲 QEMU 占用从约四分之一个核降至十分之一以下）。繁忙或正在交互的虚拟机切到性能核全速运行，空闲一分钟后回到能效模式。`pvm ls` 的 `POWER` 列显示模式，仅非 `eco` 虚拟机阻止宿主机睡眠。可用 `pvm power off`（或 `config.yaml` 中 `power: off`）关闭。
- **`~3 ms` SSH 与内存归还**：`pvm ssh` 改经 `pvm.stream` 连接（按键回显从约 23 ms 降至约 3 ms），QEMU I/O 与数据流线程优先于 vCPU。在 Windows 上配合 pvm-qemu `11.1.3-pvm3` 及更新版本，空闲虚拟机还会将释放的内存归还给 Windows。
- **登录自启与升级**：`pvm autostart dev1 on` 让虚拟机随登录自动启动（就绪前保持能效模式）。`pvm upgrade` 校验发布包、检查 QEMU 兼容性、保存恢复点、替换 `pvm`、重启 daemon 并恢复此前运行中的虚拟机（`--rollback` 可回退，`--no-backup` 不保留旧副本）。自动检查更新默认关闭（`update_check: true` 开启）。

### 在 VPS 上部署出口（`pvm-exit`）

VPS 运行只含服务端功能的 `pvm-exit`。在宿主机上一条命令经 SSH 安装、启动并添加出口：

```bash
pvm exit deploy my-exit --ssh root@vps.example.com
```

SSH 验证 VPS 身份后，证书指纹随一次性 15 分钟邀请串传回，无需手动复制 token。用有 sudo 权限的用户会安装系统服务；`--user-mode` 安装无 root 的 systemd 用户服务并使用用户态 NAT（需管理员执行一次 `sudo loginctl enable-linger USER`）。

为其他电脑生成一次性邀请串，或为手机/笔记本导出标准 WireGuard 配置（含二维码）：

```bash
pvm exit invite my-exit laptop                          # 经 SSH 生成并打印 `pvm exit add` 命令
sudo pvm-exit invite laptop                             # 直接在 VPS 上生成
pvm exit client-config my-exit --output phone.conf      # 普通 IPv4 全局隧道（不含 PVM DNS/分流）
```

<details>
<summary>VPS 服务权限、`ufw` 防火墙、手动安装与 v1.4.x 迁移</summary>

- 系统服务以 `pvm-exit` 用户运行：内核 NAT 仅授予 `CAP_NET_ADMIN` 和 `CAP_NET_RAW`，用户态 NAT 不授予任何 capability。配置位于 `/etc/pvm-exit/config.yaml`。
- 手动安装可选发布页 `.deb`（`sudo apt install ./pvm-exit_<version>_amd64.deb`）或 `scripts/install-exit.sh`（用 `gh` 校验 attestation，无需登录）。
- 邀请串 15 分钟过期（`--ttl` 最长 24 小时），发放仅能注册 peer 的独立 token；可用 `pvm-exit token ls` 与 `pvm-exit token rm <id>` 查看和吊销，`pvm exit rm` 在本机无剩余 peer 时也会吊销它。
- 由 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM v1.4.x 或更早版本 `pvm exit-agent install` 部署的 VPS，用 `pvm-exit init --migrate`（或 `pvm exit deploy ... --migrate`）迁移，保留 token、指纹与 peer；升级到 v1.5.0+ 前请先完成迁移。
- 防火墙需放行 TCP `18443`（控制面）、UDP `18443`（WireGuard over UDP）与 TCP `18444`（WireGuard over TCP），并允许转发 `pvmexit0` 与 `pvmexit1`（将 `eth0` 替换为公网网卡）：

```bash
ufw allow in on pvmexit0
ufw allow in on pvmexit1
ufw route allow in on pvmexit0 out on eth0
ufw route allow in on pvmexit1 out on eth0
```

详见 [SKILL.md](SKILL.md#standard-flow-deploy-an-exit-over-ssh)。

</details>

### 双源 QEMU、镜像与宿主机

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 只按绝对路径运行你用 `pvm qemu` 选定的构建，从不在 `PATH` 中查找，也绝不静默切换构建。

- **项目构建**：由 [pvm-qemu](https://github.com/BitterOrange/pvm-qemu) 从 QEMU 签名源码构建并附完整对应源码；仅在 SHA-256 与本版本固定摘要一致时安装。
- **官方构建**：macOS 的 Homebrew、Linux 发行版包（8.2+）或 Windows 上的 MSYS2 UCRT64。

```bash
pvm qemu                           # 已有构建、默认构建和推荐版本
pvm qemu install -y                # 安装推荐的项目构建
pvm qemu use official              # 使用 Homebrew、发行版或 MSYS2 的 QEMU
pvm qemu check --default           # 退出码 0 正常，3 未配置，1 不合格
pvm qemu gc -y                     # 清理旧版本留下的目录
pvm qemu use official --vm dev1    # 固定一台已停止的虚拟机；用 default 恢复跟随默认
pvm qemu use --vm dev1 --virgl     # Windows：开启 virgl GPU（或 --no-virgl）
```

- **支持的镜像**：`ubuntu:26.04`、`ubuntu:24.04`、`debian:13`、`debian:12`。
- **支持的宿主机**：arm64 的 macOS、amd64 的 Linux、amd64 的 Windows（原生 WHPX 或 WSL2）。
- 虚拟机始终与宿主机同架构，不做跨架构模拟。Linux arm64 版本仅用于 VPS 出口。

<details>
<summary>校验门槛、Windows PerfVM（AVX）与 virgl GPU 详情</summary>

每个构建在首次使用前及二进制变动后，都必须通过版本、加速器、设备、冒烟启动与固件检查；被改动的项目构建会被拒绝。RAM 快照仅能恢复到写入它的同一构建与同一 CPU 配置。固定构建校验失败时会直接报错停止对应虚拟机，绝不换用其他构建。

在 Windows（WHPX）上，运行于已验证 pvm-qemu 构建（见 `pvm qemu ls` 的 `PERFVM` 列）的虚拟机都是 **PerfVM**，享有宿主机 CPU 特性（含 AVX）。官方构建运行不带 AVX 的兼容 CPU。如遇问题，可在 `~/.pvm/config.yaml` 中设置 `perfvm: off`，下次启动起全部改用兼容 CPU（需先用 `pvm snapshot rm dev1` 删除已有快照）。

在 Windows 上可按虚拟机开启 **virgl GPU**（默认关闭）：`pvm create --virgl` 或 `pvm qemu use --vm dev1 --virgl`（需 `pvm qemu ls` 的 `VIRGL` 列支持，Windows 为 `11.1.3-pvm2`+，且镜像自带 TigerVNC 1.14+，如 Ubuntu 26.04 和 Debian 13）。`--virgl` 与 `--no-virgl` 均支持在虚拟机运行中预约，于下次冷启动生效；若旧镜像已开启 `virgl`，`pvm app` 和 `pvm desktop` 会自动回退到 `Xvfb` 软件绘制并提示 `--no-virgl`。客户机 OpenGL 经 virglrenderer 与 ANGLE（Direct3D 11）在宿主机 GPU 上运行；Windows 上默认将 QEMU 和 Xpra 绑定到核显（`pvm host-gpu [igpu|dgpu|system]`），避免双显卡笔记本因独显唤醒而卡顿。带 virgl GPU 的虚拟机不支持 RAM 快照。Chromium/Electron 应用可用 `pvm app config dev1 --gpu gl` 绘制（更省 CPU，但帧回读比默认软件绘制略少）。客户机见 OpenGL 2.1，仅对 Chromium 报成 3.3（Firefox 支持 WebGL 1 和 2）。

</details>

## 隔离架构

<p align="center">
  <picture>
    <source media="(prefers-color-scheme: dark)" srcset="docs/assets/architecture-zh-dark.svg" />
    <source media="(prefers-color-scheme: light)" srcset="docs/assets/architecture-zh-light.svg" />
    <img alt="PVM 隔离与 Fail-Closed 断网保护架构图" src="docs/assets/architecture-zh-light.svg" width="960" />
  </picture>
</p>

- **控制面**：`pvm` CLI 与 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 经本地 socket 连接 `pvm daemon`，统一编排 `pvm-gw1` 与各开发虚拟机。
- **仅宿主机发起的 `pvm.stream`**：在 `virtio-serial` 上复用 `~3 ms` SSH、Xpra 原生应用窗口、桌面通知及虚拟 USB FIDO2 通行密钥请求（`1209:F1D0`）。
- **Fail-Closed 数据面**：开发虚拟机没有直连宿主机网卡的通路；所有流量必经 `pvm-gw1` 完成 Fake-IP DNS、分流规则组匹配与 `nftables` 强制隔离，再经 WireGuard、WARP 或 Mihomo 出网。

## 使用边界与文档导航

在将 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 用于敏感场景前，请了解以下边界：

- **虚拟机隔离边界，而非绝对匿名**：<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 在 QEMU 与内核边界隔离宿主机、虚拟机与网络路径；你在应用内主动粘贴、上传或登录的内容仍由你自行负责。
- **仅支持宿主原生架构**：桌面端不做 x86/ARM 跨架构模拟。
- **Windows 原生与 WSL2 差异**：原生 WHPX 后端没有 virtio-9p（`/share`），共享目录请使用[受控工作区](#受控工作区)。
- **规则组默认拦截未命中流量**：与旧全局规则不同，规则组中未命中任何规则的连接将被直接丢弃。

| 你要做什么 | 从这里开始 |
| :--- | :--- |
| 查阅面向人和 AI Agent 的完整手册（`pvm skill`） | [SKILL.md](SKILL.md) |
| 了解信任边界、凭据、QEMU 与网络校验（`pvm security`） | [SECURITY.zh-CN.md](SECURITY.zh-CN.md)（[English](SECURITY.md)） |
| 编写或签名 `.pvmapp` 应用插件（OpenSSH `SSHSIG` ECDSA P-384） | [docs/plugin-spec/v1.zh-CN.md](docs/plugin-spec/v1.zh-CN.md)（[English](docs/plugin-spec/v1.md)） |
| 深入阅读各子系统设计规范 | [gui.md](docs/design/gui.md) · [app.md](docs/design/app.md) · [workspace.md](docs/design/workspace.md) · [qemu.md](docs/design/qemu.md) |
| 查看路线图与历史发布说明 | [docs/roadmap.md](docs/roadmap.md) · [docs/release-notes](docs/release-notes) |
| 参与开发或查阅仓库协作规范 | [AGENTS.md](AGENTS.md) |

## 路线图

**高优先级：**
- `pvm app`：更快的窗口编码（`scroll` 滚动矢量复用、移除 `webp`、原生 `rgb32` 直发、放宽 `lz4` 无损阈值、AVX2 视频子区域、合成滚动、`ivshmem` 共享内存）
- WHPX 在电池与非高性能电源计划下的冷启动提速（2 核网关并精简预建 PCIe 根端口、精简网关用户态、精简客户机启动服务）
- 跨虚拟机单向受控访问（通过单向授权提供 `browser` Playwright MCP/CDP、`desktop` VNC 桌面与受限 `exec` 命令执行，无需同机分流或暴露宿主机）

**接下来：**
- <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop：托盘图标
- `pvm desktop --modern`（桌面作为宿主机窗口）成为默认
- WSL2 上的 `pvm app`
- WHPX 上的 PerfVM：在 AMD 主机上做长时间测试

**近期版本**（完整说明见 [Releases](../../releases)）：

- **v2.0.1**（即将发布 / `master`）：经 `sshsig` 签名的 `.pvmapp` 插件生态、命名故障转移出口组（`pvm exit group`）与分流规则组（`pvm route group`）、可断点续建且全程走选定出口的虚拟机创建流程与横向多步创建向导、按虚拟机隔离的 Passkeys/WebAuthn（`--passkeys host`）与宿主通知转发（`--notifications on`）、多文件与文件夹剪贴板复制/拖放、`pvm image` 生命周期管理与并行多协议出口测速、Windows 默认核显偏好（`pvm host-gpu`）与对称 `--virgl`/`--no-virgl` 预约、基于客户机 `Xtigervnc` XInput 2.2 `pvm-xinput` 的原生 Windows 触屏支持（`--touch scroll|mouse|off`）与弹窗 Z 轴层级/工作区尺寸自动收敛，以及网关出口隧道销毁死锁与"新建工作区"弹窗修复。
- **v2.0.0**：跨 macOS、Linux 与 Windows 的 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop（支持自更新、镜像管理、出口测试与 Windows 资源管理器菜单）；`pvm qemu` 固定 `pvm-qemu` 与官方构建选择、WHPX PerfVM AVX 配置、Windows `eco`/`perf` 负载调度与 `pvm autostart`、基于 `Xtigervnc` DRI3 的 Windows `virgl` GPU、带 SSH 部署与一次性邀请的 `pvm-exit`、Mihomo 订阅出口、`pvm.stream` 低延迟 SSH/Xpra 多路复用、`pvm workspace` 以及 `pvm check`/`audit`/`diag`/`doctor`/`dashboard`。
- **v1.3.x**：初始 CLI、故障关闭的 WireGuard/WARP 出口路由、黄金镜像烘焙、内置应用目录、窗口缩放与输入法、端口映射、快照与克隆。

## 开发

构建使用 Go 1.27.5 和 garble v0.18.0，两者版本都在 CI 中固定。

```bash
go install mvdan.cc/garble@v0.18.0
./script/build.sh
go test ./...
```

- Windows 上先安装 Git for Windows、Go 和 garble，然后在 PowerShell 里运行 `.\script\build.ps1`，生成 `pvm.exe`。
- `./script/build-desktop.sh` 为当前宿主系统（或 `PVM_DESKTOP_TARGET=darwin|linux|windows`）把 <img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM Desktop 构建到 `dist/desktop/`，需要 Node.js 24（Linux 另需 GTK/WebKitGTK 开发包）；`script/desktop/package-darwin.sh` 和 `script/desktop/package-linux.sh` 分别组装 DMG 与 `.deb`。`cmd/pvm-desktop` 由 `desktop` build tag 隔离，普通 `go build ./...` 和 `go test ./...` 不需要 Node.js 或图形开发包。
- 不要在 Windows 上运行全量 `go test ./...`：测试套件按 Unix 编写，许多测试会因无关原因失败。请只运行相关的定向测试（如 `go test ./internal/qemu -run Accel`），全量测试放在 Linux、macOS 或 WSL2 上。
- 任何构建都不包含 QEMU。CI 会对照 pvm-qemu 的发布和构建证明核对固定的构建。

## 许可证

<img src="docs/assets/appicon.svg" alt="" width="14" height="14" align="absmiddle" /> PVM 以 [MIT 许可证](LICENSE)发布。第三方许可证见 [THIRD_PARTY_LICENSES](THIRD_PARTY_LICENSES)。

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

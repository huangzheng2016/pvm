# pvm 安全：边界与验证

[English](SECURITY.md) | 简体中文

本文是 [SECURITY.md](SECURITY.md) 的中文译本，供阅读参考；两者不一致时以英文版为准。`pvm security` 打印的是英文版。

pvm 提供本地 QEMU 开发虚拟机和可配置的网络路由。它不保证匿名、不保证虚拟机无法被识别、不提供新的第三方应用身份，也不保证任何服务的账号或风控结果。

## 要点

- **受信任的部分**：宿主机用户和系统、pvm daemon、选定的 QEMU 构建、客户机内核、网关、镜像发布方和出口提供方。
- **虚拟机之间不是沙箱**：同一集群的虚拟机共享一个二层网络。不要把互不信任的客户机放在一起。
- **失败即断网**：选了出口后，隧道断开时虚拟机断网；路由为 `noexit` 或指向未登记的出口时同样断网。只有显式的 `direct` 和 `internal` 规则例外。
- **个人数据不会自动进入虚拟机**：宿主机的 `~/.ssh`、`~/.gitconfig` 和个人文件不会被拷进去。但挂载、`/share` 和你自己运行的命令仍可能把它们带进去。
- **机密要保管好**：pvm 数据目录里有密钥、token 和密码。保持它私有，分享任何内容前先检查。
- **在依赖它传输敏感流量之前，测试你自己的部署**，包括隧道断开的情况。

## 威胁模型

宿主机用户、宿主机操作系统、pvm daemon、用 `pvm qemu` 选定的 QEMU 构建、客户机内核、网关、镜像发布方和所选出口提供方都是受信任的组件。宿主机管理员可以读取虚拟机的磁盘、内存和凭据。被攻破的网关或出口可以看到网络目的地和未加密的流量；应用层 TLS 仍然必要。

同一集群的虚拟机共享一个网关和一个二层网络。网关会校验配置好的源 IP/MAC 对，但它们不是密码学身份，也不是按端口绑定的源地址。客户机管理员可以冒充另一台已登记虚拟机的地址对。不要混用互不信任的客户机，也不要指望这些检查能困住拥有 root 权限的恶意客户机。这种威胁模型需要独立的宿主机环境和独立控制的网络。

## 宿主机与客户机的权限

### 宿主机二进制和 daemon

宿主机上的 `pvm` 二进制提供完整的 pvm 控制面，以宿主机用户的文件和进程权限行事。它可以管理所有本地虚拟机、集群路由、宿主机路径挂载、出口登记和保存的凭据。因此，能访问宿主机账户或 pvm 数据目录，就不止能影响某一台客户机。

在 Windows 上，daemon 使用本机回环 TCP 而不是 Unix socket，除 `/v1/health` 外的所有 API 都需要 `~/.pvm/run/admin.token` 中的 bearer token。这个 token 是本地控制面凭据，必须保密。

### PVM Desktop

PVM Desktop（macOS、Linux 和 Windows 上的 `pvm-desktop`）是同一个 daemon 和命令行的另一个客户端，以宿主机用户身份运行，权限与宿主机 `pvm` 二进制相同。它不增加任何权限，也没有自己的命令。

- 它不打开任何网络监听：窗口页面由进程内存提供。
- 每个改动都以参数数组的形式运行 `pvm` 命令行，从不经过 shell，并且名称先通过命令行自己的检查。在 macOS 或 Linux 图形会话中启动时，应用会从用户的登录 shell 读取环境变量（5 秒超时）以恢复 `PATH` 和 `SSH_AUTH_SOCK`；除这次环境探测外，不会执行 shell 启动文件中的其他命令。
- daemon 的管理 token、出口 token 和私钥只留在应用的 Go 后端，从不发送给窗口。在“添加出口”表单里输入的 token 会写入 pvm run 目录下的私有文件，传给 `pvm exit add --token-file`，之后删除，失败时也会删除；如果应用在命令执行中被杀掉而留下文件，下次启动时会删除它。token 从不出现在命令行上，包含它的输出行会被遮盖。
- 用“创建”表单建的虚拟机先以停止状态创建，设好出口后才启动，所以不会用别的出口启动；如果设置出口失败，虚拟机保持停止。
- 来自虚拟机和 daemon API 的文本都按文本显示，从不当作 HTML 解析。
- 应用图标来自虚拟机。daemon 只接受开头字节与类型相符、不超过 256 KiB 的 PNG 和 SVG 文件，窗口只把它们当作图片显示，此时 SVG 不运行脚本，也不加载任何内容；窗口的内容策略只对图片允许 `data:` URL。
- “登录时打开应用”只在用户请求时写入当前用户的自启项：Windows 为 `Run` 注册表值（卸载程序会删除），macOS 为 `~/Library/LaunchAgents` 下的 LaunchAgent plist，Linux 为 `~/.config/autostart` 下的 `.desktop` 文件。
- 在 Windows 上，pvm Desktop 每次启动时，会把自己的 AppUserModelID（`System.AppUserModel.ID`）写入用户开始菜单和任务栏固定项里指向自身 `pvm-desktop.exe` 且不带参数的普通快捷方式；不改动其他属性，也不碰其他快捷方式。
- daemon 的登录服务（`pvm daemon install`）以当前用户身份在登录时运行（Windows 最低权限计划任务、macOS LaunchAgent 或 Linux systemd user unit），负责启动用 `pvm autostart` 设置的虚拟机。daemon 发现旧版本留下的服务文件时，会为同一程序和同一用户仅重写磁盘上的文件，不重启正在运行的 daemon；属于其他 `PVM_HOME` 的服务不碰。在 Windows 上，daemon 还会把 QEMU 提到高于正常的优先级、其中的 vCPU 线程设为最低，并在 CPU 集和节能状态之间移动 vCPU 线程；这些只改变它自己启动的进程的调度。

### 客户机二进制和通道

- Linux 客户机使用单独的二进制，只有 `agent`、`map` 和 `skill`。它没有宿主机的生命周期、路由、挂载、出口或 `security` 命令。
- 客户机内的每个本地用户都能使用 `map`；请求不带虚拟机名。daemon 根据该客户机的 virtio-serial 通道确定虚拟机身份，列出、添加和删除都只限于这台虚拟机自己的映射。这些映射仍会在宿主机回环地址上创建通往当前虚拟机的监听。
- 每台虚拟机都有一个 `pvm.stream` virtio-serial 端口，用于显示、测量和 TCP 端口映射的数据流。只有宿主机 daemon 能在上面打开数据流，且只能指定客户机 agent 固定白名单里的目标（`novnc`、`xpra:<uid>`、剪贴板目标、指向客户机回环的 `tcp:<port>`）。客户机无法打开数据流、无法借它连接宿主机地址或访问网络，因此虚拟机的出网路径和 kill-switch 不受影响。经 `pvm.stream` 承载的 TCP 端口映射只能到达该虚拟机内的 `127.0.0.1:<port>`，不占用网关的 slirp socket。daemon 只通过自己的认证 API 暴露这些数据流。
- `pvm ssh`、工作区传输和 `pvm ssh-config` 通过 `pvm __ssh-stream <vm>` 连接用户虚拟机的 sshd：daemon 经自己带认证的 API，在该虚拟机的 `pvm.stream` 端口上打开 `tcp:22` 数据流，ssh 仍然用这台虚拟机的 pvm 密钥认证虚拟机用户。网关虚拟机不再位于这条路径上；没有该端口的虚拟机回退到经网关的跳转。
- 精简的命令集并不是操作系统层面的权限沙箱。客户机 agent 服务以 root 运行并接受来自宿主机的执行请求，所以宿主机对客户机保有完全控制。`pvm security` 是宿主机命令，有意不放进客户机二进制。

### 状态页

`pvm dashboard` 单独打开一个本机回环 HTTP 监听，只响应 `GET`：一个单文件 HTML 页面，以及一个脱敏的 `/api/snapshot`，后者由放在 URL fragment 里的 128 位随机 token 保护（以 Bearer 头发送）。它拒绝非回环的 `Host` 头（防 DNS 重绑定），设置严格的 `default-src 'none'` CSP，不提供任何修改接口。

### 应用作为宿主机窗口

`pvm app` 以虚拟机用户身份运行 Xpra 服务端，只监听其运行目录里的 unix socket，并使用每台虚拟机单独的密码；宿主机客户端经由 daemon 的回环监听、通过 `pvm.stream` 连接它。窗口标题以虚拟机名结尾，所以虚拟机窗口无法靠标题冒充宿主机窗口。剪贴板和文件传输默认关闭，用 `pvm app config` 按虚拟机设置：

- **剪贴板**：Xpra 客户端即使在自己的窗口都没有焦点时也会发送宿主机剪贴板，所以 pvm 从不让 Xpra 把宿主机内容带进虚拟机。宿主机内容只经 pvm 自己的桥进入，只在该虚拟机的某个窗口位于前台时进入，且从不发送密码管理器标记为 `ExcludeClipboardContentFromMonitorProcessing` 的内容。除非虚拟机的策略允许，daemon 会拒绝剪贴板数据流。
- **拖放**：开启拖放时，拖到虚拟机窗口上的文件会上传到虚拟机，但不会在里面被打开；虚拟机发给宿主机的文件需要用户在宿主机对话框里确认。关闭拖放时，客户端在两个方向上都拒绝文件传输。
- **通知**：`--notifications on`（默认 `off`）经由 `pvm.stream` 将虚拟机内的 `org.freedesktop.Notifications` 转发到宿主机系统通知中心。宿主机侧会移除客户机传入的标记、图标与动作按钮，截断标题与正文，限制突发频率，并强制加上 `[<vm>]` 前缀以防冒充宿主机系统提示。除非虚拟机策略允许，daemon 会拒绝通知数据流。
- **通行密钥**：`--passkeys host`（默认 `off`）在虚拟机内暴露一个由宿主机加密凭据库驱动的虚拟 CTAP2 FIDO2 设备（`/dev/uhid` -> `/dev/hidraw*`，仅虚拟机用户可读写），凭据库以 AES-256-GCM 加密保存在宿主机 `~/.pvm/vms/<vm>/app/passkeys.enc`（密钥位于 `passkeys.secret`，AAD 绑定虚拟机名）。私钥永不进入虚拟机，宿主机自身的通行密钥与其他虚拟机的凭据库也永不互通。每次创建凭据与登录签名都必须经过宿主机系统验证（Windows Hello、macOS Touch ID / 密码或 Linux 确认弹窗），且明确展示 `[<vm>]`、依赖方域名和账号。损坏的密钥或凭据库文件会直接报错拒绝使用，绝不静默覆盖。

应用显示环境的 Secret Service 密钥环用 `pvm app config <vm> --keyring off|host` 按虚拟机设置：

- `off`，新虚拟机的默认值：pvm 不碰密钥环。显示环境没有登录过程来解锁它，所以把机密存在那里的应用可能会询问密码；这些机密受什么保护，取决于用户自己怎么设置密钥环。
- `host`：虚拟机的 `login` 密钥环用 pvm 保存在宿主机上的随机密码加密（`~/.pvm` 下该虚拟机 app 目录中的 `keyring.secret`），在任何应用启动前经 SSH stdin 发送以解锁密钥环。虚拟机里的机密（比如 Claude Desktop 的登录信息）在磁盘上是加密的。能读取宿主机 `~/.pvm` 的人能读到这个密码。密钥环解锁期间，虚拟机用户和虚拟机内的 root 能读取其中的机密。pvm 从不更换这个密码，也从不改动带有非 pvm 设置的密码的密钥环：这种情况下 `pvm app` 会拒绝启动应用。
- 在已有未加密 `login` 密钥环（空密码，如无密码桌面登录所创建）的虚拟机上显式启用 `host` 时，会用 `host` 密码将它加密，从而保留其中已有的机密。未启用 `--keyring host` 的虚拟机不会被改动。

`pvm app install` 和 `pvm app upgrade` 通过客户机 agent 在虚拟机内以 root 运行目录和应用插件脚本：

- 内置应用（`firefox`、`gedit`、`thunar`）编译在 `pvm` 二进制中；厂商和第三方应用（`claude-code`、`claude-desktop`、`codex` 及社区插件）以 `.pvmapp` 插件包形式存放在宿主机 `~/.pvm/apps/`（规范见 `docs/plugin-spec/v1.zh-CN.md`）。
- 远程插件源索引（`index.json` + `index.json.sig`）与独立 `.pvmapp` 包均在纯 Go 中使用 OpenSSH `SSHSIG`（默认 `ecdsa-sha2-nistp384`，同时接受 `ecdsa-sha2-nistp521` 和 `ssh-ed25519`，拒绝 `ssh-rsa`/`ssh-dss`）与逐包 SHA-256 校验。默认官方源 `official` 在 `pvm` 中固定其 ECDSA P-384 公钥（`SHA256:Z3HUI0D1YUwiVvCMDedn80FjovmbhvsYJMXRfNpEGc4`）。安装未签名的本地包必须显式传入 `--allow-unsigned`，覆盖内置应用或来自其他来源的同名插件必须显式传入 `--override`。
- 宿主机侧的 `pvm app source sync` 和 `pvm app plugin install` 仅获取轻量的 `.pvmapp` 配方元数据与脚本；所有实际的应用软件包下载均在虚拟机内进行，经虚拟机的路由和出口出网，受与其他流量相同的 fail-closed kill-switch 约束。
- 宿主机配方同步不会静默修改已有虚拟机；虚拟机内软件升级仅在用户显式执行 `pvm app upgrade` 时运行。官方 Anthropic 插件（`claude-code`、`claude-desktop`）在各自插件脚本中固定了 Anthropic APT 密钥指纹；`codex` 经 HTTPS 获取 OpenAI 安装脚本并以虚拟机用户身份运行。

## 共享文件与缓存一致性

默认共享的内容：

- 新的用户虚拟机有一个私有、可读写的 `/share`，由它自己的虚拟机目录提供。`--share none` 关闭这个导出；`--share global` 显式使用公共的 pvm 共享目录。
- 已有虚拟机保持原来的共享模式；升级不会悄悄移动用户文件。
- 克隆得到一个空的私有共享；宿主机共享目录的内容不会随磁盘一起复制。
- 烘焙虚拟机和网关虚拟机不导出默认的宿主机共享。

额外挂载：

- 它们使用 `security_model=none` 和 `access=any`，客户机 uid 与宿主机 uid 对齐，以宿主机用户的权限暴露宿主机文件。
- 全局共享和共用的额外挂载可能在虚拟机之间传递机密、可执行代码和标识信息。
- `pvm mount --read-only` 既在 QEMU 后端强制只读，也设置客户机的挂载选项；添加或删除只读挂载需要虚拟机处于停止状态。

pvm 拒绝共享的内容：

- `pvm mount` 和 `pvm workspace` 都拒绝宿主机主目录、文件系统根目录、pvm 数据目录，以及包含已知凭据文件或目录的文件夹：`.ssh`、`.aws`、`.gitconfig`、`.npmrc`、模板后缀以外的 `.env` 文件、`*.pem`/`*.p12`/`*.pfx`，以及 SSH 私钥文件名。
- `pvm mount --allow-sensitive` 会显式跳过这项检查，并给出警告。

单独的磁盘或新的主机名都不能让共享内容变得安全，可读写的共享仍允许客户机修改 `.git/hooks` 和 `.git/config`。只挂载允许客户机读取和修改的数据；不要把宿主机 SSH 密钥、git 配置、凭据或个人文件放进共享目录。

挂载模式：

- `coherent` 使用 `cache=none`，对两边都在读写的文件保持双向可见的基本保证。它不提供多写者事务一致性。
- `readahead`：如果宿主机在客户机仍打开着旧文件描述符时重写或替换了文件，那么在旧描述符关闭之前，即使客户机新打开的描述符也可能看到旧内容。不能接受这种可见性延迟时不要用这个模式。

## 网络策略及其局限

出口路由：

- 选了出口时，未匹配规则的 IPv4 流量应走该隧道。隧道失败时，这些流量必须保持断网，而不是改为直连出网，也不是改走集群默认出口等其他出口：每个出口的路由表都以 blackhole 兜底，隧道断开、重连或重建期间流量被丢弃，不会交给下一条路由规则。WireGuard 握手成功本身并不能证明 DNS、TCP、UDP 或 ICMP 转发正常。
- `noexit` 以及指向未登记出口的路由，会在网关上阻断该虚拟机的全部外部出网（上行网络和所有隧道）；它的 DNS 查询，包括命中规则的域名，都返回 SERVFAIL，不会到达任何解析器。集群内的名字、集群内流量、SSH 和端口映射保持可用。
- 规则组中 `--via noexit` 的代理规则会对使用该规则组（或跟随 `pvm route default --via <group>`，此时规则组内未命中的流量也会被末尾的 `noexit` 拦截）的虚拟机阻断其匹配目标：连接匹配域名的请求在网关上被拒绝（该域名仍分配 fake-IP，但从不真正解析），发往匹配网段的流量被丢弃。规则生效前 guest 已解析过的域名会沿用缓存里的真实地址，直到缓存过期；要让域名屏蔽立即完整生效，需在 guest 里执行 `resolvectl flush-caches`，并重启自带 DNS 缓存的程序。
- 显式的 `direct`、`internal` 和绕过规则是例外。即使虚拟机有默认出口，它们也可能让流量和 DNS 经宿主机上行网络发出。在把一台虚拟机视为“只走出口”之前，先检查完整的规则集。
- 直连出网（包括三层转发的直连虚拟机，以及按直连规则走的 fake-ip TCP/UDP/ICMP 中继）会丢弃私有（RFC1918）、回环、链路本地、CGNAT、基准测试和组播/保留地址，包括 slirp 的宿主机回环（`10.0.2.2`），除非有显式的 `internal` 域名规则或 `direct --cidr` 规则放行。解析到私有地址的普通直连域名规则不会隐式放行局域网访问。
- 发往出口的流量在网关上也做同样的丢弃，不依赖出口本身：链路本地/元数据地址和其他非公网地址不会进入出口隧道。例外是出口服务器自己的隧道内地址（用于探测），以及显式 `pvm route group add <group> proxy --cidr <subnet> --via <exit>` 规则（绑定到虚拟机或集群默认线路）发往该出口的网段，后者还需出口服务器在配置里用 `domain_allow_cidr` 放行。

准入与暂停：

- `pvm route pause` 把虚拟机放进 nft 的 `paused4` 集合并阻止中继拨号，切断外部出网，同时保留集群内部链路和宿主机端口映射。
- `pvm route require-check` 还要求网关上有一份通过的 `pvm-check/1` 报告和一个 90 秒、属主为 root 的租约文件（`/run/pvm/grants.json`）；未验证的虚拟机处于 `unverified4`，租约过期会撤销访问并清空 conntrack。

Mihomo 出口：

- Mihomo 出口（`pvm exit import`）作为独立的 GPL-3.0 进程在网关虚拟机内运行，使用受限的 systemd unit（`DynamicUser=yes`、`ProtectSystem=strict`、`NoNewPrivileges=yes`），配置仅 root 可读（`/etc/pvm/mihomo/<name>.yaml`，`0600`），SOCKS5 监听只在回环地址上。
- 订阅凭据在宿主机上以 `0600` 保存，只推送到网关，从不进入开发虚拟机。
- 节点测试（对 Mihomo 出口执行 `pvm exit test`，以及 daemon 每 30 分钟的检查）会把带节点凭据的测试配置以 `0600` 权限写到网关的 `/tmp`；`pvm-gateway` 把它移到私有目录，以 `nobody` 身份运行一个临时内核，每个节点一个仅监听本机的 SOCKS 入口，其他流量一律拒绝，测试结束后删除内核的文件。测试请求经各节点发往 `www.gstatic.com` 和 `speed.cloudflare.com`，从不承载虚拟机流量。
- 订阅链接（`pvm exit import --subscription`）含有服务商的 token：建议通过标准输入（`-`）或 `--subscription-file` 从文件读取，避免留在 shell 历史和进程参数中；链接单独保存在 `~/.pvm/exits/sources/<name>.url`（`0600`），输出、错误和日志中只显示主机名。导入和每次更新时由宿主机直接通过 https 下载，因此服务商会看到宿主机的公网地址；请求中不出现 pvm 字样。宿主机只连接解析为公网地址的订阅服务器（拒绝回环、内网、链路本地与保留地址，含重定向与 DNS 重绑定场景），节点配置中的私网与保留地址也会在导入时被过滤。更新从不自行切换节点：链路中的节点从订阅中消失后，保留旧的设置，直到用户选择其他节点；下载失败或被网关上的 Mihomo 拒绝的更新会保留之前的配置。
- 如果 Mihomo 监听不可达，或出口违反了 `--ip-mode` 漂移基线（或解析到中国大陆），`MarkForExit` 会失败即断网，并重置正在进行的中继连接。

DNS 和 IPv6：

- 走默认出口的域名经出口解析为真实的 IPv4 地址。显式的代理域名规则使用 fake-IP 映射。受支持的出口 DNS 查询不得悄悄回退到宿主机解析器。
- 受管集群只支持 IPv4，丢弃转发的 IPv6，并在 fake-ip、直连和内部 DNS 路径上屏蔽 AAAA 应答。导出的标准 WireGuard 客户端配置只覆盖 IPv4；客户端必须自行关闭或限制 IPv6。
- 域名规则只影响经网关 DNS 的解析。硬编码 DoH 的应用可以绕过这些规则。屏蔽已知的公共 DoH/DoQ 解析器地址无法屏蔽所有加密 DNS 服务，自定义的 HTTPS 解析器仍可能经所选路由访问到。pvm 不解密 HTTPS 来分类流量。

其他局限：

- 基于 SFTP 的工作区（原生 Windows 的反向 sshfs）拒绝客户机写入 `.git`、`.hg`、`.jj` 和 `.sl` 路径；9p 可读写共享无法在宿主机按路径过滤，所以拥有 9p 可读写共享的客户机仍能修改 `.git/hooks` 和 `.git/config`。
- 宿主机回环地址上的端口映射对宿主机上的其他进程可见。
- 桌面会话没有单独的 XFCE 登录，锁屏已关闭。VNC 密码放在 noVNC URL 的 fragment 里，所以不会出现在 HTTP 请求中，但在终端输出和浏览器历史里仍是机密。`pvm desktop --public` 会显式把桌面暴露到网络上，能连到该端口的人都可以尝试密码。pvm 不为它的 HTTP/noVNC 连接提供 TLS；请在可信网络或经过认证的加密隧道中使用。桌面 URL 含有机密，不要分享。

路由策略是一个有回归测试覆盖的安全目标，并不能证明每一种宿主机/内核/QEMU 配置都不会泄漏。在依赖它传输敏感流量之前，请测试实际部署，包括隧道断开的情况。

## QEMU 构建

pvm 只运行用 `pvm qemu` 选定的 QEMU 构建，从不在 PATH 中查找。来源有两种。

- **项目构建**：由独立的 pvm-qemu 仓库的发布 workflow 从上游发布源码包构建。源码包必须带有 QEMU 发布密钥的有效签名并与固定的 SHA-256 一致，只叠加该仓库公开的上游补丁。每个发布都公开完整的对应源码，包括捆绑库的源码。`pvm qemu install` 只接受 SHA-256 与本 pvm 版本固定摘要一致的归档（下载的或用 `--file` 指定的）；本仓库 CI 已用 `gh attestation verify` 对 pvm-qemu 仓库、其发布 workflow 和 tag 核对过这些摘要。本版本未固定的 tag 需要 `--unpinned`，并在你的机器上用 `gh` 做同样的核对。pvm 的发布可以撤回某个构建；之后 pvm 会拒绝用它启动新的虚拟机。
- **官方构建**：本平台渠道安装的 QEMU：macOS 的 Homebrew、Linux 发行版的软件包，以及 Windows 上 qemu.org 链接的 MSYS2 UCRT64。pvm 不下载、不重新打包、也不为它担保，依赖该渠道自己的校验。

两种来源都要通过的检查：

- 首次使用前和二进制变化后：按宿主机的最低版本、加速器和设备探测、用 pvm 自己的参数试启动、固件检查，macOS 上还需要带 com.apple.security.hypervisor 的有效签名。
- 项目构建会逐文件核对，之后每次启动核对大小和修改时间；文件被改动的构建会被拒绝。
- 这些检查用于发现意外或不完整的改动；它们不防范受信任的宿主机用户。
- 被包管理器替换过的官方构建会重新检查，变化会记入日志并在 `pvm daemon status` 中显示。pvm 从不自行换用其他构建。

快照和缺少构建的情况：

- RAM 快照只能恢复到写入它的同一构建（构建 id 加 qemu-system 的 SHA-256）和同一 CPU 参数；如果虚拟机启动后其 QEMU 在磁盘上发生了变化，pvm 拒绝为它做快照。原生 Windows（WHPX）用任何构建都不支持 RAM 快照。
- 没有可用构建时 daemon 照常运行，但不启动任何虚拟机；因此无法恢复的集群会被标记为 blocked：pvm 不恢复它的端口中继、转发和 agent，所以仍在其中运行的虚拟机没有网络路径。
- 固定到某个构建的虚拟机只在该构建上运行：构建缺失、被撤回或不合格时，虚拟机不会启动；固定到它的网关会像上面一样让所在集群变为 blocked。

CPU 配置：

- 在原生 Windows（WHPX）上，虚拟机默认不使用 XSAVE（`-cpu host,-xsave`，客户机内核参数 `noxsave`），除非它的构建是 `pvmqemu.json` 声明已通过 PerfVM 验证的构建，此时它使用宿主机的 CPU 特性，包括 AVX。QEMU 的 WHPX 后端不论 `-cpu` 怎么写，都会把宿主机的 CET 位通过 CPUID 透传给客户机（qemu-project/qemu#5031），所以 PerfVM 配置还会在客户机内核中关闭用户态影子栈和 IBT（`clearcpuid=user_shstk,ibt`），内核会因此标记为 taint。影响客户机 CPU 行为的能力声明只来自 `pvmqemu.json`，从不来自归档或探测。
- pvm 改动内核参数后会检查客户机的 `grub.cfg` 和 `/proc/cmdline`；参数缺失时会停止虚拟机，它下次以 `qemu64` 启动。在 `config.yaml` 中设置 `perfvm: off`，所有虚拟机下次启动时都不再是 PerfVM。

virgl GPU：

- 只有在你启用它（`--virgl`），并且所用构建既在 `pvmqemu.json` 中声明带有 virgl、又经探测确有该设备时，虚拟机才有 virgl GPU；否则虚拟机不会启动，pvm 绝不会在缺少所要求 GPU 的情况下启动它。新建或新启用还要求镜像具备 TigerVNC 1.14+（Ubuntu 26.04、Debian 13）；若旧镜像已开启 `virgl`，`pvm app` 和 `pvm desktop` 会自动回退到 `Xvfb` 软件绘制。在 Windows 上，QEMU 与 Xpra 默认通过 `HKCU\Software\Microsoft\DirectX\UserGpuPreferences` 偏好核显（`pvm host-gpu [igpu|dgpu|system]`）。
- 启用后，客户机把 OpenGL 命令流发给 QEMU 进程内的 virglrenderer，后者通过 ANGLE（Direct3D 11）和宿主机显卡驱动在宿主机 GPU 上执行。这是客户机可以触及的一大片攻击面：virglrenderer、ANGLE 或驱动中的漏洞可能让客户机使 QEMU 崩溃、读取 QEMU 进程的内存，或经由驱动影响宿主机。不带它的虚拟机没有这些风险；只对你愿意如此信任其中软件的虚拟机启用。
- pvm-qemu 从固定的发布归档构建 virglrenderer，所加补丁随发布公开，尚未进入上游。
- 此时虚拟机里的 Xpra 服务端运行在发行版 TigerVNC 软件包提供的 Xtigervnc 上，由它打开 render 节点使用 DRI3。Xvnc 需要一个 RFB 监听端：pvm 给它的是用户私有运行时目录里权限为 0600 的 Unix 套接字，不开 TCP 端口，除套接字权限外没有认证，并关闭来自 RFB 客户端的键盘、指针、剪贴板和改分辨率请求；唯一的客户端是 Xpra 服务端自己挂上的一个，它不读取任何画面。pvm 通过 ACL 让虚拟机用户访问 render 节点。
- QEMU 无法保存 virgl GPU 的状态，所以这类虚拟机没有 RAM 快照。

## 镜像与烘焙

基础镜像：

- 下载内容会与经 HTTPS 从发行版获取的校验和比对。这能发现损坏或不一致的下载；pvm 不单独验证发行版签名密钥，而是信任 HTTPS 端点和宿主机的信任库。
- golden 镜像还包含从基础镜像配置的软件源安装的软件包。烘焙不会把不可信的基础镜像变成可信的。
- 如需独立的镜像签名验证，使用 `pvm image fetch --keyring /trusted/distribution.gpg <image>`。这需要 `gpgv`，以及一个你已独立核实来源和内容的密钥环；其中每把密钥都会被信任。缺少签名或签名无效时直接失败、不回退，缓存的镜像也一样。不会自动下载任何发布方密钥，签名也不能保证镜像是最新的。

pvm 的发布：

- 发布安装脚本和自升级除了核对 `SHA256SUMS`，还要求 `gh attestation verify`，把归档绑定到本仓库、发布 workflow 和所选 tag。这意味着信任 GitHub 和获授权的 workflow；它不能防范获授权者做出的恶意源码改动。没有匹配证明的下载会被拒绝。安装脚本（`scripts/install.sh`、`scripts/install-exit.sh`）、`pvm upgrade` 和 `pvm exit deploy` 都不登录就从 GitHub API 取得公开的 attestation，再用 `gh attestation verify --bundle` 离线校验，所以要装 `gh`，但不需要任何 GitHub 凭据；API 连不上、拒绝请求或没有该文件的 attestation 时，什么都不安装。
- 安装会先准备好所有文件，并保留之前的文件。pvm 不构建也不重新打包 QEMU，`pvm upgrade` 只替换 pvm 二进制，从不改动 QEMU（见上文 QEMU 构建）。
- 安装脚本和 Windows 安装包只替换 pvm 及其自身文件；之后用 `pvm qemu` 设置 QEMU，并经过上文的各项检查；设置失败时 pvm 保持安装，并报告失败。发布不附带 QEMU。

烘焙：

- 构建虚拟机使用宿主机/slirp 出网，并可能使用显式配置的宿主机代理环境变量。它不继承最终虚拟机所选的出口路由。
- 代理凭据不得被 shell 跟踪打印出来，临时代理配置会在成功封装镜像前删除。用 `--keep-vm` 保留的失败构建可能留有凭据和配置日志，请按敏感数据对待。在 qcow2 里删除文件并不等于取证级别地擦除所有底层数据块。
- 成功的烘焙会重置 SSH 主机密钥、machine-id 和 cloud-init 状态，并删除构建用户。它不会重置任意应用的注册、不会吊销凭据，也不为镜像里的每个文件作保证。
- 中断的构建虚拟机可能含有敏感状态，会被保留以供显式检查和删除，而不是按名称前缀自动删除。
- golden 镜像的各个版本作为底层镜像保留。只要还有虚拟机或快照依赖某个 golden 镜像，就不要编辑、替换或删除它。强制关闭客户机不能视为镜像封装成功。

## 凭据与身份

SSH：

- 新虚拟机在 pvm 数据目录下使用各自独立的管理 SSH 密钥。已有虚拟机保留原来的密钥；仍使用最初共用 pvm 密钥的虚拟机，在每台客户机里都暴露同一个可用于关联的公钥标识。
- 克隆只用源虚拟机的管理密钥完成首次身份重置，之后用自己的密钥替换那把已授权的 pvm 密钥，并保留用户自己添加的密钥。
- pvm 不会自动把宿主机的 `~/.ssh` 或 `~/.gitconfig` 拷进客户机。显式挂载、放进 `/share` 的文件、SSH 选项和用户运行的命令仍可能暴露宿主机数据。
- 受管的 SSH、SCP 和网关跳转会忽略个人 SSH 配置，只提供 pvm 密钥，并禁用宿主机 agent 的使用和转发。手动运行的 SSH 可能使用不同的选项；请检查它实际的命令和环境。

出口：

- 出口控制面使用 HTTPS、bearer token 和证书指纹固定；数据面使用 WireGuard。请通过可信渠道核对初始指纹：仅靠首次使用时信任，无法认证第一次连接。`pvm-exit invite` 生成的邀请串带有指纹，它能在多大程度上认证服务器，取决于它经过的渠道：`pvm exit deploy` 经 SSH 取回邀请串，而 SSH 已经认证了 VPS；从聊天软件里粘贴的邀请串，可信程度只等于那个聊天软件。
- `pvm exit deploy` 需要 sudo 密码时，pvm 在宿主机终端上不回显地读取，并经 SSH 连接只发送一次。在 VPS 上它只存在于安装 shell 的一个变量里，通过 stdin 交给 `sudo -S`：不出现在命令行、环境变量和文件中，sudo 执行的命令也拿不到 stdin。密码不会保存在任何地方。
- `pvm exit invite` 经 SSH 在 VPS 上调用那里的 `pvm-exit invite` 生成邀请串，宿主机不保存 admin token，只在出口条目里记下 SSH 地址和选项。邀请串经这条 SSH 连接传回并打印出来由用户转交：它是一次性的机密，只能通过可信渠道发送。sudo 需要密码时直接报错，不会提示输入。
- 出口 token 分角色。admin token 文件和 admin token 可以管理服务器；邀请串发放的 enroll token 只能注册 peer，只能看到和删除自己的 peer，并受 peer 数量上限约束（默认 64）。服务器只保存已发放 token 和邀请串的 SHA-256 哈希（`auth.json`，权限 `0600`）。邀请串只能用一次，会过期：默认 15 分钟，最长 24 小时。`pvm-exit token rm` 吊销 token 时一并删除它的 peer，丢失的宿主机也就失去了隧道。`pvm exit rm` 删掉最后一个 peer 后会吊销本机的 enroll token，服务器上不会留下不再使用却仍有效的 token。
- `pvm-exit` 以无特权的 `pvm-exit` 用户运行，并启用 `NoNewPrivileges`、`ProtectSystem=full` 和 `ProtectHome`。内核 NAT 只授予 `CAP_NET_ADMIN` 和 `CAP_NET_RAW`，但这两项仍能修改 VPS 的网络配置，所以不要让其他程序共用这个用户；用户态 NAT 不授予任何 capability，`pvm-exit init --user` 则完全不需要 root。旧的 `pvm exit-agent install` 服务在用 `pvm-exit init --migrate` 迁移之前仍以 root 运行。
- 优先用 `--token-file` 指向只有所有者可读的普通文件，避免 bearer token 出现在进程参数和 shell 历史中。升级时保留现有服务 unit 的 token 和指纹；遇到证书指纹不符要先查明原因，不要直接固定新值。
- WARP 注册把私钥和设备 token 保存在 `~/.pvm/exits/<name>.json`，权限 `0600`。只有被引用出口的 WireGuard 数据面参数会推送到受管网关；Cloudflare API token 不会。如果注册失败且远端回滚也失败，pvm 会把恢复用凭据保存在权限 `0600` 的 `~/.pvm/exits/<name>.warp-pending` 文件中，并在设备恢复或吊销之前拒绝再次注册同名出口。把这两个文件都当作机密，按恢复说明处理，不要删除待处理状态或重复使用该名称。
- 每份导出的标准 WireGuard 客户端配置及其二维码都含有私钥。每台设备用单独的配置，不要多台设备共用一份。导出的文件、终端回滚内容和二维码都是机密。

机密的总体原则：出口证书、WireGuard 密钥、API token、桌面密码和快照都是机密。保持 pvm 数据目录私有，安全地备份，绝不要公开原始配置文件、`wg` 私钥输出或完整的诊断转储。已有凭据无法读取或不一致时，不得被悄悄替换；请查明原因并恢复应有的文件。

身份：

- 新虚拟机会初始化操作系统的机器标识。克隆在任何启动之前保留源虚拟机实际生效的默认出口，并在首次启动时重新生成主机名、machine-id、管理密钥和 SSH 主机密钥，但会复制用户文件，并可能保留应用自己的标识，比如 AI 客户端的随机 userID、token、浏览器配置文件和缓存状态。快照恢复的是同一个身份和同一份机密。
- 要避免复制已有的客户端注册，请新建虚拟机，或在安装客户端之前克隆，然后按应用支持的方式注册和管理凭据。不要以为克隆或改 MAC/主机名就能得到新的应用身份。pvm 无法阻止通过 OAuth、账单、IP 信誉、共享文件或应用遥测进行的账号关联。
- 时区和语言区域只是便利设置，不能证明地理位置或匿名性。请让应用配置与其支持的部署方式和服务条款保持一致。pvm 无法保证服务的信任评分、遥测行为、付费功能、账号隔离或封禁结果。

## 本地诊断与对外元数据

- **更新检查**默认关闭。在宿主机配置中设置 `update_check: true` 或 `PVM_UPDATE_CHECK=1` 后，会经宿主机出网向 GitHub 发起请求，GitHub 能看到该来源地址。`PVM_NO_UPDATE_CHECK=1` 优先于两者。成功和失败结果都缓存 24 小时。出口服务器的时区建议使用其系统设置或配置中的 `timezone`，不联系任何 IP 地理定位服务。VM 的路由切换到某个出口时，网关会经由该出口查询出口公网 IP 的归属地（依次为 ipwho.is、geojs.io、ipapi.co），与 `pvm check` 的查询相同；除非出口设置了 `--tz`，VM 采用查到的时区。这些服务看到的是出口的地址，不会看到宿主机的地址。
- **日志**：默认不记录成功的域名连接请求。网关维护一个仅 root 可读的 fake-IP 映射文件，供显式运行 `pvm dns ls` 查看；该命令的输出包含浏览目的地，必须保密。含有出口凭据的网关配置仅 root 可读。
- **本地检查**：`pvm audit --privacy` 和 `pvm doctor` 报告配置和权限问题，并隐去可识别的值；它们不验证运行中客户机的流量。
- **诊断包**：`pvm diag [output.zip] [--offline]` 以原子方式写出只含白名单内容的 ZIP，包括清单、经过投影的宿主机/虚拟机/出口元数据（不含原始密钥文件、token 或宿主机挂载源路径）、daemon 以及虚拟机控制台/QEMU 日志的有限尾部，以及 daemon 运行时的实时状态和网关 `journalctl` 输出。已登记的 token、私钥、桌面密码和出口端点会被脱敏，URL 凭据、PEM 块、用户主目录路径和公网 IPv4 地址也一样；私有地址段和文档地址段保持可读，便于诊断路由。分享任何诊断包前请先检查。
- **日志轮转**：daemon 日志在 8 MiB 时轮转（保留两代），写入时脱敏；虚拟机的 `console.log`（8 MiB）和 `console.log.qemu`（2 MiB）在每次 QEMU 启动前轮转（保留一代）。
- **VPS 出口**默认在其管理的各条数据路径上拦截私有、链路本地、元数据、组播和本机目的地，自身的隧道探测和控制服务除外。`--domain-allow-cidr` 会在这些路径上显式放行匹配的目的地，所以条目要尽量窄。本地网卡地址在出口启动时获取；修改网卡地址后请重启出口。这些控制无法让互相敌对的对端免受所有 VPS 管理风险。

## 验证运行中的环境

把下面的示例名称换成实际部署中的名称。真实地址、主机名、token 和命令输出都要保密。

```bash
pvm daemon status
pvm list
pvm route ls
pvm exit ls
pvm mount ls dev1
pvm audit dev1
pvm audit dev1 --privacy
pvm doctor
pvm route explain dev1 example.com
pvm exit test my-exit
```

- 检查路由的默认值、单台虚拟机的覆盖设置、显式的域名/CIDR 例外、已登记的出口和挂载源路径。`pvm audit` 会检查多种网络协议，但只是某一时刻的测试，不能模拟所有故障。WARP 的测试覆盖面比 pvm 的 VPS 出口窄。
- 对于离线的客户机，`pvm exec dev1 <cmd...>` 使用 agent 通道，不需要客户机网络。各就绪状态不同：QEMU 进程在运行，并不能证明 cloud-init、SSH、exec agent 或集群网关已就绪。
- 测试隧道断开时，使用一次性的环境和你自己控制的出口。在出口不可达期间观察宿主机上行网络的 IPv4 流量和 DNS；确认走出口的连接都失败，且没有回退到直连。测试 IPv6、非 A/AAAA 的 DNS、硬编码解析器的请求、分流规则和长连接。不要为了省事停掉共用的生产出口来做检查。恢复出口，而不是把敏感虚拟机改成 `direct`。用 `pvm qemu use` 或 `pvm qemu install --use` 更换 QEMU 构建之后，以及包管理器升级官方构建之后，都要重新测试。
- 分享克隆或快照之前，检查客户机里的注册和机密。运行不可信代码之前，检查 `/share` 和每个额外挂载。
- 保持 QEMU、基础镜像、客户机软件包和 pvm 为最新；`pvm qemu ls` 显示已有构建、默认构建和本 pvm 版本推荐的构建。包管理器升级官方构建后，用旧构建做的 RAM 快照将无法恢复；如果依赖快照，请锁定该软件包（`brew pin qemu`、`sudo apt-mark hold qemu-system-x86 qemu-utils`）或使用项目构建，并有计划地更换构建。重新烘焙 golden 镜像可以更新以后创建的虚拟机，已有的客户机需要单独更新。

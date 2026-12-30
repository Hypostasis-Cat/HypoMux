# HypoMux Desktop

HypoMux 的 Windows 桌面客户端使用 Wails v3、React、TypeScript、Vite 和 HeroUI 3.2.9 构建，图标来自 Lucide，交互动效使用 Motion。

主程序 `hypomux.exe` 运行用户后台 Agent，负责托盘、配置、网络会话和 Core 连接。独立的 `hypomux-ui.exe` 在登录用户的桌面上运行 WebView2。默认关窗后 Agent 继续运行，重新打开界面会读取当前会话和最近的速率历史。选择“关闭时停止并退出”时，关窗会请求后台清理网络并退出。

`hypomux-engine.exe` 负责实际转发、TUN、WFP、路由和 DNS。安装版可通过 `HypoMuxCore` Windows 服务执行需要权限的操作。便携版在满足启动条件时可通过 UAC 按需提权。脚本和 Agent 可使用[随安装包分发的 CLI](cmd/hypomux-cli/README.md)读取状态和申请网络变更。

## 启动与恢复

- 普通用户直接启动。以管理员身份打开时，HypoMux 优先尝试使用 Windows 提供的普通用户令牌。若没有可用令牌或降权启动失败，后台和窗口自动沿用当前管理员权限。无需切换账户或修改 UAC。普通启动不会主动请求提权。
- 管理员兼容模式下，HypoMux 先核对桌面登录账户，再接管或恢复系统代理。正常停止、后台意外退出和下次启动时都保留恢复保护。若无法确认账户一致，程序仍会打开，系统代理保持原样，可关闭系统代理接管，仅使用本地代理端口。
- 兼容模式下后台和界面拥有管理员权限。建议平时直接双击启动。较低权限的客户端无法通过管理员后台执行控制操作，重复打开主程序仍可请求显示窗口。
- 登录时若还在等待网卡，首页和托盘均显示“等待网络”。可以直接取消，即使之后网卡恢复也不会再自动启动。本地代理仅开放端口，系统代理模式会接管 Windows 代理。运行中以本次会话实际使用的模式为准。
- 旧安装保留原关窗设置。升级后的界面会说明关闭窗口是否同时停止聚合，可以从提示进入设置修改。
- 配置读取失败时，后台保留原文件并进入只读模式。打开托盘中的“查看修复说明”，按窗口中的路径先备份，再修正配置或恢复已知可用的副本。重新读取成功后进入正常界面，本次重试不会触发登录自动聚合。修复窗口无需 WebView2。
- 如果提示上次安装中断，请重新运行相同安装范围的安装程序完成恢复。请勿手动删除维护标记或事务备份。卸载提示网络恢复失败时，先关闭各用户会话中该目录的程序，解决错误后重试卸载。

## 首页速率

首页默认显示「聚合速率」。将鼠标悬停在各个来源上，或用键盘聚焦选项，即可查看统计范围和选择建议。如果下载时读数持续为 0，TUN 模式下可先看「TUN」，仍为 0 时再看「网卡实际速率」。代理模式下可直接查看「网卡实际速率」。如果网卡也为 0，请确认下载所用的网卡已选中。

首页和托盘菜单共用一个速率来源。在任意一处切换，另一处的选中项、上下行数字和趋势图都会跟着更新。读数为 0 或暂时缺失时不会自动切换。后台按代理和 TUN 模式分别保存选择，关闭主窗口后仍然生效。旧版保存在窗口内的选择会在首次打开新版首页时迁移，已有的后台设置优先。

| 来源 | 统计范围 |
| --- | --- |
| 聚合速率 | HypoMux 核心实际转发的流量。直连和路由排除的流量可能绕过核心。 |
| TUN | 仅在 TUN 模式下提供。读取本次 sing-box 会话的总速率，包含由它直接转发的流量。下方各卡速率单独取自 Windows。 |
| 网卡实际速率 | 所选网卡上的全部收发流量，包括直连、局域网和其他应用的流量。 |

TUN 速率由本机 sing-box 每秒提供，不依赖 Windows 网卡统计。网卡采样优先调用 `GetIfEntry2Ex`，不可用时改用 `GetIfEntry2`，不需要 WMI、PowerShell 或性能计数器服务。刚启动、重连或某张卡的读数缺失时，对应的网卡速率与合计显示为「—」。所选来源暂时不可用时，趋势图会留空。不同来源的速率不会相加。本次聚合流量、活动连接和命令行速率仍按核心统计，切换来源不会改变路由或调度。

## 托盘菜单

左键点击通知区域的 HypoMux 图标可打开主界面。右键打开[原生菜单](../docs/validation/refactor-audit-2026-12-21.md#托盘菜单)，查看运行状态、代理范围和调度方式。聚合运行时，在最近 30 秒的速率图下方点击来源就能切换，无需打开主界面。带勾的按钮表示当前来源。切换后菜单保持打开，方便对比读数。托盘直接使用后台已有的采样，不会增加采样频率。会话或可用操作发生变化时会收起菜单，避免操作旧会话。

菜单随主界面使用浅色、深色或系统主题，每次打开时读取已保存的强调色、上传色、圆角和密度。用方向键、Tab 或 Shift+Tab 移动焦点，Enter 或空格执行操作，Esc 关闭。系统开启高对比度、报告读屏模式或屏幕空间不足时使用 Windows 标准菜单，也可切换来源，选择后按系统惯例收起。菜单和配置修复入口均可在没有 WebView2 时使用。

## 旧设备连接聚合热点

如果旧手机或其他设备搜不到 Wi-Fi 6、Wi-Fi 7 网卡发出的热点，或输入正确密码仍无法连接，请先关闭热点，在「工具箱 → 聚合热点 → 网络设置」开启「旧设备兼容模式」，再打开热点。兼容模式使用 2.4 GHz，在支持指定认证方式的系统上使用 WPA2，可能降低峰值速度。关闭兼容模式会恢复原来的频段选择。

兼容模式默认关闭。详情页和快捷开关共用保存的配置。无线协议代际由 Windows 和网卡驱动决定，应用不会修改整张网卡的无线模式。若设备仍然无法连接，可以在同一页选择另一张发射网卡。详见[聚合热点兼容性说明](../docs/AGGREGATION_HOTSPOT.md#旧设备兼容模式)。

## 外观与材质

新配置默认使用白色不透明背景，升级时保留已保存的外观。在「设置 → 外观」切换界面风格，标题栏、侧栏和内容区共用同一层背景。

| 界面风格 | 背景来自哪里 |
| --- | --- |
| 不透明 | 使用实色卡片，窗口内可以选背景或本地图片。 |
| 云母 | Windows 根据桌面壁纸取色。优先使用取色更明显的 [Mica Alt](https://learn.microsoft.com/zh-cn/windows/apps/design/style/mica)，窗口失去焦点时颜色会变淡。 |
| 亚克力 | 显示窗口后方的内容。模糊程度设为 0 px 时使用 Windows 自带的亚克力，1–96 px 时可额外模糊背景。如果系统只支持标准亚克力，界面会提示模糊程度由系统控制。 |
| 高斯模糊 | 模糊应用内的背景，可调范围为 1–48 px。选择「晨曦」或本地图片可观察透色效果。 |

后三种风格共用一个透明度滑块，初始值为 80%。调到 0% 时底色完全遮住背景，100% 时透色最强。亚克力和应用内高斯模糊分别记住模糊程度。

Windows 11 22H2 及以上版本使用 [DWM 窗口材质](https://learn.microsoft.com/zh-cn/windows/win32/api/dwmapi/ne-dwmapi-dwmwindowattribute)。Windows 10 1803 起至 Windows 11 21H2，应用会尝试使用固定模糊强度的亚克力，透明度仍可调。系统拒绝材质请求时，应用会保留选择并显示应用内背景。高对比度或减少透明度时，界面优先使用实色。

「配色」提供晴空、紫藤、青竹、赤陶、山茶、石墨六套曲线颜色，也可以分别调节下载和上传颜色。更改自动保存，支持撤销、重做和全部重置。切换风格会保留已有配色与本地图片。

## 版本与更新

在「关于」页打开「更新日志」可离线查看当前版本的说明。构建时从仓库的 `.github/release-notes/v<版本>.md` 和对应的 `.en.md` 读取中英文内容。检查到新版本后，窗口会显示该版本随更新清单提供的说明。缺少说明时可转到对应发布页。检查失败不会影响查看本机日志。

默认界面的拉丁字符使用 Inter，中文使用 Noto Sans SC。字体子集随客户端分发，无需在 Windows 中安装。可在「关于」页查看字体许可。常规构建直接使用已提交的文件，重新生成子集的步骤见 [subset_ui_fonts.py](scripts/subset_ui_fonts.py)。

## 目录结构

```text
desktop/
├─ main.go            Agent 启动、单实例、托盘和退出
├─ cmd/
│  ├─ hypomux-ui/     Wails 窗口和前端资源入口
│  ├─ hypomux-cli/    本地 CLI，写操作需要确认
│  └─ hypomux-mcp/    独立可选的只读 stdio 工具
├─ frontend/          React/TypeScript 前端和静态资源
├─ internal/
│  ├─ agent/          用例装配、可用命令和来源权限
│  ├─ control/        本机控制协议、操作回执与分帧
│  ├─ agentclient/    客户端握手、实例绑定与回执查询
│  ├─ controlapi/     Agent 监听、连接限流和请求处理
│  ├─ agentpeer/      Windows 用户、会话与进程身份核对
│  ├─ session/        操作记录、取消和重复请求处理
│  ├─ observe/        会话快照、速率与历史订阅
│  ├─ adapters/       网卡快照、选卡偏好、源地址冲突和绑定变化
│  ├─ networkplan/    身份核对、出口依赖和通道规划
│  ├─ hotspot/        热点配置及启动、停止状态
│  ├─ engineclient/   Core IPC 客户端与权限边界
│  ├─ systemproxy/    系统代理接管、恢复记录和同账户恢复助手
│  ├─ ui/             窗口与本地控制接口的桥接
│  ├─ appearance/     外观偏好和本地背景资源
│  ├─ tray/           原生托盘
│  ├─ platform/       Windows 与 WebView2 适配
│  ├─ config/         共享设置、兼容读取、分域版本和迁移回滚
│  ├─ app/            手动分流与规则集的编辑、提交和刷新
│  ├─ routing/        规则校验、备份解析、排序和编译
│  ├─ rulepublish/    规则文件发布、补偿和迁移缓存
│  ├─ subscription/   订阅下载和本地源文件校验
│  ├─ update/         版本检查、安装包验证、下载和安装交接
│  ├─ maintenance/    维护标记与退出协调
│  ├─ storage/        临时文件、回读和原子替换
│  └─ services/       启动事务、网络恢复、TUN、热点和诊断
├─ build/             Wails 平台构建配置与 Windows NSIS 脚本
├─ bin/               本地构建产物和运行依赖（不提交）
└─ Taskfile.yml       开发、构建和打包任务
```

窗口行为与检查项见[桌面交互与验证](../docs/architecture/frontend-redesign.md)。[早期 Wails 迁移记录](../docs/migration/)保留了当时的功能清单、界面对照和验证结果。

## 开发

从 `desktop` 目录安装前端依赖并构建。

```powershell
Set-Location frontend
pnpm install --frozen-lockfile
pnpm run build
```

运行 `pnpm run dev` 后，在终端显示的开发地址后加上以下参数，即可在浏览器中检查界面。

| 地址参数 | 预览内容 |
| --- | --- |
| `/?fixture=design` | 首页、网卡与实时流量示例 |
| `/?fixture=design&adapters=10&engine=running` | 10 张模拟网卡，可连续切换、全选和展开详情。网卡数量支持 0–32 |
| `/?fixture=design&adapters=0&engine=failed&cleanup=pending` | 恢复未完成。无可用网卡时仍能重试，成功后回到未启动 |
| `/?fixture=design&page=settings&settingsCategory=appearance&style=glass` | 高斯模糊、背景、配色与动效。浏览器无法显示 Windows 原生材质 |
| `/?fixture=design&adapters=2&tun=1&mode=dark&preset=graphite&engine=running` | 深色石墨主题，双网卡与模拟实时图表 |
| `/?fixture=design&page=about&update=available` | 检查更新、阅读长日志、下载进度和校验。可将 `available` 换成 `current`、`empty`、`error`、`download-error` 或 `install-error`。仅模拟流程，不访问更新服务器或执行安装 |
| `/?fixture=design&notification=toast` | HeroUI Toast 的顶部堆叠、悬停展开和状态更新 |

这些预览使用模拟网络数据。浏览器单独保存外观偏好，本地图片仅在当前页面有效。桌面版通过 Wails 保存外观和本地图片。

在 `desktop` 目录启动 Wails 开发模式。

```powershell
wails3 task dev
```

不要使用 `cmd start /b` 托管 Vite。需要独立启动时，应由 PowerShell `Start-Process` 直接运行 `node.exe` 与 Vite 脚本，并重定向标准输出和错误输出。

开发预览支持 `/?fixture=design&engine=reconnecting&cause=ipv6&adapters=10`。将 `cause` 换为 `dns`、`waiting` 或 `retry` 可检查重连状态和取消按钮。使用 `/?fixture=design&page=health&diagnostic=mixed` 查看 IPv4 成功、IPv6 回环受限时的分项证据。

## 快速验证

```powershell
pwsh -NoProfile -File ./Verify.ps1 -Scope Desktop
pwsh -NoProfile -File ./Verify.ps1 -Scope Frontend
pwsh -NoProfile -File ./Verify.ps1 -Scope Browser
```

从仓库根目录执行。`Desktop` 先构建 Go 嵌入的前端资源和测试用 Core，再运行桌面 Go 检查。测试范围和跳过项见 [开发与验收指南](../GUIDE.md#选择验证范围)。多网卡集成用例使用本地回环地址。

`Browser` 使用锁文件中的 `playwright-core` 和本机 Edge。测试使用临时浏览器配置、本地模拟数据和禁用下载的页面，覆盖网卡开关与权重、双栈详情、进程选择、确认框焦点、DNS 校验、工具箱与日志滚动。窗口尺寸为 1120×800、960×680 和 640×480，最小窗口使用触控模拟。

已安装依赖时，可在 `desktop/frontend` 执行 `pnpm run test:browser`，一次生成 `.cache/desktop-fixture/` 并执行离线测试。使用 `node qa/desktop-interactions.mjs --build-fixture` 可单独构建夹具。使用 `node qa/desktop-interactions.mjs` 可在临时的本地开发服务器上运行测试。

只检查外观可在生成测试版后运行 `node qa/desktop-interactions.mjs --appearance`。它离线检查 640 至 1440 像素窗口的侧栏、工具栏与表格对齐，以及六套配色、调色器、玻璃卡片、透明度、深色图表和减少动态效果。完整回归还会检查旧配置升级、材质重载和模拟 TUN 启停。

加上 `--visual` 可将交互截图保存到仓库的 `.cache/desktop-ui/`，也可用 `HYPOMUX_QA_DIR` 指定输出目录。运行 Go 托盘测试前将 `HYPOMUX_TRAY_RENDER_DIR` 指向已有目录，可保存各主题和缩放比例的原生菜单渲染结果。

本地联调请同时重建 Agent、UI 和 Core。桌面 TUN 启动依赖同一后台发出的预检编号，混用旧界面时需要更新界面并重新预检。修改 `settings.json` 前请退出后台，避免与正在进行的保存冲突。详见[本机控制协议](../protocol/control/README.md)。

## 规则集订阅

在「分流规则 → 规则集订阅」中填写公开 HTTPS 地址和出口。添加或更换地址会自动下载。下载失败时，可点「立即更新」重试。已有地址更新失败会保留上一次有效内容，更换地址后旧内容会退出匹配。支持 sing-box 源 JSON 和 Clash YAML 的顶层 `payload` 列表。Clash 列表可以包含域名、IP、CIDR 和支持的文本规则。

- 每个订阅默认手动更新。展开「更新与优先级」可以设置每天、每周或自定义小时数。后台运行时每分钟检查到期的已启用订阅。手动「全部更新」也会下载已禁用项，下载不会将它启用。
- 订阅按优先级从高到低排列，同分按名称排序。手动规则按界面匹配顺序分配 2、1、0。默认同分时进程和域名优先于订阅，IP 在订阅之后。勾选「手动规则优先于此订阅」可保留手动例外。已有订阅保持原来的优先级语义。
- 「查询规则命中」按已保存的目标规则列出匹配项和预计出口。查询不访问外部网络，不模拟进程和域名解析。实际分流还取决于当前 TUN 会话。
- 在「已添加的订阅」中，点订阅名称旁的「出口」下拉框，选择新出口即自动保存。无需重新下载，优先级、更新计划和启用状态保持不变。原网卡离线时也能直接改选其他出口。
- 新增订阅、启用尚未加载的订阅或更换出口后，按页面提示启动或重启 TUN。运行中更换出口时，下拉框显示已保存的出口，行内提示显示当前 TUN 的绑定。重启前改回原出口可取消这次切换。当前 TUN 已加载的订阅可以热更新内容、优先级和停用状态。已有连接仍走原路径。
- 多个出口失效时可以选中后一起更换出口，或停用失效订阅。多份缓存损坏时点「修复缓存」。修复齐全之前，已发布的运行文件保持不变。

## 本机和局域网代理

1. 在「分流规则 → 代理服务器」添加现有的 SOCKS5 或 HTTP CONNECT 代理。地址可填 `127.0.0.1`、`localhost`、`::1` 或局域网私有 IP。协议和端口要与代理端的监听设置一致。「测试端口」只连代理的 TCP 端口。可先点「检测代理」验证尚未保存的配置，也可以从列表里检测已保存的代理。
2. 在「手动规则」中选进程、域名或 IP/CIDR，再选出口通道和代理。例如，为 `office.exe` 选择以太网和 `192.168.1.20:8118`，让 HypoMux 从以太网连接办公室的代理。要恢复原有分流，选「不使用代理」。拒绝连接和云端网关不能再叠加代理。
3. SOCKS5 默认勾选「转发 UDP（含 QUIC）」，已有 SOCKS5 代理也会在下次启动时启用。代理端需要支持 UDP ASSOCIATE，局域网防火墙还需允许访问代理返回的 UDP 中继端口。如果代理只支持 TCP，请取消勾选。HTTP CONNECT 始终只转发 TCP。
4. 启动虚拟网卡模式。关闭 UDP 时，命中的 UDP 流量会被拒绝。代理失联或拒绝 UDP 时，HypoMux 不会改走直连。应用若自行改用 TCP，仍遵循同一条代理规则。停止 TUN 后规则不再生效。DNS 仍遵循独立的 DNS 策略。

**怎么看检测结果**

「检测代理」只在点击后运行。端口可达表示有服务监听。HTTPS 检测通过代理连接 `www.baidu.com:443` 并校验证书。开启 UDP 后，会通过 SOCKS5 UDP ASSOCIATE 向 `stun.miwifi.com:3478` 发送 STUN 请求，未收到匹配回包时换用 `stun.voipgate.com:3478` 重试。检测只使用系统到该代理的路径，分流规则指定的网卡要在 TUN 中单独验证。

UDP 可用表示这次检测收到了匹配的回包。若显示「未收到回包」，请检查代理的 UDP 转发、防火墙和上游网络，再重试。代理可能对 STUN 和 QUIC 使用不同策略，访问具体网站仍取决于上游。

**保存后何时生效**

在已有代理配置的情况下启动 TUN 后，编辑已用代理的端口、认证、协议、UDP 开关或切换规则代理，通常可直接生效。已建立的 TCP 连接和 UDP 会话保持原路径。需要马上切换的应用可断开再连接。若保存失败，仍沿用之前的配置。

每次启动会预留 8 个新的代理与出口组合。TUN 启动时尚未添加任何代理、首次需要绑定新的本机进程、调整本机进程所用网卡、所需出口或 DNS 模式未启用、预留组合已用完时，界面会提示重启。重启前继续使用原配置。

使用局域网 SOCKS5 代理时，UDP 中继和控制连接通常需要使用同一来源 IP。选择多卡聚合或网卡组时，HypoMux 在启动时根据到代理的路由，在组内选一张网卡来转发 UDP。普通 TCP 连接仍由原出口调度。若代理只能从某张网卡访问，建议在规则中直接选定该网卡。

使用本机代理时，关闭第三方客户端的 TUN，避免它同时接管应用流量。先让代理监听端口，再启动 HypoMux，或在代理设置中填写内核进程名（如 `mihomo.exe`）。HypoMux 将该进程的出站连接交给指定网卡。同名进程共用一个出口，切换不同端口也不能分别绑卡。内核名为 `sing-box.exe` 时会命中 HypoMux 的自身保护，只能选择「系统默认网卡」。若需要稳定的接入线路，请选择具体网卡。代理最终使用的公网 IP 由代理端决定。

用户名和密码可选。Windows 通过当前用户的 DPAPI 保护保存的密码，代理运行时需要用到明文凭据。普通 SOCKS5 和 HTTP CONNECT 的认证信息可能在网络中明文传输，请仅连接可信代理。规则备份只记录代理标识和出口，不包含服务器配置或密码。删除代理前，请移除所有引用，包括已禁用的规则。

## TUN 协议栈与持久化缓存

“设置 → 高级网络 → 全局默认规则”可设置未命中手动分流规则或规则集的流量出口：
多网卡聚合（默认）、直连、已启用且可用的指定网卡或拒绝连接。设置自动保存，
下次启动 TUN 时生效；系统代理模式继续使用聚合。已有分流规则、规则集和必要的
系统流量绕过仍优先处理。指定网卡不可用时，设置页会提示重新选择，TUN 启动会报错，
不会静默切换到其他出口。旧配置缺少 `default_outbound` 字段时保持聚合。

工具箱新增 Windows 实验性“聚合热点”：TUN 运行后，可以将聚合出口通过 Wi-Fi 分享给手机，无需配置手机代理。实现范围、兼容性边界与手机实测步骤见 [聚合热点说明](../docs/AGGREGATION_HOTSPOT.md)。

“设置 → 高级网络 → TUN 协议栈”支持 `system`（默认）、`mixed`
（系统 TCP + gVisor UDP）和 `gvisor`（完整用户态协议栈）。选择保存为
`tun_stack`，下次启动 TUN 生效；IPv4 回退配置保留同一选择。旧设置缺少该字段时
仍使用 `system`，不额外修改 endpoint-independent NAT 参数。

sing-box 默认启用 `experimental.cache_file`，使用 FakeIP 时同时启用
`store_fakeip`。高权限 Core 在受保护的 `%ProgramData%\HypoMuxCoreRuntime` 中按 Windows 账户分开保存
`sing-box-<账户摘要>.db`，IPv4 回退和 TUN 重启会复用同一份映射。
`HYPOMUX_DATA_DIR` 仍可指定用户配置和本地规则目录，需要使用本机固定磁盘上的普通目录。
升级后首次启动会建立新缓存，旧版用户目录中的 `cache/sing-box.db` 保持原样。缓存包含域名映射，请勿随诊断报告上传。
外部规则集由 Agent 下载并校验，源文件与 sing-box 监听的编译文件分别管理。订阅地址改变后不会沿用旧地址的内容。手动规则和订阅带各自的编辑版本，写入监听文件后仍需要运行实例的采用证据才能确认生效。

Windows 测试覆盖三种栈的内置 sing-box 配置检查，以及仅绑定本机 UDP、无 TUN/系统 DNS
改动的 FakeIP 缓存恢复测试。sing-box 缓存写入是异步的，刚分配但尚未落盘的映射在强制终止时仍可能丢失。

字段语义参考 [缓存文件文档](https://sing-box.sagernet.org/configuration/experimental/cache-file/)
与 [TUN 文档](https://sing-box.sagernet.org/configuration/inbound/tun/)。

## Windows 生产构建

更换品牌图标时，更新 `frontend/static/brand.svg`，将同一图形导出为透明正方形 PNG 存入 `build/appicon.png`。在 `desktop` 目录执行 `wails3 task common:generate:icons -f`，同步 Windows、前端和仓库说明页使用的三份 ICO。用 `go test ./build` 检查图标尺寸与副本。原生 Windows 打包直接使用提交的 `build/windows/icon.ico`，托盘从 Agent 的可执行文件读取小图标。

```powershell
wails3 task windows:build
```

当前本地运行资源输出到 `bin/`。该目录、前端 `dist/`、生成的 bindings、Task 缓存与打包下载物均由 `.gitignore` 排除。

发布前仍需完成管理员环境下的 Service、TUN/WFP、覆盖升级、卸载恢复、WebView2 缺失以及 100%/125%/150% DPI 实机矩阵。

# Agent、桌面界面与 Core 验收记录

> 这是首轮基线。原先失败的 6 项 IPv6 已在[后续复测](backend-completion-2026-12-21.md)全部通过。最新的配置、分流、更新与恢复进展也见该记录。

2026-12-21 · Windows amd64 · Go 1.26.11 · Node.js 24.18.1 · pnpm 11.18.0

本轮针对 `refactor/independent-agent-desktop` 工作树，按[验收矩阵](../architecture/backend-migration.md)核对。**独立进程和网络会话的主路径已经落地，仍有领域拆分与实机验收工作。** 本轮通过 1,377 项，另有 6 项失败、15 项因条件不满足而跳过。结果只覆盖下列环境和用例。

## 实际测试结果

| 范围 | 结果 | 条件 |
| --- | --- | --- |
| React 前端 | 59 个文件，428 项通过 | Vitest、样式检查、TypeScript 和 Vite 生产构建 |
| 桌面模块 | 26 个包，615 项通过，6 项环境跳过 | 使用本轮生成的 Core、临时配置、回环流量、Windows 只读检查和 NSIS 测试夹具。另有 2 项 IPv6 失败，见下文 |
| Core | 13 个包，334 项通过，9 项环境跳过 | 包含资源控制器、TUN 进程模拟、协议和代理数据面。另有 4 项 IPv6 失败，见下文 |
| 并发 | 桌面 615 项、Core 334 项再次通过 | 使用 LLVM-MinGW、CGO 和 `-race` 重新运行相同范围。重点故障场景另重复 3 轮。均不重复计入通过数 |
| 静态检查和构建 | 两个模块的 `go vet` 通过 | 两个 Go 模块均通过 `go mod verify`。构建 Agent、UI、CLI、MCP、Core。CLI 的 JSON 帮助和非法参数退出码、MCP 初始化、只读工具及未知方法响应均通过。未签名或安装发行包 |

Go 按顶层测试计数，子测试随所属测试统计。桌面测试显式列举正式包，排除本地忽略的 `desktop/build/tray-review/smoke.go`。该临时程序引用旧 Wails 接口，本轮未改动它。在独立临时目录按 Git 文件清单复制源码、未跟踪的新文件、协议、运行时和构建后的前端资源，排除被忽略的本机演示程序。在两个模块中执行 `go vet ./...` 和 `go test ./...`，保留下文同样的 IPv6 排除条件。按包名、测试名和结果比对，独立目录、原工作区和竞态检测的顶层结果一致。

### 需要单列的 IPv6 结果

不加排除条件时，以下 6 项失败，单独复跑仍失败。随后只用 `-skip` 排除这些名字运行上述普通回归与竞态检测，原测试仍保留。

- Core 失败项为 `TestIPv6ICMPRealLoopback`、`TestIPv6DNSRealUDPAndTCPFallback`、`TestIPv6DoHRealTLSAndCacheIsolation`、`TestDNSPodDualStackIPv6BootstrapAndIPv4WinnerCancellation`。
- 桌面失败项为 `TestDesktopIPv6ICMPRealLoopback`、`TestRuntimeBindingRealCoreIPv6Loopback`。

同机独立探测中，IPv4 回环可连接，Windows 拒绝到 `::1` 的 TCP 连接，IPv6 UDP 回环接收超时，ICMP 返回 11050。未调整防火墙、路由或协议栈。应在 IPv6 回环可用的主机上取消排除条件复查，另见[历史回环记录](ipv6-loopback-2026-10-06.md)。

桌面另有 6 项自行跳过，分别需要已安装的受信服务、符号链接创建权限、真实网卡主动诊断、系统代理接管、具备 IPv6 的物理网卡和官方签名安装包。Core 另有 9 项自行跳过，其中 3 项依赖可用的 IPv6 回环，其余需要物理双栈故障环境、公网 IPv6 或 NAT64、提权的 WFP 验收。

## 桌面和多网卡

- **首页开关**。在 Edge 中覆盖 1120×800、960×680 和 640×480，切换中英文、深浅色和减少动态效果。10 张模拟网卡从选中 2 张开始，连续切换、全选、展开详情、滚到末行、改权重、保存失败后重试、重新扫描。等待确认只标记发生变更的行。其他开关保持原来的开关颜色与可操作性。另测 0 张、32 张、长名称和 IPv6 地址。在 1.5 倍像素密度下切换中文深色背景、重载并返回 10 张网卡的首页，主题和背景保留，文档宽度保持在 1120 CSS 像素。
- **回环流量**。[十网卡联调](../../desktop/internal/services/multi_adapter_integration_test.go)使用 10 个模拟设备 ID 和 `127.0.0.1` 至 `127.0.0.10` 作为独立源地址，启动真实 Core 和本地 HTTP 服务。验证 2→10→9→10 个成员、各源地址收发、同名换卡、最后一个成员保护、加权更新、反序枚举后恢复。核对监听端口和会话开始时间保持不变。没有接入 10 张物理网卡，也未测量多条宽带的实际叠加速率。
- **背景和关闭**。生产前端配合真实 Go 外观存储与本地图片处理器，使用独立临时配置。Edge 拦截 Wails 窗口和 Agent 调用。校验图像分片传输、源字节一致、刷新后缩放与遮罩、旧资源地址失效、撤销、文件丢失提示和重新选择。一次回归包含 4 次读取、7 次保存、3 次分片上传和 3 次网卡扫描。人为延迟保存 660 毫秒，标题栏关闭与模拟原生关闭事件都在提交后收到确认，第二次空闲通知没有重复写入。生产包手动重载后保持 10/10。Go 测试单独覆盖重复关闭、前端无响应和取消派发。没有操作真实窗口的 Alt+F4、托盘退出、系统关机或 WebView2 强退。
- **其他交互**。覆盖连接筛选和搜索、排序和折叠、规则编辑与导入取消、订阅页、Steam、热点、诊断、MTU、NAT、设置和关于。开发预览曾发生整页重载，浏览器调用栈指向 Vite 的 WebSocket 断线重连。开发预览的模拟数据仅在当前文档内，不能据此判断桌面配置丢失。

## 架构核对

| 验收项 | 已有证据与尚待完成的部分 |
| --- | --- |
| A01–A05 | [Agent](../../desktop/internal/agent/)持有会话，UI、CLI 和托盘通过订阅和命令读取共享状态。[重连测试](../../desktop/internal/agent/reattach_test.go)使用内存管道、同一 Agent 和 12 个并发读者。测试覆盖历史恢复、重复命令和退出失败后重试。还需实测带流量的 UI 强退、锁屏、睡眠、注销、切换用户、缺少 WebView2 和多路径并发启动 |
| A06–A09 | 有角色限制、审批防重放、配置版本复核、旧状态迁移、消息长度限制和脱敏投影。MCP 仅列出 `hypomux_status` 与 `hypomux_links`。仍需在签名安装与服务策略下验证不同用户和进程身份 |
| B01–B02 | [启动事务](../../desktop/internal/services/engine_start.go)在最终提交后发布端口、TUN 和 DNS 运行信息。[Core 控制器](../../engine/internal/control/)统一处理停止、回滚和宿主断开。系统接管前核对 Core 就绪状态、模式、代理监听端口和 TUN 动态通道，配置不匹配触发回滚。测试覆盖停止重试、代理连接排空、旧代次回调、TUN 取消、重复激活、WFP 关闭失败与补偿。等待清理时首页和托盘提供重试，启动与独占维护受限 |
| B03–B07 | [网卡模块](../../desktop/internal/adapters/)核对设备 ID、绑定变化、重复源地址，[网络规划](../../desktop/internal/networkplan/)核对固定出口与依赖。验证缺失分组、旧 Core 能力、调度回滚、热切换、同名替换、断开时的旧采样、规则与配置写入失败。真实网卡拔插和高负载长时测量仍待验证 |
| B08–B09 | 测试覆盖 DNS 回退限制、NAT64、路由、FakeIP 缓存、TCP 与 UDP 调度及 Steam CDN 逻辑。生成 IPv4 和双栈配置并通过随附 sing-box 离线检查。缺少可用 IPv6 环境和真实外网数据，不据此判断公网兼容性或提速 |
| B10 | 仅端口模式有 HTTP 和 SOCKS 回环联调。[系统代理模块](../../desktop/internal/systemproxy/)使用普通用户助手、进程句柄、接管标识和文件锁。验证真实父进程退出、正常解除保护、旧会话、接管与恢复中途的外部改写、损坏记录、读写中断和空闲停止时的记录隔离。注册表写入使用替身，崩溃测试只读写临时目录，实机系统代理接管仍待验证 |
| B11–B12 | 测试覆盖热点停止优先、重启时保留原共享意图、ICS 缺失、诊断取消、MTU 原值和独占维护。只读访问 Windows 网卡、WLAN 和 MTU，执行 TUN 预检。未开启真实热点、修改 MTU、修复 WFP 或启用 TUN 接管 |
| C01–C04 | 通过故障注入、非提权 NSIS 模拟安装和回滚测试。还需隔离 Windows 环境验证真实提权、服务安装、签名升级、突然断电、完整卸载与回滚 |

[桌面依赖检查](../../desktop/architecture_test.go)和[Core 依赖检查](../../engine/cmd/hypomux-engine/architecture_test.go)检查编译依赖。Core 的协议、资源管理、状态机已分别放入 `server`、`control` 和 `runtime`。桌面端的[客户端](../../desktop/internal/agentclient/)与[服务端](../../desktop/internal/controlapi/)已拆分，共用[协议类型](../../desktop/internal/control/)和[进程核对](../../desktop/internal/agentpeer/)。握手测试逐一比对[四种角色的权限清单](../../protocol/control/manifest.json)和实际可用方法。[services](../../desktop/internal/services/)仍包含配置、规则发布、自动恢复、热点平台操作及更新编排。规划模块还未覆盖全部资源的统一变更与补偿。后续拆分应继续沿资源所有权推进。

### 局部性能样本

在 10,000 条规则的设置样本上，`BenchmarkObservationPreferences` 比较采样所需的偏好读取。复制整个配置分配约 647,221 B/op、2 次分配，读取所需字段为 0 B/op、0 次分配。这个基准只测读取设置的开销。无 UI、仅托盘、多客户端和大量连接下的 CPU、内存、尾延迟和吞吐量仍需同机同流量对照。

## 复查入口

见[桌面验证命令与预览参数](../../desktop/README.md)和[架构目标](../architecture/backend-redesign.md)。下面从仓库根目录开始，默认不排除 IPv6 测试。使用临时目录，确认已安装项目依赖并具备回环网络权限。需要显式授权的联网、接管和安装测试保持默认关闭。

```powershell
$run = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid().ToString()))
$env:HYPOMUX_DATA_DIR = Join-Path $run.FullName 'profile'
$env:HYPOMUX_TEST_ENGINE_PATH = Join-Path $run.FullName 'hypomux-engine.exe'
Set-Location engine
go vet -mod=readonly ./...
go build -mod=readonly -trimpath -o $env:HYPOMUX_TEST_ENGINE_PATH ./cmd/hypomux-engine
go test -mod=readonly -count=1 ./...
Set-Location ../desktop/frontend
pnpm run lint:css
pnpm run test
pnpm run build
Set-Location ..
go vet -mod=readonly . ./cmd/... ./frontend ./build ./build/windows/syso ./internal/...
go test -mod=readonly -count=1 . ./cmd/... ./frontend ./build ./build/windows/syso ./internal/...
go test -mod=readonly -count=1 ./internal/services -run '^TestTenAdapterLiveScheduling$' -v
```

竞态检测需支持 CGO 的工具链，在上述 `go test` 命令中加 `-race`。只读 Windows 检查、NSIS 模拟和离线 TUN 配置另需相应测试夹具与开关，默认命令的跳过数量会随环境变化。

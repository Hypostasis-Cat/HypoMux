# 独立 Agent 重构复查

2026-12-21 在 Windows amd64 上复测 `refactor/independent-agent-desktop` 工作树。使用 Go 1.26.12、Node 24.18.1、pnpm 11.18.0。上一轮结果见[重构修复复测](refactor-fixes-2026-12-21.md)。

## 结论

本轮覆盖了独立后台、桌面端重连、真实 Core 回环传输、原生托盘、配置与安装恢复。自动回归无失败。发布前仍需在可恢复的 Windows 环境核对真实接管、系统会话切换和签名升级回滚。

| 范围 | 通过 | 跳过 | 失败 |
| --- | ---: | ---: | ---: |
| 桌面正式 Go 包 | 754 | 5 | 0 |
| Core 全部 Go 包 | 349 | 6 | 0 |
| 前端 60 个测试文件 | 464 | 0 | 0 |
| 合计 | **1,567** | **11** | **0** |

Go 按包和顶层测试名计数。普通回归与 `-race` 复跑逐项核对，结果相同，只计一次。另通过前端 CSS 检查、TypeScript 与生产构建、两个 Go 模块的 `go vet`、`go mod verify` 和版本一致性检查。

Agent、UI、Core、CLI、MCP 各自编译成功。用 `go version -m` 核对五个二进制文件，只有 UI 包含 Wails。用 `go list -deps` 核对 Agent 不依赖 UI 和壁纸服务，UI 不直接依赖网络服务、系统代理与 Core 客户端。独立进程检查了 CLI 帮助、Core 版本命令和 MCP 标准输入输出握手。MCP 只列出 `hypomux_status` 与 `hypomux_links` 两个只读工具。版本配置为 `2.9.0-beta.1`，本地构建未注入发行元数据，Core 版本命令显示开发版本。

## 托盘菜单

| 未启动 | 运行中 | 深色运行中 |
| --- | --- | --- |
| ![浅色，系统代理，启动聚合](tray-2026-12-21/tray-idle.png) | ![浅色，虚拟网卡，速率和停止操作](tray-2026-12-21/tray-running.png) | ![深色，系统缩放 125%](tray-2026-12-21/tray-dark.png) |

这些预览由[原生绘制测试](../../desktop/internal/tray/paint_windows_test.go)使用固定样本输出，展示控件内容，不含 Explorer 桌面或系统生成的外沿、阴影。标题只显示应用名。左键仍打开界面。右键操作会随会话变化，支持启动、取消等待或重连、停止、重试恢复、查看修复说明和退出。

- 打开菜单时只读取外观设置中的主题字段。背景图和 WebView2 均不参与绘制。菜单使用系统可用的字体，默认英文回退到 Segoe UI，中文使用微软雅黑 UI。高对比度、系统报告读屏模式、空间不足或窗口无法激活时回退到标准菜单。
- 运行中复用同一份 Agent 快照和最近 30 秒内的历史，间隔超过 2.5 秒的采样点断开显示。菜单不创建订阅，不改变采样频率。相同序列号不重复绘制状态区。会话、模式或动作改变后关闭旧菜单，执行前再次核对。
- [布局与状态测试](../../desktop/internal/tray/menu_test.go)覆盖双语、主题对比度、异常外观文件、不同任务栏位置、负坐标副屏和多种缩放。相邻控件共用缩放后的边界。[Windows 控件测试](../../desktop/internal/tray/popup_windows_test.go)在隐藏窗口检查控件名称、禁用状态、真实绘制通知、点击、键盘、失焦关闭和重复绘制后的 GDI 对象数量。托盘包另经 5 轮乱序竞态检测。
- [托盘消息循环](../../desktop/internal/tray/tray_windows.go)复用进程级回调，窗口销毁时释放本次后台的引用。生命周期测试只替换通知图标接口，通过隐藏窗口接收任务栏重建、锁屏、会话断开和安装器关闭等消息。专项竞态检测 15 轮、每轮重建 3 次，核对关闭请求发出后仍可操作，直到后台确认清理完毕。

## 复查项目与证据

编号对应[架构验收矩阵](../architecture/backend-migration.md#3-验收矩阵)。各行记录本轮可重复的证据，实机部分单列在后。

| 场景 | 结果 |
| --- | --- |
| A01、A05 断开与重新接入 | [真实 Core 测试](../../desktop/internal/services/agent_stream_integration_test.go)让 12 个新客户端依次连回同一 Agent。原 TCP 连接传送 13 段各 32 KiB 的数据，原 UDP 关联保持源端点，检查会话开始时间、历史、流量、原操作结果和停止。控制连接用进程内管道，数据连接走本机 SOCKS5。[界面测试](../../desktop/frontend/src/state/engineTelemetry.test.tsx)覆盖后台实例变化及重取状态。 |
| A02 至 A04 登录与后台 | [启动测试](../../desktop/main_test.go)与[后台重连测试](../../desktop/internal/agent/reattach_test.go)核对等待网络、取消、偏好变更与重新接入。关闭登录启动或自动聚合后，先前的慢扫描不能再启动会话。 |
| A06 至 A09 客户端与授权 | [消息协议](../../desktop/internal/control/protocol_test.go)拒绝重复字段、歧义分片和过量参数。[客户端](../../desktop/internal/agentclient/client_test.go)在回执丢失时只按原 Agent 和操作 ID 查询。取消、拒绝和状态不匹配均有独立处理。[授权测试](../../desktop/internal/services/consent_test.go)核对设备绑定。 |
| B01、B02、B12 启动与停止 | 桌面 TUN 启动绑定本次[预检确认](../../desktop/internal/services/tun_preflight_test.go)。检查过期时重新核对网络与风险。慢预检和[网卡枚举](../../desktop/internal/services/engine_preflight_test.go)不再一直占用网络操作锁，停止后丢弃迟到结果。同一时刻只允许一个未结束的底层变更扫描。 |
| B03 至 B06 调度 | [多网卡联调](../../desktop/internal/services/multi_adapter_integration_test.go)与[调度测试](../../desktop/internal/services/scheduling_test.go)核对运行中的池、出口、权重、变更补偿和保存错误。物理链路用模拟清单，Core 进程和回环连接为真实运行。 |
| B07 至 B09 观测与分流 | [隔离维护](../../desktop/internal/services/domain_quarantine_test.go)覆盖过期、持久化失败与旧样本，[采样](../../desktop/internal/observe/store_test.go)区分后台与订阅状态。Steam 读取在锁外完成并核对代次。Core 的 DNS、代理及 Steam 回归通过。仅放宽 [DoH 测试夹具](../../engine/internal/dns/doh_transport_test.go)的本机 TLS 握手预算，保留取消断言。 |
| B10、B11、C01 恢复所有权 | [系统代理恢复](../../desktop/internal/systemproxy/restore_windows_test.go)和[恢复标记](../../desktop/internal/systemproxy/marker_windows_test.go)检查外部变更与损坏记录。热点与代理恢复路径使用隔离夹具，保留原共享和第三方设置。 |
| C02 配置一致性 | [配置保存](../../desktop/internal/config/profile_format_test.go)对照磁盘内容摘要，临时文件刷盘后再次核对。手动[导入及回滚](../../desktop/internal/config/settings_migration_test.go)保留本机偏好。检测冲突后要求重读。外部编辑器不受进程内写锁约束，最后一次检查到替换之间仍有极短的竞争窗口。 |
| C03、C04 安装与升级 | [事务](../../desktop/internal/setup/transaction_test.go)区分备份完成与允许变更系统的阶段。[Windows 恢复](../../desktop/internal/setup/recovery_windows_test.go)先检查记录、备份和目标。[NSIS 夹具](../../desktop/installer_recovery_windows_test.go)用占位载荷编译两种安装范围并执行隔离恢复片段。签名校验使用已有 2.8.0 安装包，本轮没有安装或签发新包。 |

## 常驻代码基准

Intel Core i7-13700H，同机各测 3 次，取中位数。偏好读取在同一版本中比较完整配置复制和必要字段读取。隔离维护比较此次优化前后的稳定状态。

| 场景 | 原耗时 | 当前耗时 | 原分配 | 当前分配 |
| --- | ---: | ---: | ---: | ---: |
| [偏好读取组](../../desktop/internal/config/observation_test.go)，每轮读取 3 次，配置含 10,000 条规则 | 304,494 ns | 79.68 ns | 1,941,669 B，6 次 | 0 B，0 次 |
| [隔离维护](../../desktop/internal/services/domain_quarantine_test.go)，1,000 条无变化记录 | 118,096 ns | 17,136 ns | 183,000 B，25 次 | 0 B，0 次 |
| 隔离维护，空表 | 86.77 ns | 69.91 ns | 48 B，1 次 | 0 B，0 次 |

表中耗时和分配均按每轮操作统计。整机空闲、托盘、多客户端、持续高负载时的工作集、CPU、吞吐、尾延迟和停止延迟仍需同机同流量对照。

## 复现

在仓库根目录启动独立 PowerShell 会话。先按[开发说明](../../desktop/README.md)准备前端依赖、Go 工具链与随包资源。下列命令使用新临时目录和本机回环。竞态检测需可用的 Windows C 工具链。

```powershell
$work = New-Item -ItemType Directory -Path (Join-Path $env:TEMP ([guid]::NewGuid().ToString()))
$env:HYPOMUX_DATA_DIR = Join-Path $work.FullName 'profile'
$env:HYPOMUX_TEST_ENGINE_PATH = Join-Path $work.FullName 'hypomux-engine.exe'
$env:HYPOMUX_ENGINE_PATH = $env:HYPOMUX_TEST_ENGINE_PATH
$env:HYPOMUX_DESKTOP_HELPER_TEST = Join-Path $work.FullName 'hypomux.exe'
pnpm --dir desktop/frontend run lint:css
pnpm --dir desktop/frontend run test
pnpm --dir desktop/frontend run build
go -C engine build -mod=readonly -o $env:HYPOMUX_TEST_ENGINE_PATH ./cmd/hypomux-engine
go -C desktop build -mod=readonly -o $env:HYPOMUX_DESKTOP_HELPER_TEST .
$packages = @('.', './cmd/...', './frontend', './build', './build/windows/syso', './internal/...')
go -C desktop test -mod=readonly -count=1 -timeout=240s @packages
go -C engine test -mod=readonly -count=1 -timeout=125s ./...
go -C desktop test -race -mod=readonly -count=1 -timeout=240s @packages
go -C engine test -race -mod=readonly -count=1 -timeout=125s ./...
go -C desktop test -mod=readonly -run '^$' -bench '^Benchmark(ResidentPreferences|SteadyDomainMaintenance)$' -benchmem -benchtime=450ms -count=3 -p=1 ./internal/config ./internal/services
$env:HYPOMUX_TRAY_RENDER_DIR = $work.FullName
go -C desktop test -mod=readonly -count=1 -run '^TestNativeTrayRendering$' ./internal/tray
```

本次另提供了 NSIS、历史签名安装包、离线 IPv6 TUN 准备输入，并启用只读 WLAN、MTU 和 TUN 预检。未提供相同夹具和本机检查条件时，跳过项会增加。

## 尚需实机验收

| 模块 | 跳过原因 | 项数 |
| --- | --- | ---: |
| 桌面 | 当前账户无法创建测试符号链接。硬链接用例已通过 | 1 |
| 桌面 | 需要真实网卡主动诊断、受信任的已安装服务、实际系统代理接管恢复或物理 IPv6 换址 | 4 |
| Core | 需要提权的 IPv6 DNS 豁免生命周期、崩溃清理与双栈 TCP 故障注入 | 3 |
| Core | 需要公网 IPv6、IPv6 UDP 与 NAT64 专用测试网络 | 3 |

此外，仍需在独立 Windows 测试环境验证 Explorer 任务栏实际弹出和重启、多屏切换与读屏、无 WebView2、强退界面后的持续流量、用户切换与睡眠唤醒、真实 TUN、热点与 ICS、签名安装升级、断电回滚和卸载。这些场景不计入上表的自动化通过数。

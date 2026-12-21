# 后端重构与网络恢复复测

2026-12-21 · Windows amd64 · Go 1.26.11 · Node.js 24.18.1 · pnpm 11.18.0

这份记录接续[首轮验收](agent-desktop-2026-12-21.md)，对应 `refactor/independent-agent-desktop` 工作树。重点是加速后的反复重连、配置与规则的一致性、更新交接和原先失败的 6 项 IPv6 用例。完整发布条件仍见[系统验收矩阵](../architecture/backend-migration.md)。

## 加速后反复重启

### 从日志可以确认什么

[反馈 #109](https://github.com/Hypostasis-Cat/HypoMux/issues/109) 描述了 Windows 10、2.8.2、有线和手机 Wi-Fi 热点并用时，开启 TUN 后反复重连的现象。检查[公开反馈中的原日志](https://github.com/Hypostasis-Cat/HypoMux/issues/109#issuecomment-6633220355)时，只摘取了时间和事件类型。

| 日志时间 | 事件 |
| --- | --- |
| 18:22:59 | 网卡重新绑定完成 |
| 18:23:02 | 再次请求重新绑定，随后请求停止 |
| 18:23:15 | 重新绑定完成 |
| 18:23:17 | 再次请求重新绑定，随后请求停止 |
| 18:23:31 | 重新绑定完成 |

这段记录说明聚合会话被网卡监测主动重启。日志没有记录变化字段，旧的网卡快照附件也未能取到，无法据此确定那台机器具体是哪一个地址、索引或 DNS 项发生变化。[后续反馈](https://github.com/Hypostasis-Cat/HypoMux/issues/109#issuecomment-6968424911)提到发生频率下降。[USB 共享的另一条反馈](https://github.com/Hypostasis-Cat/HypoMux/issues/104)缺少同样的事件链，不能直接归为相同原因。若 Windows 整机重启或应用进程崩溃，需要另查系统与进程日志。

### 本地复现和处理结果

改动前已忽略单栈 DNS 列表暂时清空，且限制 10 分钟内最多 3 次自动重绑。以下对照均从这个基线开始。回放由测试主动推进采样，不代表实机经过了相同长度的时间。

| 场景 | 原结果 | 修复后 |
| --- | --- | --- |
| 双栈网卡单次 IPv4 或 IPv6 消失、IPv6 换址、IPv6 索引变化、DNS 更换或重排 | 6 类样例分别触发 3 次停启，耗尽预算 | 每类反复 12 轮，均为 0 次停启 |
| 只有隧道运行时才会出现的 DNS 变化 | 重启后重新读取原值，下次扫描再次启动同一路径 | 初次尝试后抑制相同的未生效变化。模拟 8 小时、5,760 次观察，无周期性重启 |
| 同卡或异卡 DNS 在两次采样间交替 | 整份快照比较会让稳定换址一直等待 | 独立确认每张卡的每个字段。确认新地址后只恢复一次，剩余 DNS 抖动不会触发第二次 |
| 一张纯调度网卡退出代理池后换址 | 真实 Core 其余 9 张卡被一起重启 | 保留流量身份，移出新连接监测范围。TUN 启动时占用的显式通道和 DNS 出口仍受监测 |
| 同张卡的两个 IPv4 地址仅返回顺序互换 | 被判定为全部旧源已失效，立即触发重绑 | 选择相同地址、前缀，变化集为空 |
| 自动启动持续失败，连续快速调用 20 次 | 20 次尝试 | 同样的调用只尝试 2 次。首次失败等下次采样，后续退避 10、20、40、60 秒，到 60 秒封顶 |
| 在启动的最后发布阶段停止 | 代理和 TUN 都能复现停止后又打开监测 | 最后一次意图核对和状态发布均在启动事务内完成。迟到结果回滚，未完成的资源清理优先显示 |

- [地址比较](../../desktop/internal/adapters/bindings.go)只在内存中使用原始值。[恢复判断](../../desktop/internal/services/binding_review.go)按真实的设备、字段、原目标和新目标匹配。还有旧地址可用时要求连续两次观察，扫描失败会清除未确认样本。旧源全部失效且有可用替代、接口改名或已选设备恢复时立即预检。单纯掉线保留其他工作连接。
- [恢复事务](../../desktop/internal/services/runtime_bindings.go)每 5 秒检查。新请求需要通过全局预算、运行状态和配置预检。已停止后的失败重试保留原始原因和热点意图。若全部地址失效的目标在重绑后仍未生效，10 分钟后仍有重试机会。持续可见的同一非紧急差异不会定时打断健康连接。
- [真实 Core 回环测试](../../desktop/internal/services/runtime_bindings_integration_test.go)使用 10 个模拟身份，连续 60 次混合变化期间同一 SOCKS 连接完成 61 次往返，启动时间未变。[在线调度](../../desktop/internal/services/multi_adapter_integration_test.go)验证 2 → 10 → 9 → 10 张卡、真实轮询出站、权重和身份冲突。没有连接 10 张物理卡，也没有用手机热点实际接管系统 TUN。
- 支持日志中可按 `adapter_binding / refresh_requested` 的 `cause`、`changes` 和 `attempt` 追踪同一次恢复。变化记录把地址缩减为是否存在、把 DNS 缩减为数量。与 `dns_compatibility`、`wfp_compatibility`、`core_disconnected` 分开排查。导出前仍需核对其他事件是否含本机信息。

## 配置、分流与更新

| 职责 | 实现与验证 |
| --- | --- |
| 配置 | [config](../../desktop/internal/config/) 由 Agent 单写，偏好按白名单字段提交，八组版本与内容同时落盘。测试覆盖冲突写、错误类型、重复字段、缺失值、旧文件显式关闭、未知版本和写入失败。原始配置、回滚槽和订阅缓存见[迁移说明](../architecture/backend-migration.md) |
| 分流 | [应用层](../../desktop/internal/app/)分别处理手动规则和规则集的编辑版本。[routing](../../desktop/internal/routing/)负责纯校验、规范化和编译。导入先生成草稿。测试包括过期草稿、删除后复用相同 ID、来源改变后迟到的刷新、订阅内容缺失和不同出口 |
| 发布 | [subscription](../../desktop/internal/subscription/)限制 HTTPS 来源、重定向和 16 MiB 响应。启动和保存都通过 [rulepublish](../../desktop/internal/rulepublish/) 写入，提交失败尝试补偿。已保存、待下载、待下次启动、写入受监视文件分别表达。当前协议无法确认每一次侧车采纳 |
| 更新 | [update](../../desktop/internal/update/)核验签名、渠道、摘要与发布信息。共享下载可重连，下载完成不自行安装。切换渠道使旧凭据失效。重新下载失败保留上次可验证的包。安装前由 [Agent](../../desktop/internal/agent/maintenance.go) 暂停新写入、完成清理，助手核对同一安装目录并等待 UI 和 Agent 退出。详见[安装事务](../architecture/installation-transactions.md) |
| 安装载荷 | 真实文件系统样例表明原暂存校验接受了硬链接。现在对打开的同一文件校验链接属性和内容。硬链接拒绝用例、内容篡改、摘要缺失、模拟中断和本地官方 2.8.0 安装包的签名验证通过。符号链接样例受本机权限限制。未执行安装包 |

[本地协议](../../protocol/control/README.md)记录参数、版本冲突和恢复状态。UI 只通过 Agent 访问这些写入操作。桌面依赖检查、CLI 帮助与参数错误的 JSON 返回值、MCP 握手、只读工具枚举与未知方法检查通过。当前实现和完整发布验收的范围仍有差别，尤其是多用户升级、实际系统网络恢复和安装失败回滚。

### 编辑冲突和失败恢复

[手动分流页](../../desktop/frontend/src/pages/RoutingPage.tsx)与[快捷分流](../../desktop/frontend/src/pages/ConnectionsPage.tsx)区分草稿和已提交的版本。读取或保存回执缺少版本时保留本地编辑，暂停未确认的自动写入。匹配顺序原先在立即保存失败后，700 毫秒的定时器会再次发送同一份内容。复测确认只发送一次，用户可以手动重试。独立的编辑会使用最近一次成功提交的版本。

本机 Edge 在中文 640×480 和英文 960×680 模式下模拟并发编辑，核对冲突、重新读取失败和重试时的请求次数、输入内容和按钮状态。导入预览不会覆盖提交版本。规则集编辑独立核对订阅版本。

### 局部性能与语义对照

[编译基准](../../desktop/internal/routing/compiler_test.go)使用 10 个出口，3 轮，每轮 2 次。域名和 IPv6 分别使用 2,000 条规则，混合用例使用 400 条。比较的是编译时间和生成文件总字节数，不能据此推算实际网速。还核对了 288 种进程、域名和地址组合的序列化规则首匹配结果，并用项目附带的 sing-box 检查生成配置。

| 样例 | 修改前 | 修改后 |
| --- | ---: | ---: |
| 域名规则编译 | 154.68–179.29 ms | 1.64–2.46 ms |
| IPv6 规则编译 | 383.95–491.88 ms | 5.17–6.08 ms |
| 混合规则输出总量 | 4,400,202 字节 | 54,101 字节 |
| Windows 枚举 3 个接口，每轮 35 次、共 3 轮 | 9.25–9.62 ms，242 次分配 | 4.10–4.42 ms，152 次分配 |

Windows 地址枚举使用整批接口数据，不再对每张网卡重新枚举全部地址。系统[单播地址的返回顺序](https://learn.microsoft.com/en-us/windows/win32/api/iptypes/ns-iptypes-ip_adapter_addresses_lh)不能用作地址优先级。[选源](../../desktop/internal/services/sources_windows.go)排除未就绪、已过期和标有 [SkipAsSource](https://learn.microsoft.com/en-us/windows/win32/api/netioapi/ns-netioapi-mib_unicastipaddress_row) 的地址。多个 IPv4 候选依次考虑网关所在子网、DHCP 和地址值。Windows 实际选中的 IPv4、前缀和 IPv6 与系统列表相符，有线和无线并存时快速连续 60 次扫描没有误判变化。

## Wi-Fi 断连与 IPv6

Windows 事件时间为本机时间。没有记录 SSID、MAC、真实源地址或个人目录。

- 11:30:22，WCM 报告关闭自动连接。11:30:23，WLAN 事件 8003 说明策略禁止自动连接。查询确认当时使用默认的最少同时连接偏好。经同意，将本机原本未配置的 `fMinimizeConnections` 设为 DWORD 0。11:40:09 起有线、Wi-Fi 并行。此设置影响设备上的所有网络，可能使计费网络也保持在线，见 [Microsoft 策略说明](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-admx-wcm#wcm_minimizeconnections)。
- 11:57:37 又有一次驱动断开，原网络的动态密钥交换超时，11:57:45 自动接入另一条 5 GHz 无线网络。此时没有再次出现策略禁止连接。该次驱动断开仍需保留为独立现象。至 13:07:07 未再记录断开，连续在线超过 69 分钟，有线和 Wi-Fi 均为 Up，信号为 33%。不能据此直接确定驱动或接入点故障。没有更改驱动或无线配置文件。
- 当前保留并行偏好。回退仅验证了 `-Mode Restore -WhatIf`。如需恢复本次变更，在项目根目录的管理员 PowerShell 中执行 `.\tools\support\Set-HypoMuxParallelConnections.ps1 -Mode Restore`。前提和作用范围见[支持工具](../../tools/support/README.md)。

### 原来失败的 6 项

| 范围 | 用例 |
| --- | --- |
| Core | `TestIPv6ICMPRealLoopback`、`TestIPv6DNSRealUDPAndTCPFallback`、`TestIPv6DoHRealTLSAndCacheIsolation`、`TestDNSPodDualStackIPv6BootstrapAndIPv4WinnerCancellation` |
| 桌面 | `TestDesktopIPv6ICMPRealLoopback`、`TestRuntimeBindingRealCoreIPv6Loopback` |

1. WLAN 已有可用 IPv6 地址和网关时，[独立回环脚本](../../tools/support/Test-HypoMuxIPv6Loopback.ps1)测得 IPv4 5/5、IPv6 0/5。TCP 在连接阶段返回 10013，UDP 超时，ICMP 返回 11050。Windows 过滤平台中发现名称为 Meta 的无条件 IPv6 连接阻止规则。这一层的失败无需启动 HypoMux 即可复现。
2. 在用户手动打开 Clash Verge 的 IPv6 后，保留代理、TUN 和严格路由。独立回环 IPv4 和 IPv6 均为 5/5。原 6 项连续 3 轮通过，共 18/18，普通和竞态测试均未加 `-skip` 排除。这组对照强烈支持当时的本机 IPv6 过滤与失败相关，未逐包追踪过滤器命中。按用户选择保留该开关。
3. Wi-Fi 实测 IPv4、IPv6 绑定连接通过。模拟过期源地址后，独立开发 Core 无 UI 轮询即可替换为真实 WLAN 地址，关闭旧客户端并完成经 SOCKS 的 IPv6 TLS 校验。早期曾有一次换址完成后的 TLS EOF，复测通过，保留为偶发现象。
4. 公网分别验证了 IPv6 DoH、字面地址及域名的 TLS 证书和清华 NTP 的 UDP 123 有效回复（48 字节），结束时源地址与接口仍相同。没有修改系统时钟。WLAN 的公网 UDP 53 仍超时。早先的直连对照使用本机两个 IPv6 源地址，分别带和不带接口绑定，4 次都写入成功、读取超时。暂未定位拦截位置，不能用 UDP 123 成功替代 DNS 端口验收。没有为使测试通过而调整防火墙或关闭 TUN。

另修正了双栈 DoH 竞速中落选连接的释放，并补充显式 AliDNS 的 IPv6 备用地址，保留证书主机名和网卡绑定。地址依据见[阿里公共 DNS](https://alidns.com/)。故障诊断区分连接权限、超时和 TLS 校验失败，网卡或地址改变后旧报告不能作为当前结论。

## 测试统计与复现

按顶层测试计数，同一用例的普通、竞态和重复运行只计一次。三个模块共 **1,479 项通过**。两组 Go 全量测试另有 11 项按环境跳过，其中 4 项已单独联网通过，未叠加到上述总数。

| 范围 | 通过 | 覆盖说明 |
| --- | ---: | --- |
| 前端 | 447 | Vitest 59 个文件、样式检查、TypeScript 和 Vite 生产构建。另有本机 Edge 预览，覆盖中英文、明暗主题、背景、0 和 10 张卡、切换中的颜色、刷新、滚动、恢复原因及取消。测试窗口包括 640×480、700×500、960×680 和 1120×800 |
| 桌面 | 684 | 35 个包。普通与竞态均通过。5 项跳过中，真实 WLAN 诊断、真实 Core 换址已单独通过，剩下安装版服务、真实系统代理接管和符号链接权限 |
| Core | 348 | 13 个包。普通与竞态均通过。6 项跳过中，公网 IPv6 与 IPv6 UDP 已单独通过，剩下 3 项真实 WFP 生命周期或故障注入和 1 项公网 NAT64 |

[首轮前端记录](agent-desktop-2026-12-21.md)说明了背景保存与界面预览的边界。新版首页只给正在提交的网卡显示进度，其他开关保持原配色。重连时展示当前原因和取消入口。最新生产资源通过本机 Edge、模拟 Wails 通信和真实 Go 外观读写助手验证，覆盖背景分片上传、重新打开、删除、撤销、慢写入时关闭、原生关闭请求的确认和丢失文件后的重新导入。共保存 7 次，前端错误为 0。真实代理数据路径另由 Core 联调覆盖。

按 Git 文件清单复制源码、未跟踪的新增文件、运行时和构建后的前端资源，排除本机旧的临时程序。两个 Go 模块均通过 `go mod verify`、`go vet ./...`。原工作区、独立目录和竞态检测的顶层用例按包名、用例名和结果逐项比对一致。生产界面使用相同的构建标记从独立目录重建后，两份可执行文件的 SHA-256 一致。

以下命令从源码根目录运行。Go 全量测试应在安装依赖、生成前端资源后执行。真实安装包签名、NSIS、只读 WLAN 与 MTU、独立开发 Core、TUN 离线准备等用例还需提供各自夹具。缺少条件时以测试输出为准。

```powershell
pnpm --dir desktop/frontend run lint:css
pnpm --dir desktop/frontend run test
pnpm --dir desktop/frontend run build
go -C engine test -mod=readonly -count=1 ./...
go -C desktop test -mod=readonly -count=1 . ./cmd/... ./frontend ./build ./build/windows/syso ./internal/...
go -C desktop test -mod=readonly -count=1 ./internal/adapters ./internal/services -run '^Test(BindingReview|RuntimeBinding|TenAdapterLive|CoreLaunchStop|WindowsIPv4|WindowsSkipAsSource)'
go -C desktop test -mod=readonly -run '^$' ./internal/routing -bench '^BenchmarkCompileRouting$' -benchtime=2x -count=3
go -C desktop test -mod=readonly -run '^$' ./internal/services -bench '^BenchmarkWindowsAdapterInventory$' -benchtime=35x -count=3
.\tools\qualification\Test-IPv6Source.ps1
.\tools\support\Test-HypoMuxIPv6Loopback.ps1
```

具备 IPv6 网络时可用下列命令单独复测。最后一条会访问外部 DoH、TLS 和 NTP 服务。将 `WLAN` 替换为实际接口名。原始报告包含绑定信息，外发前应自行脱敏。

```powershell
go -C engine test -mod=readonly -count=3 ./internal/diagnostic ./internal/dns -run '^Test(IPv6ICMPRealLoopback|IPv6DNSRealUDPAndTCPFallback|IPv6DoHRealTLSAndCacheIsolation|DNSPodDualStackIPv6BootstrapAndIPv4WinnerCancellation)$'
go -C desktop test -mod=readonly -count=3 ./internal/services -run '^Test(DesktopIPv6ICMPRealLoopback|RuntimeBindingRealCoreIPv6Loopback)$'
.\tools\ipv6-acceptance.ps1 -Adapter WLAN -DNSPolicy alidns -RequireUDP -IPv6UDPProtocol ntp -IPv6UDP 'ntp.tuna.tsinghua.edu.cn:123' -WaitForSourceSeconds 5
```

竞态测试在配置好 C 编译器和 `CGO_ENABLED=1` 后加 `-race`。未执行真实 TUN 接管、修改系统代理、驱动调整、WFP 故障注入、热点共享、安装升级和系统级回滚。原反馈设备长时间实测、IPv6-only、DNS64/NAT64、睡眠唤醒和断电恢复仍留在发布前矩阵。

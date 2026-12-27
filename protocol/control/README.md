# Agent 本地控制协议 v1

[方法与帧上限](manifest.json)记录随本版发布的能力。[协议类型](../../desktop/internal/control/protocol.go)用于客户端和 Agent 之间的本机通信。Agent 与 Core 的私有 [JSONL 协议](../v1/README.md)单独演进。

## 建立连接

- [客户端](../../desktop/internal/agentclient/)每次调用打开一条本机命名管道。[服务端](../../desktop/internal/controlapi/)每条连接只处理一次请求，最多并发 48 条连接。取消等待会关闭该连接。
- [进程核对](../../desktop/internal/agentpeer/)检查对端的 Windows 用户、登录会话、进程映像所在目录、文件类型、程序名和提升状态。角色与权限由传输层提供。请求正文不能声明两者。这些检查不提供发布签名验证。
- 管理员兼容模式下，未提升的主程序只能使用 `agent.ping` 和 `agent.show`。其他未提升的客户端不能控制该后台。已提升的客户端仍受原有角色和自动化授权限制。
- 每帧使用 4 字节小端长度前缀，后接 UTF-8 JSON。单帧上限 1 MiB。超过单帧的消息按最多 720 KiB 原始数据分片，帧中 `_chunk` 为 Base64 数据，`more` 表示后续还有分片。组装后的 JSON 上限 16 MiB。
- [帧解析](../../desktop/internal/control/envelope.go)在分片前后均校验外层字段。禁止重复键、未知字段、嵌套分片、分片与普通消息混排及同一响应同时携带 `result` 和 `error`。方法参数的内容由各自路由校验。
- 调用 `hello` 获取实例标识、角色、允许的方法和帧上限。客户端核对响应中的请求 ID 和两个 `agent_id`，拒绝版本不兼容或无法承载当前帧大小的实例。以本次握手结果决定可用能力。后台重启后重新握手、读取状态，再决定后续操作。

请求的 `id` 与 `method` 各为 1–96 字节，可选的 `agent_id` 不超过 96 字节。`params` 是按顺序排列的参数数组，最多 16 项。响应回显 `version` 和 `id`，并返回 `agent_id` 及 `result` 或 `error`。下例省略帧长度。

```json
{"version":1,"id":"request-1","method":"hello"}
```

```json
{"version":1,"id":"request-1","agent_id":"agent-a","result":{"agent_id":"agent-a","role":"mcp","methods":["hello","links","status"],"max_frame":1048576}}
```

## 权限与状态

| 角色 | 当前用途 |
| --- | --- |
| `desktop` | 界面读取 `state.view`、`state.wait`、操作进度和最近历史，编辑配置、执行诊断。具体参数见[桌面路由](../../desktop/internal/agent/desktop.go) |
| `launcher` | 请求显示界面或退出后台，检查后台可用性，执行本地启停和操作查询 |
| `cli` | 读取精简状态与链路，调用 `status.wait` 等待更新。启动、停止和提交调度策略需要一次性确认 |
| `mcp` | 只有握手、精简状态和链路查询。stdio 工具只发布 `hypomux_status` 和 `hypomux_links` |

停用外部控制时 CLI 和 MCP 无法握手或调用命令。[状态投影](../../desktop/internal/agent/automation.go)使用临时网卡标识，省略原始故障描述、地址和热点凭据。`status.sequence` 与 `session_bytes` 为十进制字符串。`status.wait` 传入上次序号对应的无符号整数，最多等待 5 秒，同时最多 16 个 CLI 等待者。遇到 `cleanup_pending: true` 时先重试停止，等待网络清理完成。

## 会话与修复状态

- `waiting_network` 表示登录自启正在等待网卡。桌面可用 `network.stop` 取消等待。正在执行的启停操作、待清理和过期状态优先于等待提示。
- `state.wait` 和 `status.wait` 共用一个采样源。持续订阅时每秒采样，无订阅后每两秒采样。普通快照读取和托盘刷新不会加速采样。启停等状态变化会立即唤醒读者，健康监测和网卡恢复使用独立的计时器。
- 桌面 `state.view` 与 `state.wait` 的结果携带 `agent_id`。序号只在同一实例内有意义。首次连接失败后恢复或更换实例时，界面重新读取配置、端口、网卡和诊断，保留未提交的分流草稿。旧连接的迟到响应不能覆盖新实例的状态。
- 桌面 `snapshot` 和 `history` 中的 `download_bps`、`upload_bps` 保持核心转发口径，单位为字节每秒。可选的 `tun` 是当前 sing-box 会话的上下行速率，`nic.links` 是所选网卡的各自速率，只有全部网卡读数有效时才提供 `nic.total`。来源可能覆盖同一批流量，不能相加。缺失表示暂无读数，零表示该采样区间内没有流量。
- 首页和托盘使用 `snapshot.rate_source` 选择显示来源，缺省值为 `aggregate`。桌面可通过 `config.patch` 分别设置 `proxy_rate_source` 和 `tun_rate_source`。两者均接受 `aggregate` 和 `nic`，仅后者接受 `tun`。变更会唤醒视图读者，不增加历史点，不改变 CLI 统计或网络配置版本。
- `state.view` 和单参数 `state.wait(sequence)` 返回完整速率历史，最多 60 个采样点。响应中有 `history_keep` 时，桌面端可用 `state.wait(sequence, agent_id)` 请求增量。保留上次视图末尾的 `history_keep` 个点，再追加本次 `history` 中的点。缺少 `history` 时不追加。实例更换、历史重置或旧采样全部过期时，`history_keep` 为 0，直接使用本次历史。若本地历史不足，重新读取 `state.view`。每次响应的 `snapshot` 都是完整状态。
- 长等待有独立并发上限。`agent.wait` 允许 2 个，`state.wait` 和 `status.wait` 各 16 个，`operation.get` 等待完成时允许 6 个，检查更新、下载与重新下载共用 4 个。超过上限时返回 `busy`，已完成操作仍可立即查询。其他短请求也计入 48 条连接的总上限。
- CLI 申请启动或切换调度时，Agent 在展示原生确认前记录网卡身份及绑定，确认后和实际执行前再次核对。设备替换、地址或 DNS 变化会使原确认失效。停止操作不依赖成功枚举网卡。
- 配置损坏时 `state.get` 返回 `repair`。此时不创建 Core、配置写入或更新服务，CLI 和 MCP 不可用。桌面握手只提供 `hello`、`agent.ping`、`agent.show`、`agent.quit`、`state.get` 和 `config.path`。桌面将 `agent.show` 绑定到握手返回的后台实例并打开原生修复窗口。修复重试后客户端需要重新握手。

## 桌面写入契约

下表给出 `desktop` 角色的有序 `params`。无参数用 `[]`。读取和写入应使用同一个 Agent 实例。配置、分流、订阅和更新分别校验自己的输入。

| 方法 | 参数 | 返回与约束 |
| --- | --- | --- |
| `config.get`、`config.patch` | `[]`、`[subset, fields]` | 读取当前设置，或提交只含声明字段的对象和非空字段名列表。拒绝多余、缺少、重复、空值和非白名单字段。显式的 `false` 有效 |
| `routing.get`、`routing.save` | `[]`、`[rules, order, revision]` | 返回规则快照。保存使用上次读取的编辑版本。写入受监视文件后返回 `published`，运行时采纳情况仍需单独验证 |
| `routing.validate`、`routing.preview` | `[rule, existing]`、`[type, values, outbound, existing]` | 对当前候选项或批量新增项校验和预览 |
| `routing.import`、`routing.export` | `[content]`、`[rules, order]` | 导入返回草稿，另行调用保存。导出使用传入的草稿 |
| `rulesets.snapshot`、`rulesets.save` | `[]`、`[sets, revision]` | 订阅有独立的编辑版本。更换来源需重新下载 |
| `rulesets.refresh`、`rulesets.entries` | `[id, revision]`、`[id, query, offset, limit]` | 刷新校验来源和版本，条目按条件分页 |
| `gateway.setup` | `[request]` | [管理云端网关](#云端网关配对)、验证线路或保存已授权的网卡和传输方式 |
| `multipath.start` | `[request]` | 手动启动[多路径实验](#多路径实验)。返回启动状态，同一时刻只接受一个任务 |
| `multipath.status`、`multipath.stop` | `[]` | 读取实验状态，或取消并等待子进程退出。停止后清除结果与临时口令 |
| `update.check`、`update.progress` | `[]` | 查询当前渠道的发布信息和后台任务进度 |
| `update.download`、`update.redownload` | `[release]` | 传回已核验的发布信息。返回本次安装凭据。普通下载允许复用，重新下载成功后替换凭据 |
| `update.install` | `[id]` | 只接受当前安装凭据。界面进程号来自管道连接。安装交接见[更新流程](../../docs/architecture/installation-transactions.md) |

发生编辑版本冲突时，保留本地草稿并重新读取对应快照，再由用户决定如何合并。客户端不得替换为新版本号后直接重发原草稿。

`state.view` 的 `snapshot.binding_refresh` 是可选的恢复原因。自动换绑时 `phase` 为 `starting`，原因包括 `ipv4`、`ipv6`、`dns`、`adapter`、`selection`、`waiting` 和 `retry`。此时允许停止并取消恢复。若有未清理的资源，优先显示 `cleanup_pending`，不提示用户再次启动。

## 云端网关配对

`gateway.setup` 仅对已核验 PID、绑定本次 `agent_id` 的桌面窗口开放。沿用 `Bridge.Invoke` 与桌面管道，修复模式、启动器、CLI 和 MCP 均无此能力。[Agent](../../desktop/internal/agent/gateway.go) 固定当前配置目录的 `multipath/plan.json`，以 20 秒为限调用同目录或 `bin` 中的 [Core 子命令](../../desktop/internal/engineclient/gateway.go)。客户端不能指定文件路径、命令、私钥或出口 ID。界面仅传下表所列字段。重复、空值、未声明字段均无效。

| `action` | 另需字段 | 操作及成功结果 |
| --- | --- | --- |
| `inspect` | 无 | 只读，返回当前可用网卡 `inventory`、整个计划的版本 `revision` 和已保存的 `servers`。无计划时版本为 `empty`，列表为 `[]`。手工计划不由向导覆盖 |
| `identity` | `profile` | 本地创建或复用设备身份。返回 `device`，即设备公开 PEM 证书的标准 Base64 编码，供节点管理员批准 |
| `verify` | `profile`、`adapters` | 逐卡向节点认证并探测。至少一条线路可用即可成功。只验证到网关的线路和目标授权，不连接最终应用目标 |
| `save` | `profile`、`adapters`、`revision`、可选的 `name`、`server_id`、`bonding_mode`、`server_selection` 和 `fallback_ids` | 新增省略 `server_id`，编辑时传入原节点 ID 并保持原 `profile`。核对整个计划的版本，再验证该节点的全部所选网卡。所有线路通过后写入，返回新 `revision` 和该节点的 `exit_id` |
| `rename` | `server_id`、`name`、`revision` | 仅修改显示名称，不发起网络探测。返回更新后的 `revision` |
| `clear_fallbacks` | `server_id`、`revision` | 仅清空该出口的候选，切回 `fixed`。离线或配对已过期时也可操作。保留原有授权、网卡、身份、聚合模式和其他出口的设置。成功返回新 `revision`，需要重新读取列表。版本陈旧、服务器不存在或没有候选时返回 `conflict` |
| `delete` | `server_id`、`revision` | 仅移除指定网关及其线路许可，返回更新后的 `revision`。删除最后一个节点返回 `empty`。保留设备配对证书和密钥以便重新导入 |

- `servers` 最多 16 项。每项有 `id`、`name`、`profile`、`adapters` 和 `exit_id`，过期项附带 `error="profile"`。仅有一台有效服务器时，顶层也返回旧版单台字段。旧版单节点请求同时省略 `name` 和 `server_id` 时，允许以相同 `profile` 更新线路。新增时建议始终传入 `name`，空字符串使用节点地址，非空名称去除首尾空白后最多 40 个可打印字符。
- `server_id` 取自该项的 `id`（`gw_` 加 20 位小写十六进制），对应的 `exit_id` 为 `remote_` 加 `id`。编辑线路或名称不改变规则指向。节点可共享实体网卡，各自独立选择协议。已有规则引用该出口时须先移除引用，包括已停用的规则。修改不会自动启动 TUN 或改写规则。
- 管理器生成的多节点或带名称的计划采用 `managed_by="gateway-v1"`，每个网卡授权条目只指向一个节点。单台、未命名的旧计划继续使用原编码。只有计划内容符合向导生成的完整格式时才可写入。保存、改名或删除后须重新读取列表。
- `profile` 含 `version`、`endpoint`（公网节点 IPv4 和端口）、`target`、`certificate`（单个节点公开 PEM 证书）。版本 1 只接受一个公网 IPv4 和 TCP 端口。版本 2 只接受 `target="public"`，版本 3 只接受 `target="dual"`。两者节点端口 1024–65535，使用各自独立的身份和出口 ID。保存的 plan.json 文件格式仍为版本 1。私钥各自留在本机。
- `inventory` 中每项含 `if_index`、`source_ipv4` 和 `name`。提交的 `adapters` 为一至四条不同线路，每项只含 `if_index`、`source_ipv4` 和 `transport`（`auto`、`tcp`、`quic`，版本 2、3 还可用 `split`）。每次验证或保存前都须重新匹配在线、已选中或已授权的实体网卡。不会自动授予权限。旧计划未指定协议时仍使用 QUIC。
- `verify` 和 `save` 返回的 `paths` 按网卡列出 `if_index`、`transport`、`rtt_ms` 和 `kbps`。协议是本次用于 TCP 的探测结果，不可用时为空字符串。`split` 使用 TLS/TCP，独立验证 QUIC。可选的 `quic_ready=true` 表示版本 2、3 的 QUIC 探测成功且对端支持数据报，不表示 UDP 目标已响应。成功状态为 `ok`，失败状态为 `error`。`error` 可为 `invalid_request`、`profile`、`identity`、`plan`、`conflict`、`unreachable`、`unavailable`、`adapters`、`busy`、`timeout`、`duplicate`（已存在）、`limit`（达到上限）或 `in_use`（规则仍在引用）。
- 同一时刻只执行一次设置请求。对 `inspect` 外最近 64 个请求 ID 进行去重。回执中断或版本冲突时重新读取计划，禁止自动重放。已有 TUN 和临时代理需重启后采用新计划。

双栈网关的 `save` 及 `inspect.servers[]` 使用同一组可选策略字段。编辑时省略未改动的策略，重置时显式提交默认值。原有方法名、角色和控制协议版本不变，旧版 Core 遇到未知字段拒绝请求。

- `bonding_mode` 取 `auto`（默认）、`speed`、`latency`、`redundant` 或 `failover`。自适应以外的模式需要支持模式帧的网关。
- `server_selection` 取 `fixed`（默认）、`smart` 或 `failover`。后两项同时提交 `fallback_ids`，按优先顺序包含一至三个互不相同的其他双栈服务器 ID，不带 `remote_` 前缀。固定时清空候选。没有递归引用，候选的网卡和身份仅供本候选使用。未配对、越权、重复及自引用拒绝保存。错误码 `candidates` 表示策略或候选无效，`in_use` 也包括全局默认和其他候选列表中的引用。

## 网关实时线路

TUN 运行时，`state.get` 及 `state.view`、`state.wait` 的网络快照可附带 `gateway_paths`。每行由授权的 `exit_id`、可选的实际服务器 `server_id` 和网卡 `if_index` 唯一标识。服务器组每个成员独立计量。无网关出口、会话尚未提交或 TUN 停止时省略该数组。监控本身无需额外探测，不开启临时代理。

| 字段 | 定义 |
| --- | --- |
| `sampled_at` | Agent 收到工作进程样本的 UTC 时间，RFC 3339 |
| `up_bps`、`down_bps` | 本采样周期的业务比特数除以实际秒数。TCP 只统计对端确认或本地写入的首次交付量。UDP 统计完整提交或接收的载荷，发出不等于对端已收。短连接结束后的首个空闲样本仍可能有速率 |
| `tcp`、`udp` | 此刻挂接该网卡的应用 TCP 连接数和 UDP 关联数。一条多路连接可同时计入多行 |
| `rtt_ms` | 有测量值的活跃路径的平均响应时间。QUIC 取平滑 RTT。TCP 初始使用 TLS 握手时间，随后使用 SYNC 回声时间，包含排队和对端心跳等待。零表示暂无样本 |
| `state` | `idle` 空闲，`connecting` 建连中，`active` 有连接，`degraded` 部分连接故障，`offline` 暂无可用连接且检测到失败，`stale` 样本超过 4 秒未更新 |

连接关闭后保留短暂的失败指示，4 秒后无新活动则恢复空闲。网关工作进程退出时标记对应出口离线。离线的进程和过期样本都清除速率、延迟和连接数。上游没有新快照时，界面也需检查样本年龄。此状态描述用户实际使用的通道，空闲时不保证网关可达。

## 多路径实验

手动分流使用原有 `routing.*` 方法。可选的多路径出口提供 `id` 和 `target`。新规则保存 `outbound` 以及对应的 `remote_target`（完整 IPv4 地址和 TCP 端口，或明确的 `public`、`dual`）。只有旧版固定单地址 IP 规则可省略该绑定。选择本地出口时删除此字段。导入、导出与重新编辑都保留原目标。启用的规则在校验、保存和 TUN 启动时都须与当前计划一致。多条规则可共用一个出口。批量预览和订阅不接受多路径出口。全局默认通过 `config.patch` 的 `default_outbound` 设置，允许已授权的 `dual` 出口，与 `local_policy.only_apps` 互斥。即使没有显式规则，启动和预检也必须校验网卡授权及计划摘要。

固定授权时，进程规则匹配进程名与固定 IP 的交集。域名规则含子域名，识别成功后若目标不含授权 IP 则拒绝连接。IP 规则只允许对应单地址。每条命中规则均仅放行已授权的 TCP 端口。公网授权时，进程、域名及 IPv4 CIDR 规则保留原目标，双栈版还可使用 IPv6 单地址或 CIDR，允许经网关访问符合策略的公网 TCP/UDP 端口。仅 `mode=route` 且配对文件摘要和所选出口授权都匹配时，内部代理才接受 `target=public` 或 `target=dual`。变更已启用的远端规则或配对文件需要重新启动 TUN，`restart_reason` 为 `remote_exit`。配对文件摘要和工作进程身份仅在本机内部核对。

三个方法都要求桌面角色、经传输层核验的进程和本次握手的 `agent_id`。通过 [Agent](../../desktop/internal/agent/multipath.go) 独立运行，使用安装目录中的 [Core 子命令](../../desktop/internal/engineclient/multipath.go)。不启动 Core 服务、不写入现有配置、不接管路由、系统代理或 TUN。修复模式、启动器、CLI 和 MCP 均无此能力。

`request` 是一个对象，`mode` 和 `scheduler` 必填。调度选项为 `adaptive`、`eta`、`balanced`。不接受未声明、重复或空值字段。只有下列两种远端模式会打开当前配置目录下的 `multipath/plan.json`。桌面不能传文件路径、密钥、节点地址或网卡列表。

| mode | 另需字段 | 工作范围 |
| --- | --- | --- |
| `independent`、`shared` | 无 | 双路回环下载 1536 KiB。后者对两条路径共用发送限额 |
| `paired` | `exit_id` | 向已配对实验节点的内置目标上传 1 MiB 合成数据 |
| `proxy` | `exit_id`、`target` | 监听本机随机端口，只允许带临时认证的 SOCKS5 CONNECT 访问指定公网 IPv4 和 TCP 端口。服务端也须授权同一目标 |

`exit_id` 须匹配 `^remote_[a-z0-9_]{1,41}$`。`target` 的格式为 `IPv4:端口`，不解析域名。Core 再次核对地址、配对身份、网卡和固定目标。合成测试最长 45 秒，代理最长 10 分钟。合成数据量不含协议开销，临时代理按使用者实际请求转发流量。

所有方法返回 `state`。正常状态为 `idle`、`running`、`completed` 或 `listening`。任务状态附带原选项，`plan_path` 仅供展示。失败时 `state` 为 `error`，`error` 字段只包含 `invalid_request`、`busy`、`unavailable`、`plan`、`target`、`timeout`、`transfer` 或 `failed`。对并发启动返回 `busy` 时，读取 `multipath.status` 获取仍在运行的任务。最近 64 次接纳的启动请求只保留去重所需的请求 ID，终态后重放返回控制层 `stale`。回执中断后查询状态，避免自动重启测试。

- `completed` 的 `result` 包含 `direction`、`mbps`、`bytes`、`max_gap_ms` 和按槽位排列的 `paths`。各路径包含 `bytes`、`rtt_ms`。逐路有效交付合计比应用载荷多 52 字节上传头或 112 字节下载回执。自适应结果可含 `adaptive`，记录 `state`、`strategy`、从 1 起的 `primary`（0 表示未选）、`single_mbps`、`joint_mbps` 和 `rounds`。
- `listening` 只表示本机已监听。远端连通性在发起实际连接时核实。仅此状态返回 `proxy.address`、`proxy.user`、`proxy.password` 和 UTC 时间 `expires_at`。凭据不进入全局快照、操作记录或日志。离开页面后任务保留，重新打开可读取状态。停止、退出或安装交接会撤销任务并等待子进程退出。

## 变更与重试

[网络操作](../../desktop/internal/session/operations.go)提交时绑定当前 Agent、请求 ID、角色、方法和参数。CLI 与启动器按已保存的模式启动，无需传入桌面预检参数。外部命令等待用户确认最多 45 秒，执行前复核配置版本。断开未确认的请求会取消等待。

桌面 `network.start` 的参数取决于模式。

| 模式 | 参数 | 校验 |
| --- | --- | --- |
| 本地代理 | `["proxy"]` | 采用后台保存的端口和接管设置 |
| TUN | `["tun", confirmation_id]` | 先调用 `tun.preflight`，核对就绪状态与警告，原样传回检查结果中的 `confirmation_id` |

TUN 确认与当前后台、配置版本、出口绑定和风险提示关联。相同条件下可复用一次 8 秒内的检查。超时会重新检查，风险或出口变化需要重新确认。缺失或不匹配的确认会返回 `stale`。桌面与 Agent 应使用同一安装包的版本，旧界面只传模式时无法启动新版后台的 TUN。

操作获接纳后由 Agent 继续执行，状态为 `running`、`succeeded`、`canceled` 或 `failed`。停止会先取消未完成的启动并等待回滚。Agent 在内存中保留最近 128 个已结束操作。[客户端](../../desktop/internal/agentclient/application.go)核对实例、操作 ID、方法、起止时间、结果与错误的对应关系。若提交回执中断或无效，使用 `operation.get` 传入原请求 ID 和是否等待完成，查询原实例。遇到 `stale` 或 `unknown` 先读取状态，不自动重发变更。

调度策略写入丢失提交回执时，查询结果须包含与本次请求一致的 `strategy` 才能确认成功。策略冲突返回 `conflict`。如果结果缺少可核实的策略，CLI 保留待确认状态。CLI 在 `next.argv` 中携带 `--expected-strategy`，用于客户端核对原请求，`operation.get` 的协议参数仍为操作 ID 和是否等待完成。调用方应将预期策略与原实例 ID、操作 ID 一起保存，以便重启后继续核对。

[角色契约测试](../../desktop/internal/agent/agent_test.go)将四种角色实际返回的能力逐一与清单对照。[依赖测试](../../desktop/architecture_test.go)检查各程序编译依赖。长期目标与实机验收范围分别见[架构设计](../../docs/architecture/backend-control.md)和[本轮验收](../../docs/validation/backend-completion-2026-12-21.md)。

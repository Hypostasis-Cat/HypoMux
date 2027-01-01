# HypoMux CLI

安装包将 `hypomux-cli.exe` 与 `hypomux.exe` 放在同一目录。通过安装目录中的原始文件名运行，两者须位于同一 Windows 用户和登录会话。后台的「设置 → 高级网络 → 本地自动化」控制 CLI 和 [MCP](../hypomux-mcp/README.md) 的访问权限。

## 首次使用

在 Windows 安装目录打开 PowerShell。首次使用前，先在桌面授权允许作为出口的网卡，按需设置端口。普通查询不会启动后台或接管网络。

```powershell
.\hypomux-cli.exe --version
.\hypomux-cli.exe doctor --json
.\hypomux-cli.exe agent start
.\hypomux-cli.exe capabilities
.\hypomux-cli.exe permissions
.\hypomux-cli.exe status
.\hypomux-cli.exe adapters list
```

- `version` 和 `--version` 离线也会显示 CLI 与协议版本。使用 `version --agent` 附加查询 Agent 版本及已连接的 Core 版本。
- `doctor` 检查安装文件、握手、发行版本和采样状态，不发起联网探测。后台离线时仍有 `data.checks`，退出码为 3。检查外部控制设置、程序目录、登录会话和提升权限时可参考 `error.hint`。
- `agent start` 只请求启动后台。`capabilities` 列出本次握手可用的命令。用 `status --help` 或 `traffic watch --help` 查看具体用法。

## 给 AI 助手接入 HypoMux

`hypomux-cli skill` 离线输出完整的 [HypoMux 使用 Skill](skills/hypomux/SKILL.md)。它随 CLI 编译，不连接后台、不自动写入客户端目录。`skill --json` 返回 `data.name` 和 `data.markdown`。开发源码时使用仓库根目录的[开发指引](../../../SKILL.md)。

在安装目录用 PowerShell 7 导出 Skill，再将生成的 `hypomux` 文件夹整体导入客户端。若目标目录已存在，示例会停止以保留原文件。

```powershell
$skill = .\hypomux-cli.exe skill --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or -not $skill.data.markdown) { throw '未取得 Skill' }
$folder = New-Item -ItemType Directory -Path (Join-Path $HOME 'hypomux') -ErrorAction Stop
Set-Content -LiteralPath (Join-Path $folder.FullName 'SKILL.md') -Value $skill.data.markdown -Encoding utf8NoBOM -NoNewline
```

接入后可以问「我选了有线和 Wi-Fi，下载时两张卡都在传输吗？只查看现状」。助手可通过 CLI 直接查询，使用这个 Skill 无需额外配置 MCP。只支持 MCP 的客户端可使用[独立只读工具](../hypomux-mcp/README.md)。

## 命令发现

在 64 位 PowerShell 里可从安装器登记的位置查找 CLI。依次检查当前用户安装和全机安装，使用安装目录中的完整路径。

```powershell
$cli = $null
foreach ($hive in 'HKCU:', 'HKLM:') {
    $key = "$hive\Software\Microsoft\Windows\CurrentVersion\Uninstall\HypoMux"
    $dir = Get-ItemPropertyValue -LiteralPath $key -Name InstallLocation -ErrorAction SilentlyContinue
    if ($dir -and (Test-Path -LiteralPath (Join-Path $dir 'hypomux-cli.exe') -PathType Leaf)) {
        $cli = Join-Path $dir 'hypomux-cli.exe'
        break
    }
}
if (-not $cli) { throw '找不到已安装的 HypoMux CLI。若使用解包版本，请直接指定其完整路径。' }

& $cli --version --json
& $cli commands --json
& $cli capabilities --json
& $cli status --json
& $cli traffic summary --json
```

- `version`（也可写成 `--version`）和 `commands` 可离线运行。`data.version` 是 CLI 的构建版本，未注入发布版本的源码构建返回 `dev`。
- `commands` 返回 `data.commands`、`data.globalOptions` 和 `data.schedulingStrategies`。每条命令含可直接传给子进程的 `argv`，以及 `positionals`、`options`、`effect`、`approval` 和供人阅读的 `usage`、`description`。持续输出带 `streaming: true`。直接拼接参数数组，避免解析 `usage` 或经 Shell 拼命令。
- 参数描述的 `type` 为 `boolean`、`string`、`integer`、`duration` 或 `enum`，按需提供 `required`、`values`、`default`、`maximum`、`requires` 和 `writeOnly`。`repeatable` 表示选项或位置参数可重复，`multiple` 表示同一选项可接多个值。`exactlyOneOf` 表示列出的参数必须选一个。`--timeout` 对后台调用生效，时长使用 `500ms`、`30s` 或 `2m` 等格式。
- `effect` 值为 `local`、`read`、`start-agent`、`probe`、`write` 或 `preview-or-write`。`probe` 会主动发出网络探测。`approval: "local-user"` 表示提交变更或发起探测需要本机用户确认。`previewOption` 指明可切换到只读预览的选项，带 `writeOnly: true` 的选项只适用于正式提交。调度预览使用 `scheduling set --dry-run`。
- `capabilities` 返回顶层 `agentID` 及 `data.availableCommands`。按命令名与离线目录的 `command` 字段对照。`data.commands`（带语法的列表）、`data.methods` 和 `data.agent_id` 仍可读取。命令可用性随实例和后台设置变化。
- 查询不会自动启动后台。需要显式启动时运行 `agent start`，它会等待后台握手，聚合启停仍由独立命令申请。

## 读取状态

| 命令 | 读取内容 |
| --- | --- |
| `status --json` | 网络阶段、模式、策略、Core 连接、收发速率、连接数和采样时间 |
| `adapters list --json` | 匿名链路 ID、类型、选中状态、出口权限、权重、速率和连接数 |
| `traffic summary --json` | 被动采集并输出一份总量和分卡汇总。默认最多 6 条状态或 15 秒，先到即停 |
| `traffic watch --count 5 --duration 20s --json` | 每行一个状态快照，达到 5 条或 20 秒后退出。中断订阅后聚合继续运行 |

`--json` 使用 UTF-8，当前 `schemaVersion` 为 1。单次命令在 stdout 输出一份带 `schemaVersion`、`exitCode`、`status` 的对象。按 `error.code` 分支，用 `error.message` 展示给人。聚合与网卡速率单位为字节每秒。`sequence`、`session_bytes`、`skippedSequences` 为十进制字符串，避免大整数精度丢失。

按顶层 `agentID` 关联状态、采样序号和匿名链路 ID。Agent 重启后重新读取链路列表。订阅恢复后首条输出带 `reconnected`，同一实例跳过的序号数由 `skippedSequences` 给出。`stale: true` 表示快照已过期，`cleanup_pending: true` 表示后台仍需完成网络清理。`offline` 表示无法连接后台，后台在线时的停止阶段由 `data.phase` 表达。

`traffic watch` 的 `--count` 按实际输出的快照计数，范围为 1 到 1,000,000。`--duration` 限制总订阅时长，包含初次握手、重连和等待输出管道，上限 24 小时。两个条件可同时指定，先到即停，退出码为 0，可能少于指定条数。如果到期时管道仍堵塞，读取方只处理以换行符结束的完整记录。到期前遇到不可恢复的错误时，最后一行包含 `error` 并以非零退出码结束。

### 两张卡是否同时下载

在下载期间执行 `hypomux-cli traffic summary --count 10 --duration 20s --json`。命令复用后台分卡采样，不发起下载或测速。它只在后台支持 `traffic` 时可用。两个选项分别覆盖默认值，`--timeout` 约束单次请求和重连。

| 字段 | 如何判断 |
| --- | --- |
| `snapshots`、`first_sampled_at`、`last_sampled_at` | 不同状态数和时间范围。多个状态共用同一个 `rate_sampled_at` 时只计一次速率，旧后台按 `sampled_at` 去重。状态条数不能换算为秒数 |
| `valid_samples`、`download_samples`、`upload_samples` | 合计和每个 `adapters[]` 分别统计有效速率次数、其中下载或上传大于零的次数 |
| `peak_download_bps`、`peak_upload_bps` | 有效采样中的各自峰值，单位为字节/秒。缺少有效采样时省略，实测空闲时为零 |
| `multi_link_valid_samples`、`multi_download_samples` | 同一采样中至少两张卡速率有效的次数，以及其中至少两张卡同时有下载的次数 |

例如前者为 5、后者为 2，表示 5 次可比较的采样中有 2 次观察到同时下载。若前者为 0，无法判断。统计包含 Core 转发的所有应用流量，无法据此确认某个应用使用了哪张卡，也不能把各卡峰值相加。用 `adapters list` 和 `config show` 核对选卡、入池和生效配置。

首次读到停止、过期或待清理的状态时立即返回，速率有效次数为零。采集中发现后台实例、会话 ID、模式或策略改变，采样时间回退，或原活动状态失效时，返回 `stale` 和退出码 5，不合并前后数据。正常达到时限时按已获得的样本汇总。未取得任何快照或断线后未能恢复采集时返回错误。

## 分项权限

在桌面端进入「设置 → 高级网络 → 本地自动化」。总开关控制 CLI 与 MCP 连接，另有五项开关分别控制 CLI 能否申请启停聚合、修改聚合配置、主动体检、检测 NAT、启停热点。原配置没有分项设置时，默认允许申请，**每次实际操作仍须在本机确认**。只保留查询功能时，打开总开关并关闭五项申请权限即可。

`permissions --json` 列出各操作的权限。`approval_required` 表示可申请一次本机确认，`disabled` 表示桌面已禁用，`unavailable` 表示当前后台未提供。关闭分项后仍可查状态或原回执。变更权限会取消待确认请求及正在执行的 CLI 体检和 NAT 探测。关闭总开关后 CLI 和 MCP 都不能连接。

## 选卡、权重与模式

先查 `adapters list --json`，从 `data` 里选取 `allowed=true` 且 `online=true` 的网卡。将示例中的 `link-A`、`link-B` 换成返回的匿名 ID。后台重启后需重新取 ID。脚本可用 `--agent-id` 指定本次查询的 `agentID`，防止向另一个后台实例提交。

```powershell
.\hypomux-cli.exe adapters list --json
.\hypomux-cli.exe config show --json
.\hypomux-cli.exe configure --adapters link-A link-B --strategy weighted --weight link-A=3 --weight link-B=1 --dry-run --json
```

`--dry-run` 只预览。核对 `before`、`after`、`restart_required`、`connections` 和 `existing_connections` 后，将 `--dry-run` 换成 `--wait` 提交。在本机确认一次即可提交整组变更。确认期间如网卡、配置或会话有变化，重新查询并预览。

也可分开预览单项变更。

```powershell
.\hypomux-cli.exe adapters select link-A link-B --dry-run
.\hypomux-cli.exe adapters weight link-A 3 --dry-run
.\hypomux-cli.exe scheduling set --strategy weighted --weight link-A=3 --dry-run
.\hypomux-cli.exe mode set tun --dry-run
```

- `adapters select` 和 `--adapters` 会替换完整选卡列表。可指定 1 至 64 张不同网卡，移出的网卡保留授权。不传选卡参数时保留原列表。
- 权重为 1 至 100 的整数，只能给变更后仍选中的可用网卡设置。未指定的权重会保留。单独改权重会保留调度策略，只有 `weighted` 按权重分配。
- 停止状态提交后仅保存配置。运行中的选卡和调权重可影响后续新连接，保留已有连接。若预览返回 `requires_stop`，应先确认可以断开现有连接，再执行 `stop --wait`。切换 `proxy` 和 `tun` 需要先停止，直接提交会返回退出码 5。提交成功后按需执行 `start --wait`。
- `config show` 对比已保存的 `saved` 和运行中的 `active`。`state` 为 `saved` 表示当前仅保存，`applied` 表示一致，`partial` 表示实际成员、权重或策略有差异，`restart_required` 表示模式有差异，`unknown` 表示暂时无法核实。

## 网关、Steam 与分流摘要

```powershell
.\hypomux-cli.exe gateway status --json
.\hypomux-cli.exe steam status --json
.\hypomux-cli.exe rules list --json
```

- `gateway status` 查看 TUN 网关的匿名路径、RTT（毫秒）和 TCP、UDP 连接数。`down_bps`、`up_bps` 的单位为**比特每秒**，见 `rate_unit`。`alternate_in_use` 表示有其他节点正在承载连接或流量，智能分配也可能产生该结果。`stale` 和 `no_samples` 都不能用于判断空闲。
- `steam status` 分别显示 Steam CDN 优选的保存设置 `configured`、运行状态 `state`、实际开关 `enabled` 和替换、回退、传输统计。
- `rules list` 只给出规则分类计数、订阅和待下载数量，以及 TUN 是否需要重启。`compatible` 表示与当前会话兼容，不能据此断定规则已加载。三项查询均为只读。

## 诊断与报告

```powershell
.\hypomux-cli.exe preflight --json
.\hypomux-cli.exe diagnose --latest
.\hypomux-cli.exe diagnose
.\hypomux-cli.exe report --json | Set-Content -Encoding utf8 .\hypomux-report.json
```

- `preflight` 按已保存网卡检查 TUN 启动条件，不修改系统网络，也不消费桌面启动确认。退出 0 表示成功取得结果。请另查 `data.ready` 和 `data.issues`。
- `diagnose --latest`（也可用 `diagnostics latest`）只查最近一次体检，无记录时返回 `idle`。`diagnose` 经本机确认后从已选可用网卡向内置目标发送 ICMP 和 TCP/TLS 探测。可重复指定 `--adapter ID`，ID 来自本次后台的 `adapters list`。后台更换后重新获取。探测超时可先查 `--latest`。
- `report` 汇总版本、状态、匿名链路、最近一次体检和预检。未预检时 `data.preflight.available=false`。报告不触发上述两项检查，不包含本机代理端口、网卡名称、地址、凭据、原始日志或启动确认 ID。分享前仍建议核对版本、时间和流量统计。
- `report` 的 `data.issues[]` 可用 `link_id` 关联已选网卡。`link_offline` 表示当前不可用，`link_unobserved` 表示缺少运行采样，`link_not_participating` 表示有观察记录但未入池，`link_cooldown` 表示冷却中，`link_no_rate` 表示速率尚不可用。有效零速率本身不会产生告警。

## 启停与流量

```powershell
.\hypomux-cli.exe start --wait
.\hypomux-cli.exe proxy show
.\hypomux-cli.exe traffic watch --per-adapter --count 10 --json
.\hypomux-cli.exe scheduling set --strategy weighted --dry-run
.\hypomux-cli.exe stop --wait
```

- 启停、实际提交调度策略和主动体检均要在本机确认，确认窗口最长等待 45 秒。调度预览不写配置。`--wait` 等待操作结束，超时不会撤销已受理的启停或调度操作。
- `start`、`stop`、主动 `diagnose` 和其他需要确认的命令都支持 `--agent-id ID`。实例已更换时返回退出码 5。`scheduling set --dry-run` 在停止时显示已保存的策略和 `existing_connections=none`，运行时显示当前策略和 `retained`。
- 停止聚合会同时关闭正在共享的热点。确认框会提示可能断开的设备数。已禁用 CLI 热点操作时，需先在桌面关闭热点。确认期间若聚合或热点会话已更换，需重新核对。
- 代理模式下，`proxy show --json` 仅在 `data.active=true` 时返回当前会话的 `http_port` 和 `socks_port`，本机地址为 `127.0.0.1`。`system_proxy_takeover=false` 时应用需自行指定代理。
- TUN 的 `phase=running` 仅表示会话运行中。检查 `connectivity` 的值，`verified` 为探测通过，`unverified` 为未通过，`skipped` 为跳过，`unknown` 为暂无结论。`ipv4_only_fallback=true` 表示已回退到仅 IPv4。
- `download_bps`、`upload_bps` 单位均为字节每秒，口径为 Core 转发量。`sample_valid=false` 表示没有有效速率，不能按空闲处理。`selected` 为当前选卡，`participating` 为实际加入聚合池。`adapters list` 还会扫描网卡并标记 `online`。
- `traffic watch` 默认只看汇总，按 Ctrl+C 结束。`--per-adapter` 在同一采样下附加分卡数据。`--count N` 输出 N 条不同状态后退出。重连看 `reconnected`，同实例跳号看 `skippedSequences`。状态变化也能触发输出，条数并不代表秒数。

## 热点共享

先在桌面保存热点配置并启动 TUN 聚合。CLI 不接收热点名、密码、无线网卡或设备参数。用下列命令检查当前状态、预览影响并申请开启。

```powershell
.\hypomux-cli.exe hotspot status --json
.\hypomux-cli.exe hotspot start --dry-run
.\hypomux-cli.exe hotspot start --wait --timeout 4m
```

`ready` 表示当前有可用于共享的 TUN 环境。`state=running` 表示热点已启动，`gateway_ready=true` 表示本地网关就绪。只有 `sharing_verified=true` 才表示已核实共享接口。`clients` 为当前接入的设备数。手机能否联网还需从设备端测试。若启动等待超时，请先用 `operation current --wait` 或原回执核对。

`sharing_check` 可帮助区分未验证原因。`unobserved` 表示传统 ICS 未返回接口，`transitional` 表示接口尚在切换，`query_error` 表示系统查询失败。后台会继续检查。旧版后台可能省略此字段。

```powershell
.\hypomux-cli.exe hotspot stop --dry-run
.\hypomux-cli.exe hotspot stop --wait
```

停止热点会断开接入设备并保留聚合。确认期间如会话更换，后台会拒绝停止新热点。若状态为 `failed` 且 `cleanup_complete=false`，请在桌面检查热点与共享设置。

## NAT 检测和系统状态

以下查询不发送 STUN 数据包，不修改系统设置。

```powershell
.\hypomux-cli.exe nat status --json
.\hypomux-cli.exe nat firewall --json
.\hypomux-cli.exe wfp status --json
```

- `nat status` 返回本次后台最近一次 NAT 检测的脱敏结果，尚未检测时为 `idle`。`attempts` 只包含结果代码。`mapped_endpoint_observed=true` 表示已收到映射地址，CLI 不返回地址本身。`mapping` 和 `filtering` 分别表示映射和过滤行为。即使已收到回包，`state=inconclusive` 或 `host_firewall_limited=true` 仍表示无法确认完整类型。
- `nat firewall` 查看 Windows 防火墙是否启用，以及当前后台程序的 UDP 入站规则。若 `enabled=false`，`allowed=true` 也可能来自防火墙已关闭。需要放行时在桌面 NAT 检测页操作。
- `wfp status` 仅在当前后台权限下尝试打开本机 WFP 引擎，返回 `engine_available`、严格路由设置 `strict_route` 与历史兼容性问题 `remembered_failure`。引擎无法访问也可能与权限有关。需要修复时在桌面「设置 → 高级网络」中操作。

**主动检测需要先停止聚合。** 从 `adapters list --json` 选取 `selected=true` 且 `ipv4_available=true` 的一张网卡，用其匿名 ID 替换下例中的 `link-A`。NAT 检测使用 IPv4，即使电脑同时开启 IPv6 也需要该网卡具备 IPv4 地址。

```powershell
.\hypomux-cli.exe nat detect --adapter link-A --json
```

确认后检测会向内置 STUN 服务器发送 UDP 数据包，对方能看到出口公网地址。CLI 不接受自定义服务器，也不会使用桌面添加的服务器。命令同步等待，断开或取消会终止此次探测。退出码 0 表示已取得结果，脚本还需检查 `data.state` 和 `data.nat_type`。

## 申请变更与查询回执

```powershell
& $cli scheduling set --strategy latency-first --dry-run --json
$capabilities = & $cli capabilities --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $capabilities.data.availableCommands -notcontains 'start') {
    throw 'HypoMux start is unavailable'
}
$receipt = @{ agentID = $capabilities.agentID; operationID = [guid]::NewGuid().ToString('N') }
$receipt | ConvertTo-Json | Set-Content -LiteralPath './receipt.json' -Encoding utf8 -ErrorAction Stop
# 此命令会请求本机确认。
& $cli start "--agent-id=$($receipt.agentID)" "--operation-id=$($receipt.operationID)" --json
# 在恢复进程中，从该任务的记录读取原 ID，再查询原后台实例。
$receipt = Get-Content -Raw -LiteralPath './receipt.json' | ConvertFrom-Json
& $cli operation get "--operation-id=$($receipt.operationID)" "--agent-id=$($receipt.agentID)" --wait --timeout 30s --json
```

启停、配置变更和热点操作均需本机用户确认。启停使用后台保存的配置。命令默认时限为 2 分钟，`hotspot start --wait` 默认 4 分钟，可用 `--timeout 30s` 等正时长覆盖，上限 10 分钟。流量订阅按请求和重连分别计时。

写入时 `--operation-id` 接受 1 至 96 个 ASCII 字母、数字、连字符或下划线，须同时提供 `--agent-id`。每个新的写入意图生成独立 UUID，提交前把两个 ID 持久化到该任务专用的记录。这样即使 CLI 在输出回执前被终止，也能用原 ID 查询。`operation get` 同时支持位置参数形式 `operation get ID`。同一实例保留最近 128 项已结束操作，历史随实例退出而失效。

单独提交调度策略（`scheduling set` 不带 `--weight`）前还要保存请求的策略。进程重启后，使用保存的操作 ID、`--agent-id` 和 `--expected-strategy NAME` 执行 `operation get`。调度写入返回的 `next.argv` 会携带该选项，后续重查会继续保留。回执策略与预期一致时才能确认成功，策略冲突返回退出码 5，回执不足以核实时返回待确认和退出码 6。省略该选项时，查询返回该 ID 对应的记录。

保存回执中的 `agentID`、`operationID`、`acceptance`。`acceptance: "accepted"` 表示后台已接受，`"unknown"` 表示提交回执丢失，字段缺省时按 `status` 和 `error.code` 处理。`status: "running"` 配合退出码 0 表示已取得回执，操作仍在执行。已接受的操作在 CLI 超时后会继续。`startedAt`、`finishedAt` 在取得相应后台时间时提供。`operation get` 可用 `--wait` 等待最终结果。

| `next.action` | 调用方处理 |
| --- | --- |
| `query-operation` | 按 `next.argv` 查询原实例和操作 ID。可以追加 `--wait`、`--timeout`，例如 PowerShell 中的 `& $cli @queryArgs --wait --timeout 30s`，其中 `$queryArgs = $result.next.argv` |
| `read-status` | 按 `next.argv` 读取实时状态。遇到 `stale`、`unknown` 或冲突时，先确认期望状态，再决定是否申请新的变更 |
| `check-agent` | 后台离线。根据任务授权决定是否显式执行 `agent start` |
| `check-local-access` | 检查外部控制设置、安装目录、权限和本机用户确认结果 |
| `check-version` | 使用来自同一安装包的 CLI 和后台 |

`next` 是可选的结构化提示。它提供的参数数组只用于查询。启停或写入调度需要调用方单独决定。

### 只停止这次任务新建的聚合

`agentID` 标识后台实例，`data.session_id` 标识一次聚合会话。即使后台没变，重新启动聚合后也会换一个会话 ID。`start --wait` 的成功回执中，`started_new_session=true` 表示本次请求创建了会话，`false` 表示沿用原会话。以下示例只在本次任务新建会话时申请停止，操作仍需要本机确认。

```powershell
$start = .\hypomux-cli.exe start --wait --json | ConvertFrom-Json
if ($LASTEXITCODE -ne 0 -or $start.status -ne 'succeeded') { throw '请先核对启动回执' }
try {
    .\hypomux-cli.exe status
    # 在这里执行需要聚合的任务
} finally {
    if ($start.data.started_new_session -eq $true -and $start.data.session_id -and $start.agentID) {
        .\hypomux-cli.exe stop --agent-id $start.agentID --session-id $start.data.session_id --wait --json
    }
}
```

旧后台未声明 `session_stop` 时，带 `--session-id` 的命令会返回版本错误。缺少会话信息或收到过期错误时，请保留当前连接。脚本不要自动退回无条件的 `stop`。

### 找回操作回执

操作结果为 `running` 时，即使退出 0 也只表示已受理。遇到 `unknown`、超时或回执解析错误，保留 `agentID` 和 `operationID`。用原实例核对结果，避免重复提交。有效回执附带 `method`、`startedAt` 和结束后的 `finishedAt`。

```powershell
$job = .\hypomux-cli.exe start --json | ConvertFrom-Json
if ($job.operationID -and $job.agentID) {
    .\hypomux-cli.exe operation get $job.operationID --agent-id $job.agentID --wait --json
}
```

如果丢失了操作 ID，执行 `.\hypomux-cli.exe operation current --wait --json`。它优先查本实例正在执行的 CLI 操作，其次查最近完成的 CLI 操作。没有记录时 `data.operation_id` 为空。多份脚本共享 CLI 角色，拿到原 ID 时优先用 `operation get` 精确查询。两种查询都不会重放变更。

## 退出码

| 退出码 | 含义 |
| --- | --- |
| 0 | 查询成功、操作成功或已取得运行中的回执 |
| 2 | 参数错误或控制协议版本不兼容 |
| 3 | 后台离线 |
| 4 | 拒绝、需要本机确认或权限不足 |
| 5 | 冲突、忙、实例失效或找不到操作 |
| 6 | 尚无最终结果或提交状态待确认 |
| 7 | 执行、连接、超时或输出错误 |
| 8 | 需要完成网络清理 |

参见[本机控制协议](../../../protocol/control/README.md#cli-观测与诊断)和[角色能力清单](../../../protocol/control/manifest.json)。

## Windows 接入实测

从仓库根目录使用打包后的 CLI。此测试需要当前 Windows 用户的 HypoMux 管道空闲。它使用临时配置和测试授权回调，通过真实命名管道测试独立 CLI 进程，并在后台接纳调度写入后延迟回执。

```powershell
$env:HYPOMUX_CLI_E2E_EXE = (Resolve-Path './desktop/bin/hypomux-cli.exe').Path
go -C desktop test -count=1 -v -run '^TestCLIFreshAgentProcess$' ./cmd/hypomux-cli
Remove-Item Env:HYPOMUX_CLI_E2E_EXE
```

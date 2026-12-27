# HypoMux CLI

安装包将 `hypomux-cli.exe` 与 `hypomux.exe` 放在同一目录。通过安装目录中的原始文件名运行，两者须位于同一 Windows 用户和登录会话。后台的「设置 → 高级 → 允许外部工具连接」控制 CLI 和 [MCP](../hypomux-mcp/README.md) 的访问权限。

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
```

- `version`（也可写成 `--version`）和 `commands` 可离线运行。`data.version` 是 CLI 的构建版本，未注入发布版本的源码构建返回 `dev`。
- `commands` 返回 `data.commands`、`data.globalOptions` 和 `data.schedulingStrategies`。每条命令含可直接传给子进程的 `argv`，以及 `positionals`、`options`、`effect`、`approval` 和供人阅读的 `usage`、`description`。持续输出带 `streaming: true`。直接拼接参数数组，避免解析 `usage` 或经 Shell 拼命令。
- 参数描述的 `type` 为 `boolean`、`string`、`integer`、`duration` 或 `enum`，按需提供 `required`、`values`、`default`、`maximum`、`requires` 和 `writeOnly`。`exactlyOneOf` 表示列出的参数必须选一个。`--timeout` 对后台调用生效，时长使用 `500ms`、`30s` 或 `2m` 等格式。
- `effect` 值为 `local`、`read`、`start-agent`、`write` 或 `preview-or-write`。`approval: "local-user"` 表示提交新的变更需要本机用户确认。`previewOption` 指明可切换到只读预览的选项，带 `writeOnly: true` 的选项只适用于正式提交。调度预览使用 `scheduling set --dry-run`。
- `capabilities` 返回顶层 `agentID` 及 `data.availableCommands`。按命令名与离线目录的 `command` 字段对照。`data.commands`（带语法的列表）、`data.methods` 和 `data.agent_id` 仍可读取。命令可用性随实例和后台设置变化。
- 查询不会自动启动后台。需要显式启动时运行 `agent start`，它会等待后台握手，聚合启停仍由独立命令申请。

## 读取状态

| 命令 | 读取内容 |
| --- | --- |
| `status --json` | 网络阶段、模式、策略、Core 连接、收发速率、连接数和采样时间 |
| `adapters list --json` | 匿名链路 ID、类型、选中状态、出口权限、权重、速率和连接数 |
| `traffic watch --count 5 --duration 20s --json` | 每行一个状态快照，达到 5 条或 20 秒后退出。中断订阅后聚合继续运行 |

`--json` 使用 UTF-8，单次命令在 stdout 输出一份带 `schemaVersion`、`exitCode`、`status` 的对象。按 `error.code` 分支，用 `error.message` 展示给人。速率单位为字节每秒。`sequence`、`session_bytes`、`skippedSequences` 为十进制字符串，避免大整数精度丢失。

按顶层 `agentID` 关联状态、采样序号和匿名链路 ID。Agent 重启后重新读取链路列表。订阅恢复后首条输出带 `reconnected`，同一实例跳过的序号数由 `skippedSequences` 给出。`stale: true` 表示快照已过期，`cleanup_pending: true` 表示后台仍需完成网络清理。`offline` 表示无法连接后台，后台在线时的停止阶段由 `data.phase` 表达。

`--count` 按实际输出的快照计数，范围为 1 到 1,000,000。`--duration` 限制总订阅时长，包含初次握手、重连和等待输出管道，上限 24 小时。两个条件可同时指定，先到即停，退出码为 0，可能少于指定条数。如果到期时管道仍堵塞，读取方只处理以换行符结束的完整记录。到期前遇到不可恢复的错误时，最后一行包含 `error` 并以非零退出码结束。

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

`start`、`stop` 和调度写入需要本机用户确认。启停使用后台保存的配置。命令默认时限为 2 分钟，可用 `--timeout 30s` 等正时长覆盖，上限 10 分钟。流量订阅按请求和重连分别计时。

写入时 `--operation-id` 接受 1 至 96 个 ASCII 字母、数字、连字符或下划线，须同时提供 `--agent-id`。每个新的写入意图生成独立 UUID，提交前把两个 ID 持久化到该任务专用的记录。这样即使 CLI 在输出回执前被终止，也能用原 ID 查询。`operation get` 同时支持位置参数形式 `operation get ID`。同一实例保留最近 128 项已结束操作，历史随实例退出而失效。

提交调度写入前还要保存请求的策略。进程重启后，使用保存的操作 ID、`--agent-id` 和 `--expected-strategy NAME` 执行 `operation get`。调度写入返回的 `next.argv` 会携带该选项，后续重查会继续保留。回执策略与预期一致时才能确认成功，策略冲突返回退出码 5，回执不足以核实时返回待确认和退出码 6。省略该选项时，查询返回该 ID 对应的记录。

保存回执中的 `agentID`、`operationID`、`acceptance`。`acceptance: "accepted"` 表示后台已接受，`"unknown"` 表示提交回执丢失，字段缺省时按 `status` 和 `error.code` 处理。`status: "running"` 配合退出码 0 表示已取得回执，操作仍在执行。已接受的操作在 CLI 超时后会继续。`startedAt`、`finishedAt` 在取得相应后台时间时提供。`operation get` 可用 `--wait` 等待最终结果。

| `next.action` | 调用方处理 |
| --- | --- |
| `query-operation` | 按 `next.argv` 查询原实例和操作 ID。可以追加 `--wait`、`--timeout`，例如 PowerShell 中的 `& $cli @queryArgs --wait --timeout 30s`，其中 `$queryArgs = $result.next.argv` |
| `read-status` | 按 `next.argv` 读取实时状态。遇到 `stale`、`unknown` 或冲突时，先确认期望状态，再决定是否申请新的变更 |
| `check-agent` | 后台离线。根据任务授权决定是否显式执行 `agent start` |
| `check-local-access` | 检查外部控制设置、安装目录、权限和本机用户确认结果 |
| `check-version` | 使用来自同一安装包的 CLI 和后台 |

`next` 是可选的结构化提示。它提供的参数数组只用于查询。启停或写入调度需要调用方单独决定。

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

本机通信与角色权限见 [Agent 控制协议](../../../protocol/control/README.md)。

## Windows 接入实测

从仓库根目录使用打包后的 CLI。此测试需要当前 Windows 用户的 HypoMux 管道空闲。它使用临时配置和测试授权回调，通过真实命名管道测试独立 CLI 进程，并在后台接纳调度写入后延迟回执。

```powershell
$env:HYPOMUX_CLI_E2E_EXE = (Resolve-Path './desktop/bin/hypomux-cli.exe').Path
go -C desktop test -count=1 -v -run '^TestCLIFreshAgentProcess$' ./cmd/hypomux-cli
Remove-Item Env:HYPOMUX_CLI_E2E_EXE
```

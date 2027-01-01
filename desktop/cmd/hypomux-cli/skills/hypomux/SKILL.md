---
name: hypomux
description: 使用 Windows 版 HypoMux CLI 排查多网卡聚合、下载速度、代理和 TUN 连通性，比较调度策略，按用户要求预览或执行受控变更。用于操作已安装的 HypoMux，开发源码时使用仓库的 hypomux-development 指引。
---

# 使用 HypoMux 排障

先围绕用户的问题读取本机证据。仅排障时保持现有网络、授权和配置。用用户的语言说明观察时段、能确认的事实、尚不能确定的原因和最有区分力的下一步。保留匿名链路 ID，避免收集完整配置、订阅、凭据或原始日志。

## 找到当前安装

优先用用户指定安装目录里的 `hypomux-cli.exe`。未知时在 64 位 PowerShell 里查安装记录。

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
if (-not $cli) { throw '未找到已安装的 CLI，便携版需要指定完整路径。' }
& $cli commands --json
& $cli capabilities --json
```

- 下文命令均通过 `& $cli` 用独立参数调用，追加 `--json`。离线目录给出 `argv`、影响和审批要求，按本次握手的 `data.availableCommands` 选择查询。先看 `exitCode`、`status`、`error.code`，成功后读取 `data`。只在同一 `agentID` 内关联匿名 ID。
- 连不上时用 `doctor` 核对同目录、同用户会话、版本和「设置 → 高级网络 → 本地自动化」。退出码 3 表示后台离线，`phase=stopped` 表示后台在线、聚合停止。用户需要启动后台时用 `agent start`，它不会启动聚合。尊重禁用的权限。
- 只有只读 MCP 时，用 `hypomux_status` 和 `hypomux_links` 查询当前快照。缺少字段表示未知。无法从快照推断一段时间的表现，无法用 MCP 提交变更。

## 双卡下载慢，或只有一张卡有流量

1. 看 `status`、`adapters list`，按需用 `config show` 对比 `saved` 和 `active`。`allowed` 是出口权限，`selected` 是选卡，`online` 是扫描可用，`participating` 才表示当前入池。`cooldown` 或 `probing` 时核对后续恢复情况。遇到 `stale` 或 `cleanup_pending` 先说明状态，暂缓速率判断。
2. 在用户的实际负载期间运行 `traffic summary --count 6 --duration 15s`。老版 CLI 支持分卡监视时可用 `traffic watch --per-adapter --count 6 --duration 15s`，逐行解析 JSON，按实例、会话和时间分开。不要为取样自行启动下载、测速或联网体检。
3. 逐卡看 `valid_samples` 和 `download_samples`。有效次数为零或 `sample_valid=false` 表示缺样。有效且下载次数为零只说明这些采样没观察到下载。`multi_link_valid_samples` 为零时无法判断多卡是否同时下载。否则用 `multi_download_samples` 查看同一采样中至少两张卡有下载的次数。它覆盖所有应用，不能归因到某个下载，也不能把不同时间的分卡峰值相加。Core 速率为字节/秒，换算 Mbps 时乘 8 再除以 1000000。
4. 本地聚合按新连接分配出口，单条 TCP 连接仍走一张卡。核对应用是否经过 HypoMux、是否存在并发新连接、有无指定出口。用 `report` 或 `diagnose --latest` 看已有体检，核对完成时间和匿名 ID。旧结果、ICMP 无响应或单次低速都不足以证明线路故障。

## 按症状补充证据

| 问题 | 检查方法 |
| --- | --- |
| 代理开了但没有流量 | 用 `proxy show` 确认 `active` 和当前端口。未接管系统代理时核对应用的代理设置。 |
| TUN 正在运行却无法联网 | 检查 `connectivity`、`ipv4_only_fallback`。跳过或未通过验证时不能断言联网成功。启动受阻可用 `preflight`，检查 `ready` 和 `issues`。 |
| 网关、Steam 或分流表现异常 | 按需查 `gateway status`、`steam status`、`rules list`。网关按 bit/s 统计。规则计数只能说明配置情况。 |
| 该选哪种调度 | 以 `round-robin` 做对照。持续并发下载可比较 `adaptive-throughput`，快慢线路搭配可比较 `elastic-throughput`，延迟敏感时考虑 `latency-first`。只有 `weighted` 按 1–100 的相对权重分配新连接，无法保证带宽比例。用同一负载的新连接复测。 |

## 用户要求变更时

- 先查 `permissions`。仅在请求涵盖相应影响时提交。主动 `diagnose` 会联网，`nat detect` 会发送 STUN 探测且需要聚合处于停止状态。两者和实际网络变更都需要用户在本机确认。不要替用户确认、修改授权或为探测擅自断网。
- 配置、调度和热点先用 `--dry-run`，如 `scheduling set --strategy weighted --dry-run`。核对当前实例、现有连接和重启影响。`--adapters` 会替换整组选卡。停止聚合会断开连接并关闭共享热点。
- 对支持回执的写入，提交前持久保存 `agentID` 和本次唯一的 `operationID`，用 `--agent-id`、`--operation-id` 和 `--wait` 绑定。单独设置调度策略还要保存目标策略。退出 0 但 `running` 只表示已受理。超时、断连或 `unknown` 时按原 ID 执行 `operation get`，调度回执加 `--expected-strategy`，避免重复提交。实例变化时重新核对状态和选卡。
- 成功后用 `status` 或 `config show` 验证实际生效范围。若请求包括任务结束后清理，仅在启动回执确认 `started_new_session=true` 时，使用原实例和 `--session-id` 停止本任务创建的会话。缺少会话凭据或会话已换时保留当前连接。

# Agent 本地控制协议 v1

[方法与帧上限](manifest.json)记录随本版发布的能力。[协议类型](../../desktop/internal/control/protocol.go)用于客户端和 Agent 之间的本机通信。Agent 与 Core 的私有 [JSONL 协议](../v1/README.md)单独演进。

## 建立连接

- [客户端](../../desktop/internal/agentclient/)每次调用打开一条本机命名管道。[服务端](../../desktop/internal/controlapi/)每条连接只处理一次请求，最多并发 48 条连接。取消等待会关闭该连接。
- [进程核对](../../desktop/internal/agentpeer/)检查对端的 Windows 用户、登录会话、进程映像所在目录、文件类型和程序名。角色由传输层提供。请求正文不能声明角色。这些检查不提供发布签名验证。
- 每帧使用 4 字节小端长度前缀，后接 UTF-8 JSON。单帧上限 1 MiB。超过单帧的消息按最多 720 KiB 原始数据分片，帧中 `_chunk` 为 Base64 数据，`more` 表示后续还有分片。组装后的 JSON 上限 16 MiB。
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
| `update.check`、`update.progress` | `[]` | 查询当前渠道的发布信息和后台任务进度 |
| `update.download`、`update.redownload` | `[release]` | 传回已核验的发布信息。返回本次安装凭据。普通下载允许复用，重新下载成功后替换凭据 |
| `update.install` | `[id]` | 只接受当前安装凭据。界面进程号来自管道连接。安装交接见[更新流程](../../docs/architecture/installation-transactions.md) |

发生编辑版本冲突时，保留本地草稿并重新读取对应快照，再由用户决定如何合并。客户端不得替换为新版本号后直接重发原草稿。

`state.view` 的 `snapshot.binding_refresh` 是可选的恢复原因。自动换绑时 `phase` 为 `starting`，原因包括 `ipv4`、`ipv6`、`dns`、`adapter`、`selection`、`waiting` 和 `retry`。此时允许停止并取消恢复。若有未清理的资源，优先显示 `cleanup_pending`，不提示用户再次启动。

## 变更与重试

[网络操作](../../desktop/internal/session/operations.go)提交时绑定当前 Agent、请求 ID、角色、方法和参数。桌面启动传入 `proxy` 或 `tun`，CLI 启动采用已保存的模式。外部命令等待用户确认最多 45 秒，执行前复核配置版本。断开未确认的请求会取消等待。

操作获接纳后由 Agent 继续执行，状态为 `running`、`succeeded`、`canceled` 或 `failed`。停止会先取消未完成的启动并等待回滚。Agent 在内存中保留最近 128 个已结束操作。若提交回执中断，使用 `operation.get` 传入原请求 ID 和是否等待完成，查询原实例。遇到 `stale` 或 `unknown` 先读取状态，不自动重发变更。

[角色契约测试](../../desktop/internal/agent/agent_test.go)将四种角色实际返回的能力逐一与清单对照。[依赖测试](../../desktop/architecture_test.go)检查各程序编译依赖。长期目标与实机验收范围分别见[架构设计](../../docs/architecture/backend-control.md)和[本轮验收](../../docs/validation/backend-completion-2026-12-21.md)。

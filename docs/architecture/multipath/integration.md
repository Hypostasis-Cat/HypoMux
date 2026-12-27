# 一 · Windows、sing-box 与规则接入

已实现的入口、限制和实网数据见 [TUN 分流与双网卡验收](tun-acceptance.md)。下文保留完整设计提案。当前仅开放已配对的固定 IPv4 服务和手动 IP 规则，按出口启动普通用户权限的 Core 子进程。

[方案首页](README.md) · [传输协议](transport.md) · [节点部署](server.md) · [验收计划](validation.md)

## 1. 顺着现有调用链改造

现有程序已经有三层控制边界。桌面读写 Agent，Agent 编译计划并协调启动，提权 Core 托管本地代理与 sing-box。新增的 Linux 服务端有独立的网络协议。不要把 [engine/internal/server](../../../engine/internal/server/server.go) 暴露到公网，它是本机控制协议的处理器。

| 现有入口 | 已有约束 | 计划中的改动 |
|---|---|---|
| [Profile](../../../desktop/internal/config/profile.go)、[引用收集](../../../desktop/internal/config/references.go)、[版本](../../../desktop/internal/config/revisions.go) | 默认规则、手工规则、订阅和 DNS 会引用网卡，目前只收集 `nic_` | 新增节点、远端出口、凭据引用与配置版本。先解析出口引用，再展开其授权网卡 |
| [网络计划](../../../desktop/internal/services/network_plan.go)、[网卡编译](../../../desktop/internal/networkplan/plan.go) | 同一份快照做预检、绑定和启动，当前要求本地聚合池非空 | 增加 RemoteExits 和独立绑定清单。远端专用卡可以只授权给远端，不能因为参与远端而自动加入本地池或成为新的本地出口 |
| [规则校验](../../../desktop/internal/routing/routing.go)、[可选出口](../../../desktop/internal/routing/outbounds.go)、[规则编译](../../../desktop/internal/routing/compiler.go) | 校验和清单依赖可用出口，规则文件与主配置分开 | 统一从已解析的出口表取值。检查默认、手工、订阅、导入和热更新，拒绝未知标识 |
| [启动](../../../desktop/internal/services/engine_start.go)、[Core 客户端](../../../desktop/internal/engineclient/client.go)、[Core 类型](../../../engine/internal/api/v1/types.go) | 先读 `engine.hello`，按模式传通道并核对结果 | 增加按能力协商的远端启动参数、回环端点和路径快照。旧 Core 在切换系统路由前给出升级提示 |
| [TUN 启动](../../../desktop/internal/services/tun_launch.go)、[配置生成](../../../desktop/internal/services/tun_config.go) | 按标签生成各个 SOCKS 出站，主配置与 IPv4 回退配置受摘要保护 | 为远端生成独立的认证出站与逐规则协议保护。两份配置的出口和拒绝行为保持一致 |
| [代理配置](../../../engine/internal/proxy/config.go)、[代理服务](../../../engine/internal/proxy/server.go)、[SOCKS](../../../engine/internal/proxy/socks.go) | Channel 用 AdapterNames 建调度器，`connect` 返回一个 Adapter，现有 SOCKS 还支持 UDP 和限速标记 | 保留原有通道，另外注册远端专用监听器和 TCP 处理器，直接进入逻辑流管理器 |
| [连接统计](../../../engine/internal/proxy/registry.go)、[本地策略](../../../engine/internal/proxy/local_policy.go) | Attach 与计数依赖单网卡 | 增加逻辑流归属及独立路径统计。路径配额由发送器和接收方的下行授权共同执行 |
| [运行时绑定](../../../desktop/internal/services/runtime_bindings.go)、[Core 生命周期](../../../engine/internal/control/controller.go) | 地址变化的恢复路径可以执行 stop/start，Start 持锁管理本地监听器 | 先尝试只撤销受影响的路径。网络握手放在锁外，超时任务按代次丢弃 |

## 2. 规则模型和配置契约

新增 `RemoteNode` 存服务器身份，`RemoteExit` 存路径许可，规则仍写一个 `outbound`。节点改名或切换地址不改变出口标识。节点身份、端口、证书或允许使用的网卡有变化时产生新计划。禁止以网卡名称、当前接口序号或服务器显示名充当持久标识。

下面是建议的 Profile 片段。网卡标识是示意值，实装时使用 [现有稳定身份](../../../desktop/internal/config/adapter_identity.go)。应用例子假定默认走本地，某个进程和某个网段分别使用两种远端策略。

~~~json
{
  "remote_nodes": [
    {
      "id": "node_a",
      "name": "我的服务器",
      "endpoint": "203.0.113.18:7443",
      "server_name": "relay.example.org",
      "credential_ref": "device_a",
      "trust_ref": "authority_a"
    }
  ],
  "remote_exits": [
    {
      "id": "remote_a2",
      "node_id": "node_a",
      "name": "节点 A · 双线",
      "mode": "bond",
      "adapter_ids": ["eth_id", "wifi_id"],
      "min_ready": 1,
      "on_unavailable": "block",
      "udp": "reject"
    },
    {
      "id": "remote_aw",
      "node_id": "node_a",
      "name": "节点 A · 仅 Wi-Fi",
      "mode": "pinned",
      "adapter_ids": ["wifi_id"],
      "min_ready": 1,
      "on_unavailable": "block",
      "udp": "reject"
    }
  ],
  "default_outbound": "aggregation",
  "routing_rules": [
    {"match_type": "process", "value": "obs64.exe", "outbound": "remote_a2"},
    {"match_type": "ip", "value": "192.0.2.0/24", "outbound": "remote_aw"}
  ]
}
~~~

示例使用文档保留地址，不能直接联机。实验请换成受控的真实地址。服务端默认拒绝这些保留网段。

- **验证。** `pinned` 恰好一张卡，`bond` 至少两张且去重。`min_ready` 是接纳新流的最少在线路径数，范围为 1 到成员数。旧流允许在剩余授权路径上保活。若以后需要“必须双线才允许传输”，另设严格选项。首版每出口最多 4 张卡。权限撤销或 ID 被删除属于配置错误，临时掉线属于运行状态。
- **编译。** 新增 `ExitCatalog`，由已验证的网络快照、节点和规则构成。将本地成员、可选本地卡、仅远端授权卡分成三个集合。解析所有启用的引用，按稳定 ID 取绑定。只向 Core 传当前需要的出口。禁止用“字符串有 remote_ 前缀”代替查表。引用循环、未知凭据、重复标签或双重身份均阻止应用。
- **隔离。** 会话键至少含设备、节点、出口 ID、配置代次和授权路径集合。即便 `remote_a2` 只剩 Wi-Fi，也不能与 `remote_aw` 共用会话。控制帧、保活、补发和下行都服从同一集合。服务器只知道路径代号和许可，不需要网卡 MAC、进程名或完整规则。
- **存量兼容。** 空列表保持旧行为，不探测公网。首轮保留至少一张本地聚合成员，因为 Compile、TUN 生成、应用标记和预检都会用 `aggregation`。正式开放纯远端配置前，将它们改为依实际引用按需创建，并独立确定 DNS 和自身进程的物理出口。不能悄悄把远端专用卡加入本地池。
- **后续按网卡继承。** 对显式选择[网卡绑定表](multi-server.md)的规则，将“挑卡并拨号”拆成 `SelectAdapter → ResolveEgress → Dial`。命中远端绑定后锁定对应 pinned 会话，禁止二次选卡、并行尝试直连或退回其他网卡。原有本地聚合继续用原先的调度器。

## 3. sing-box 的最小改动

沿用 [仓库随附版本](../../../bin/README.md) 和现有 Wintun。让 sing-box 只看到回环端口。下面是生成结果的最小切片，省略原有 DNS、自身绕行、订阅和 TUN。实际出口端口由 Core 绑定 `127.0.0.1:0` 后返回。示例中的凭据为占位值。

~~~json
{
  "outbounds": [
    {"type": "socks", "tag": "aggregation", "server": "127.0.0.1", "server_port": 31000, "version": "5"},
    {"type": "socks", "tag": "remote_a2", "server": "127.0.0.1", "server_port": 31001, "version": "5", "network": "tcp", "username": "session-a2", "password": "example-only-a2"},
    {"type": "socks", "tag": "remote_aw", "server": "127.0.0.1", "server_port": 31002, "version": "5", "network": "tcp", "username": "session-aw", "password": "example-only-aw"}
  ],
  "route": {
    "find_process": true,
    "rules": [
      {"process_name": ["obs64.exe"], "network": "tcp", "action": "route", "outbound": "remote_a2"},
      {"process_name": ["obs64.exe"], "action": "reject"},
      {"ip_cidr": ["192.0.2.0/24"], "network": "tcp", "action": "route", "outbound": "remote_aw"},
      {"ip_cidr": ["192.0.2.0/24"], "action": "reject"}
    ],
    "final": "aggregation"
  }
}
~~~

**关键在规则顺序。** 按 [sing-box 规则动作](https://sing-box.sagernet.org/en/docs/configuration/route/rule_action/)，在原规则所处位置发出“匹配且为 TCP 则路由，余下同一匹配则拒绝”这一对动作。仅给出站写 `network=tcp` 无法说明未命中 TCP 的包应该去哪。默认远端应把相同逻辑放在所有显式规则之后，以无条件拒绝收尾。用户选择允许 UDP 本地处理时，则生成更具体且可见的例外，显示本地出口 IP 可能暴露。浏览器未必会在 UDP 被拒后改用 TCP。

1. 保留现有 sniff、自身绕行、DNS 劫持与解析的优先级，检查兼容代理绕行、显式高优先级 IP、订阅和手工规则的交集。真实配置在主配置层引用 `rule_set`，不要在受监视的子文件里嵌套其他规则集。编译器从结构化匹配条件生成动作对，保持订阅例外和优先级一致。两条动作引用同一个集合。
2. [应用规则逻辑](../../../desktop/internal/services/local_apps.go)目前只对 aggregation 叠加应用分类，OnlyApps 会改写默认出口。远端显式规则保留既有排序。首版拒绝同时配置 OnlyApps 与远端默认。远端规则命中有限速的应用时，由编译器额外生成带应用身份的专属出站，在同一认证入口校验并绑定预定义限速器。尚未实现前对冲突配置阻止应用，不能悄悄取消限速。
3. 在 [规则发布](../../../desktop/internal/rulepublish/) 和 `RestartRequirement` 中比较已固定的出口表、DNS 模式及规则清单版本。只改已有出口的匹配内容时沿用现有热更新条件，旧流继续用旧选择。增加监听器、修改成员或节点身份要预建新计划并切换，首版可以明确要求重启。安全性收紧立即撤销失去许可的流。落盘成功、运行时已加载、真实连接命中分开显示。
4. SOCKS 使用 [CONNECT](https://www.rfc-editor.org/rfc/rfc1928.html) 和[用户名密码协商](https://www.rfc-editor.org/rfc/rfc1929.html)。远端入口只接受方法 0x02，不允许无认证、UDP ASSOCIATE、BIND 或 HTTP 代理。每个出口每次启动独立随机短期凭据，只能在回环和受保护的临时配置内出现。这层是本机误用防护，不能抵御已控制同一用户或管理员权限的恶意程序。不得把节点私钥写入 sing-box。
5. 远端监听器复用 SOCKS 报文解析，分开做认证和拨号。解析完地址后发 `OPEN`，等 `OPEN_OK` 再向 sing-box 写成功。远端禁止目标、连接拒绝、超时分别映射可解释的回复。保留 `bufio.Reader` 已预读的负载。跳过本地 CDN 重拨、双网卡抢拨和域名隔离学习，防止一条远端流被再次分配。

## 4. 地址、DNS 与 Windows 真实分路

**分清三类地址。** 节点地址用于建隧道，应用域名用于规则，目标地址用于服务端拨号。三者不能相互替代。

- 节点首选配对得到的固定 IP 与独立 TLS 校验名。若使用域名，在 TUN 接管前通过用户确认的引导网络解析，记录候选、过期时间和地址族。后续刷新只能沿已授权的物理出口，不能依赖隧道内 DNS 或自动切换到未授权网卡。节点 IP 变化要重验身份和路由。
- 应用首版沿用现有 DNS 策略，包括系统 DNS 与托管解析的差异。参照 [本地拨号约束](../../../engine/internal/proxy/dial.go)，只允许真实目标 IP 进入远端 OPEN。域名、FakeIP 或无法还原的合成地址必须报明确错误。验证随包 sing-box 在 TCP CONNECT 上实际送出的地址类型。若某组合仍传域名，禁用该组合并在预检标明。不能把系统 DNS 模式下没能识别的域名承诺为必经远端。
- 第二阶段增加「节点解析」选项。通过控制通道提交受限解析请求，得到真实候选后在本地完成 IP 规则裁决，在服务端复验目标。缓存按节点、设备和计划分隔，禁止解析结果跨出口混用。需要先解决“规则依赖 IP，选择解析器又依赖规则”的循环，首版保持现状并标注 DNS 可能在本地发生。
- 外层 IPv4 / IPv6 由每张网卡到节点的可达性决定，内层目标族由节点出口能力决定。外层全是 IPv4 也可在节点双栈后承载 IPv6 目标。客户端本地 DNS64 合成地址不能直接交给异地节点。首版未验证的双栈场景显式拒绝，不能在 IPv4 回退配置里移除远端保护。

**Windows 绑定是第一道实验门槛。** [现有拨号器](../../../engine/internal/proxy/dial_windows.go)可借鉴接口选择逻辑。QUIC 路径需要独立的、未连接的 UDP 套接字。

1. 从一次网卡清单取稳定 ID、当前源地址、对应地址族的 ifIndex 和默认网关。剔除 HypoMux 自身 TUN，其他虚拟网卡单独警示。进入 `net.ListenConfig.Control` 按族设置 [IP_UNICAST_IF](https://learn.microsoft.com/en-us/windows/win32/winsock/ipproto-ip-socket-options) 与 [IPV6_UNICAST_IF](https://learn.microsoft.com/en-us/windows/win32/winsock/ipproto-ipv6-socket-options)，分别使用网络字节序与主机字节序，再以具体源地址和临时端口 ListenPacket。每路分配独立的 QUIC Transport。接口设置失败即关闭该路。
2. TUN 前后向节点做逐路带编号的探测。记录本地源地址、接口、实际物理接口上的出入字节、服务端观察的地址和两个方向的随机回显。确认持续数据和回包均经目标接口，不能只比较公网 IP。NAT 可能使两条线路对外同址。
3. 现有 `system-direct` 可能固定到接管前的默认接口。如果外层 UDP 被 TUN 再次捕获，两路就有可能一起被转发到同一网卡。将意外回捕视为启动错误并展示冲突进程或路由证据。测试 Windows 严格路由和第三方隧道同时存在的情况。不通过全局排除整台节点 IP、降低系统安全策略或修改默认路由来掩盖问题。若实测必须引入系统级例外，单列仅限本进程、节点、端口和接口的设计评审。
4. 每条路径带绑定代次。IP 或索引变化立即停止该路径派发，关闭旧 socket，确认仍是同一授权设备后重新 JOIN。先实现远端独占网卡的局部更新。若网卡同时承担本地池、DNS 或自身绕行，需要给这些消费者也提供安全的局部更新，才能跳过现有整机重启流程。此项通过前，不能对共享网卡承诺拔线保活。

## 5. 生命周期和本机接口

**启动事务**按以下顺序推进。每一步都可被停止操作取消，异步回执携带 `plan_revision` 与 `runtime_generation`。

1. Agent 从 [控制协议](../../../protocol/control/README.md) 收取变更。检查设备授权、远端默认与 DNS 风险，把授权集合、节点身份、出口表、冲突和网络版本纳入 [预检](../../../desktop/internal/services/tun_preflight.go) 的确认摘要。预检不触碰目标网站。
2. 对 [Core v1 协议](../../../protocol/v1/README.md)增加 `mode_features.tun_tcp_pool` 中的 `remote_tcp_v1`、`remote_path_refresh_v1`。远端能力缺失时不下发新字段。`engine.start` 增加可选 `remote_exits` 和带稳定 ID 的 `path_bindings`，只传凭据引用。原有 `channels` 保持原义。返回的 `remote_endpoints` 按出口精确核对数量、标签、回环地址和端口唯一性。
3. Core 先创建监听器，锁外异步启动节点会话。Agent 查询 `remote.status`，节点握手、单卡探测、可接纳新流三个状态分开。明确的远端默认不可用时阻止接管。仅部分规则远端不可用时，允许用户选择继续启动且这些匹配一律拒绝，禁止直接去掉相应规则。
4. 生成两份受保护的配置并执行随包 `sing-box check`。保留 [可信配置暂存](../../../engine/internal/tun/config_stage_windows.go) 和摘要验证，确保源文件同样有受限 ACL，退出删除。`tun.activate` 后复测每条远端路径和原有本地出口。[连接性探测](../../../desktop/internal/services/tun_connectivity.go) 不能再用 aggregation 一项代表全部通过。
5. `remote.refreshPaths` 只更新同一计划内同一设备的地址和索引，不能用它增加授权。断线时暂停或拒绝远端流，其他出口照常工作。停止时进入 draining，拒绝新 OPEN，通知服务端，按现有清理期限取消未完成的任务，释放 TUN、监听器与所有 QUIC socket。清理失败保留 `cleanup_pending`，不允许两个代次同时接管。
6. `state.view` 和增量等待接口传递脱敏节点快照。同步更新 [Agent 清单](../../../protocol/control/manifest.json)、[Core 清单](../../../protocol/v1/manifest.json)、对应客户端类型及 fixtures。CLI 写操作遵循已有确认模型，MCP 只读状态，不提供私钥、配对码或任意目标拨号入口。

## 6. 桌面交互和统计

- 在[偏好设置](../../../desktop/frontend/src/pages/preferences/usePreferences.ts)增加「服务器」入口，先导入节点，再选授权网卡，最后测试并创建出口。测试页分列每条线路的时延、丢包、上行、下行和费用，测速主动触发且预先展示流量上限。
- [分流页](../../../desktop/frontend/src/pages/RoutingPage.tsx)和[规则集](../../../desktop/frontend/src/components/RuleSetsPanel.tsx)共用一个后端提供的出口选择器。移除依赖 `startsWith("nic_")` 推断全部出口类型的逻辑。预览“命中了哪条规则、经哪个节点、允许哪些卡、无可用路径时如何处理”。[应用面板](../../../desktop/frontend/src/components/aggregation/ApplicationRouting.tsx)展示限速和 OnlyApps 冲突。
- [连接页](../../../desktop/frontend/src/pages/ConnectionsPage.tsx)每条应用流只展示一次。展开后再看每条路径的首达有效字节、重发、RTT、排队和断线原因。通过 [contracts.ts](../../../desktop/frontend/src/platform/contracts.ts) 和 [services.ts](../../../desktop/frontend/src/platform/services.ts) 接入，前端不自己推导路由选择。
- `AttachRemote` 将连接关联到 flow 与 exit。应用速率按实际顺序交付的字节计算。路径有效量按首次填入且最终交付的区间归属，密文 UDP 负载按 socket 单独统计，包含协议开销与重传。网卡总量保留系统口径，三者不能相加。旧快照字段维持原单位，新增速率字段明确写 `bytes_per_second`，界面转换成 Mbps 时乘 8 再除以一百万。
- 计费卡的授权、限额和告警独立于本地 [按需聚合](../../../engine/internal/proxy/on_demand.go)。单流已能吃满一条线路，不能再要求有多条下载连接才放行。超过限额时暂停该卡新派发、告知服务器停止回传并撤销路径。考虑在途数据和头部开销提前留余量，界面显示估算值，硬性禁用通过不建立该路径实现。

# 五 · 多服务器与网卡绑定

[方案首页](README.md) · [Windows 接入](integration.md) · [传输协议](transport.md) · [节点部署](server.md) · [验收计划](validation.md)

**每张网卡都可以有自己的服务器。** 用户在网卡详情里给有线选节点 A，给 Wi-Fi 选节点 B。两种出口可以同时使用。应用可以固定走某一行，也可以让 HypoMux 为每条新连接选一行。需要单连接叠加的应用，另选多条线路汇合到同一节点的出口。

## 1. 在网卡上直接选择服务器

在[首页网卡卡片](../../../desktop/frontend/src/components/home/NetworkAdapterItem.tsx)的展开区域增加「经由服务器」设置。多台服务器只需分别配对一次。列表展示节点名、该卡到节点的实际状态、当前上下行和限额。新建绑定后先预览影响范围，用户应用时再切换计划。

| 网卡 | 经由服务器 | 断开时 | 当前用途 |
|---|---|---|---|
| 有线 | 节点 A | 固定线路的请求报错 | 下载器、自动分配 |
| Wi-Fi | 节点 B | 固定线路的请求报错 | 办公应用、自动分配 |
| 手机热点 | 不参与 | 不探测 | 用户授权前保持空闲 |

网卡选择器提供「不参与」「本地出口」「指定服务器」三个选项。固定到服务器的线路不能在节点离线时自动变成本地出口。保留已有本地使用权限与计费授权的限制，配对服务器不会自动批准使用手机流量。

**用户可以选择三种应用方式。**

| 规则动作 | 谁做决定 | 更换 Wi-Fi 所绑定的服务器后 |
|---|---|---|
| 跟随 Wi-Fi 设置 | 固定 Wi-Fi，查这张卡当前的绑定 | 预览确认后，新连接跟随新服务器 |
| 按网卡绑定自动分配 | 从获准且在线的行中为每条新连接选一行 | 选到 Wi-Fi 的新连接跟随新服务器 |
| 固定 Wi-Fi → 节点 B | 同时锁定网卡和服务器 | 仍然指定 B。若 B 的授权被撤销则阻止使用 |

首版可将「经由服务器」放在一个名为“日常”的方案里，今后允许切换家庭、出差等多份设置。绑定按稳定网卡 ID 保存，单独显示本次实际连接的网络。Wi-Fi 换接入点、计费属性变化或网卡身份无法确认时，按当前授权重新检查，不能按同名网卡继承。

## 2. 同时使用多台服务器的三种拓扑

### 多条连接，分别走不同服务器

~~~text
应用连接 1 ── 有线   ── 节点 A ── 目标 X
应用连接 2 ── Wi-Fi  ── 节点 B ── 目标 Y
应用连接 3 ── 有线   ── 节点 A ── 目标 Y
~~~

两台服务器互不依赖，甚至可以由不同管理员维护。适合按应用分工、同时使用多个下载任务和分摊节点流量。目标 Y 可能看到两个来源 IP。对登录、支付、游戏会话等要求出口稳定的业务，优先选择固定组合。多条连接加起来可以利用两台服务器，各自的一条流仍只经过对应的那台服务器。

### 一条连接，两张网卡汇合到同一服务器

~~~text
                ┌─ 有线  ─┐
应用连接 4 ────┤         ├─ 节点 A ── 一条目标 TCP
                └─ Wi-Fi ─┘
~~~

例如把推流程序显式指定到「节点 A · 双线」。这要求用户单独允许 Wi-Fi 访问节点 A。如果用户把 Wi-Fi 的授权限定为“只准访问 B”，编辑器必须指出冲突，不能为了提高速度自动解除限制。允许的例外应在两张网卡详情中可见。

### 一条连接，各自经过指定服务器，再汇合

~~~text
                ┌─ 有线  ──────────────────┐
应用连接 5 ────┤                           ├─ 节点 A ── 一条目标 TCP
                └─ Wi-Fi ── 节点 B ────────┘
                              仅转送到 A
~~~

这是可选的高级实验。A 持有流状态并且只拨一次目标，B 提供另一条到 A 的路径。回传也可以由 A 分成直达和经 B 两路。若 B 故障，A 仍可在有线补发。若 A 故障，B 无法直接接续 A 的目标连接。[TCP 连接的定义](https://datatracker.ietf.org/doc/html/rfc9293#section-3.4.1)解释了为什么切换出口 IP 或复制规则无法让独立服务器接手已建立的 TCP。

该拓扑只有在 Wi-Fi 经 B 到 A 确有更好路径、额外容量或容灾价值时才值得启用。A 的出口仍是上限，B 的带宽不能直接加到 A 的标称出口上。先比较「Wi-Fi 直达 A」和「Wi-Fi 经 B 到 A」的交付速率、停顿和费用。

## 3. 配置模型和解析顺序

先支持“每张卡各选一台服务器”。沿用 [RemoteNode 和 RemoteExit](integration.md) 两类对象。网卡页选择节点后由 Agent 建立或复用单卡 pinned 出口。新增 `adapter_maps` 存已批准的对应关系，`mapped_exits` 表达查表范围。固定组合仍直接引用 `remote_*`。示例假设 A、B 均已配对且拥有相互独立的凭据。

~~~json
{
  "remote_exits": [
    {"id": "remote_ea", "node_id": "node_a", "name": "有线经 A", "mode": "pinned", "adapter_ids": ["eth_id"], "min_ready": 1, "on_unavailable": "block", "udp": "reject"},
    {"id": "remote_wb", "node_id": "node_b", "name": "无线经 B", "mode": "pinned", "adapter_ids": ["wifi_id"], "min_ready": 1, "on_unavailable": "block", "udp": "reject"}
  ],
  "adapter_maps": [
    {
      "id": "daily",
      "bindings": [
        {"adapter_id": "eth_id", "exit_id": "remote_ea"},
        {"adapter_id": "wifi_id", "exit_id": "remote_wb"}
      ]
    }
  ],
  "mapped_exits": [
    {"id": "mapped_daily", "map_id": "daily", "pick": "per_flow", "adapter_ids": ["eth_id", "wifi_id"]},
    {"id": "mapped_wifi", "map_id": "daily", "pick": "fixed", "adapter_ids": ["wifi_id"]}
  ],
  "routing_rules": [
    {"match_type": "process", "value": "download.exe", "outbound": "remote_ea"},
    {"match_type": "process", "value": "office.exe", "outbound": "mapped_wifi"},
    {"match_type": "domain", "value": "assets.example.org", "outbound": "mapped_daily"}
  ]
}
~~~

示例是扩展字段的独立切片。网卡没有出现在表中表示不参与，显式选择本地时存该卡自身的 `nic_<稳定 ID>`。不能存系统默认直连、网卡组、双线出口或另一个映射。这样可以在编译时识别交叉绑卡和递归引用。

1. **先匹配规则。** 保持现有优先级和拒绝语义。直接指定本地、远端或双线的规则按既定出口执行。只有选择“跟随网卡”或“按网卡绑定自动分配”的规则才查表。可批量把旧的 `nic_` 规则转换为“跟随”，先列出差异。原有 `aggregation`、网卡组、显式本地与未接管流量不随添加服务器而改变。
2. **再限制网卡。** 候选来自该出口允许的网卡、映射表成员、设备授权、当前可用地址族、线路预算和节点策略的交集。每张卡在一张表里只允许一行。要求绑定行的网卡与引用的 pinned 出口完全相同。任一静态引用无效则拒绝发布新计划，不覆盖正在工作的旧计划。
3. **再选择连接路径。** `fixed` 必须恰好一张卡。`per_flow` 先排除离线或不合规的组合，再使用现有权重和经该节点测得的有效速率选一行。若要保证始终经服务器，表中禁止本地行。没有候选则拒绝。自动分配只在 OPEN 前进行。
4. **锁定结果。** 每条连接保留规则、配置版本、网卡 ID、节点 ID、出口 ID 和会话 ID。只允许向被选中的节点发送目标 OPEN。回执不明时只在原会话查同一流号，不能到另一台再试。普通配置改动只影响新流，撤销授权则立即关闭已失去许可的流。旧绑定如还在排空，界面须同时显示新旧状态。
5. **明示边界。** “默认经 B”允许另有明确批准的出口，“只准经 B”还会拒绝该网卡参与其他 HypoMux 数据出口。严格限制与原有本地池、系统直连、DNS、自身进程绕行或其他规则冲突时先报告，无法验证的组合不允许开启严格模式。该限制作用于 HypoMux 管理的业务连接，不保证系统所有进程或独立 DNS 均被接管。

## 4. 开源项目核对

**问题是同时配置“本地网卡一 → 服务器 A”和“本地网卡二 → 服务器 B”，并让两路都能承载业务。** 查阅范围为下列版本的文档、配置及关键源码。表中“可组合”表示公开能力可以组合出该路径，没有对这些产品执行真实双网卡联测。没有查到某项能力，仅说明这些版本的材料未给出证据。

| 项目 | 对网卡与服务器的支持 | 证据和适合借鉴之处 |
|---|---|---|
| **Mihomo** | **可组合，最贴近独立绑定** | [节点通用字段](https://wiki.metacubex.one/config/proxies/#interface-name)允许给每个节点分别指定 `interface-name`。[进程规则](https://wiki.metacubex.one/config/rules/)可选择节点，[负载均衡组](https://wiki.metacubex.one/config/proxy-groups/load-balance/)可按请求轮询或保持会话亲和性。节点与接口组合可以多行共存 |
| **sing-box 1.14.10** | **可组合，仓库已有** | [SOCKS 出站](https://sing-box.sagernet.org/en/docs/configuration/outbound/socks/)接受[独立拨号字段](https://sing-box.sagernet.org/en/docs/configuration/shared/dial/#bind_interface)。两个真正连接远端代理的出站可以分别填 `bind_interface`，再用路由规则选择标签。适合作为单卡远端对照 |
| **pfSense CE + OpenVPN** | **可组合，网关方案** | [多 WAN 客户端](https://docs.netgate.com/pfsense/en/latest/vpn/openvpn/multi-wan.html#openvpn-clients-and-multi-wan)可以指定发起连接的 WAN。[为各隧道分配接口](https://docs.netgate.com/pfsense/en/latest/vpn/openvpn/assign.html)后再做策略路由。尤其值得注意，官方提醒可能还要核对到服务器的静态路由 |
| **OpenMPTCProuter** | 多 VPS、主备与 WAN 选择分别有证据 | [向导](https://github.com/Ysurac/openmptcprouter-feeds/blob/efe2a59dc2091576be2fd4fda2730950bd7c159e/luci-app-openmptcprouter/docs/wizard-guide.md#L40-L46)要求多台服务器时指定一台主服务器，[Tracker 说明](https://github.com/Ysurac/openmptcprouter-feeds/blob/efe2a59dc2091576be2fd4fda2730950bd7c159e/doc/USER-MANUAL.md#L1065-L1067)支持备用节点。[OMR-Bypass](https://github.com/Ysurac/openmptcprouter-feeds/blob/efe2a59dc2091576be2fd4fda2730950bd7c159e/luci-app-omr-bypass/docs/bypass-guide.md#L55-L74)有有序 WAN 列表。所查页面没有展示两个 WAN 各绑一台独立 VPS 同时转发 |
| **MQVPN v0.25.0** | 多条本地路径指向一个配置的服务器 | [客户端样例](https://github.com/mqvpn/mqvpn/blob/v0.25.0/website/guide/configuration.md#L53-L80)在一处写 Server Address，在 Multipath 下重复配置 Path。参考它的多路径会话，未见每个 Path 独立指定不同服务器 |
| **LinkFuse v0.9.1** | Windows 多线路汇合到已配对的服务器 | [配对、分流和聚合](https://github.com/Zettoch/linkfuse/blob/v0.9.1/docs/guide.md#L182-L232)围绕一个服务器身份展开。换成其他服务器需要重新确认。可借鉴身份保护与按应用启用的界面 |
| **MLVPN** | 每条隧道可以分别写本地地址和远端地址 | [配置解析](https://github.com/zehome/MLVPN/blob/b934d4953d480cbbd43128d01150b829fa8839df/src/config.c#L289-L324)按节读取 bindhost 与 remotehost。[样例](https://github.com/zehome/MLVPN/blob/b934d4953d480cbbd43128d01150b829fa8839df/doc/examples/mlvpn.conf.in#L97-L112)使用同一远端的不同端口。源 IP、物理网卡和独立服务器是三个不同概念 |
| **Aggligator** | 客户端和服务端各有多张网卡，构成接口组合 | [官方实验](https://github.com/remoc-rs/aggligator/blob/d2d4261e10b57f323b3e48efa4120b00a1a1c41f/README.md#L93-L106)以客户端 4 个接口和同一服务端 2 个接口建立 8 条链路。适合参考如何显示路径矩阵 |
| **Rally-go** | 多台 VPS 按连接分担任务 | [项目说明](https://github.com/ZMenggg/Rally-go/blob/d58bf47b31035f6ce48647c9812d7ac5bfdc4bf7/README.md#L171-L181)明确单条连接只走一台 VPS。可以参考多节点的流量分配，未见每台 VPS 固定物理网卡的配置证据 |

**源码核对。** Mihomo v1.19.18 的 [SOCKS5 节点](https://github.com/MetaCubeX/mihomo/blob/v1.19.18/adapter/outbound/socks5.go#L187-L210)保存接口选项，[出站基类](https://github.com/MetaCubeX/mihomo/blob/v1.19.18/adapter/outbound/base.go#L115-L122)把它交给拨号器，[Windows 实现](https://github.com/MetaCubeX/mihomo/blob/v1.19.18/component/dialer/bind_windows.go#L15-L55)设置 IPv4 和 IPv6 出接口。sing-box 的 [SOCKS 构造函数](https://github.com/SagerNet/sing-box/blob/v1.14.10/protocol/socks/outbound.go#L49-L57)为出站创建独立拨号器，[接口绑定代码](https://github.com/SagerNet/sing-box/blob/v1.14.10/common/dialer/default.go#L83-L95)明确包含 Windows。

**对 HypoMux 的直接影响。** 把“网卡 + 服务器”作为规则可引用的完整组合，先提供固定组合，再提供查表跟随和按连接分配。以上证据足以支持这个方向。就本次核对的项目而言，尚未找到可以直接证明两台独立出口各自和网站建立连接、仍让网站只接收一条普通 TCP 的实现。单连接沿用一个最终出口持有目标 socket 的设计。

## 5. 用随包 sing-box 检查配置边界

以下为独立的配置检查样例，只表示 sing-box 直接连接远端代理时的关系。地址属于文档保留网段，省略入站。不要把示意 SOCKS 端口作为公网开放服务。自研节点使用双向认证的 QUIC，不接收 SOCKS。

~~~json
{
  "outbounds": [
    {"type": "socks", "tag": "wired_a", "server": "192.0.2.10", "server_port": 1080, "version": "5", "network": "tcp", "bind_interface": "Ethernet"},
    {"type": "socks", "tag": "wifi_b", "server": "198.51.100.20", "server_port": 1080, "version": "5", "network": "tcp", "bind_interface": "Wi-Fi"}
  ],
  "route": {
    "find_process": true,
    "rules": [
      {"process_name": ["download.exe"], "network": "tcp", "action": "route", "outbound": "wired_a"},
      {"process_name": ["office.exe"], "network": "tcp", "action": "route", "outbound": "wifi_b"},
      {"action": "reject"}
    ],
    "final": "wired_a"
  }
}
~~~

2026-12-26，本机随包 sing-box 1.14.10 对该样例执行 `check -c stdin` 返回 0。负对照将接口字段改成未知字段，检查返回 1 并指出错误。验证仅覆盖配置解码和检查，未发起服务器连接，未证实操作系统实际走哪张卡。

### 两种实现路径的分界

- **远端是已有代理。** sing-box 自己连向远端时，网卡参数写在相应远端出站上。理论上可先做一项独立的“使用已有代理”功能，需另外评估凭据保护、节点协议及系统路由，不纳入此次原型。
- **远端是 HypoMux Server。** [现有出站生成器](../../../desktop/internal/services/tun_config.go)指向 `127.0.0.1`。给这段回环连接填写物理网卡无法决定后续 QUIC 的出口。实际绑定必须由 Core 在连向 A、B 的 UDP socket 上执行。固定组合不需要 A、B 两台机器互相通信。

## 6. 工程切分与验收

| 顺序 | 实现 | 验收 |
|---|---|---|
| M1 固定组合 | 在单卡远端能力上创建两个 pinned 出口和独立的节点会话，分别配置进程规则。配对、撤销、统计都按节点隔离 | 两个应用并发。A 只收到有线对应的请求，B 只收到 Wi-Fi 对应的请求。两端使用不同凭据，关闭 A 不影响 B |
| M2 网卡绑定表 | 在 [Profile](../../../desktop/internal/config/profile.go) 中新增映射表及引用，编译时把 fixed 解析成已知出口。per_flow 使用独立认证入口，Core 在 [dialSelection](../../../engine/internal/proxy/startup.go) 同类的选卡阶段确定组合，避开 [dialUpstream](../../../engine/internal/proxy/dial.go) 的并行抢拨和二次选卡 | 改绑后预览规则变化。固定组合保持不变，跟随规则的新流改变，旧流正常排空。缺卡、缺节点和未授权直连都要可测试 |
| M3 同卡主备 | 每行可扩展为有序列表，例如 Wi-Fi 优先 B、备用 C。只列出获准使用同一张卡的节点。健康按“网卡、节点、方向”分别记录 | B 离线时，后续新流才选 C。未批准备用则阻断。A 在线不能掩盖 Wi-Fi 到 B 的故障，所有探测也遵守网卡绑定 |
| M4 单流经多台服务器 | 仅实验。A 为最终出口，B 只准向预配的 A 转送。评估[标准 UDP 代理的 MTU 限制](https://www.rfc-editor.org/rfc/rfc9298.html#section-6.1)和下行预算。保持客户端到 A 的端到端认证，路径标识包含中继身份，禁止形成环或任意多跳 | 检查单一目标连接、经过 B 的实际贡献、回程、额外费用和 B 故障恢复。若未优于两卡直达 A，停止推广该拓扑 |

M1 随显式远端规则联调。M2–M4 单独评估，不改变单节点原型的工期。为 `mapped_exits` 新增 Core 能力协商，老版本遇到无法识别的绑定时阻止启用。预检、规则编译、热更新和连接详情使用同一份解析结果，避免界面显示 B 而实际拨向 A。

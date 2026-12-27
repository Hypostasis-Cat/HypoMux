# HypoMux 单连接多路径传输与自托管服务端

## 当前开发版

**3.0.0-beta.6** 支持全局默认云端出口、五种聚合模式、线路故障接手、按连接选择网关和离线清空候选列表。查看[配置步骤](deploy.md#连接策略)、[双线公网长流与进程故障实测](gateway-v3-beta6.md)和[回环故障验收记录](gateway-v3-r5.md)。在同一网关内可保留连接切换网卡。网关失效时，新连接和应用重连可使用已选候选。

**同一条 TCP 连接可以使用多张网卡。** Windows 上由 sing-box 匹配分流规则，HypoMux Core 把一条连接的数据分到多条线路，自建 Linux 网关按顺序重组并转发。下载方向由服务器选择路径。原有本地聚合仍可独立工作。

在「网络运行 → 云端网关」按[部署指南](deploy.md)初始化服务器、导入连接资料并批准本机。验证连接后配置网卡及传输协议，再为[手动进程、域名或 IP 规则](tun-acceptance.md)选择这个出口。向导最多管理 16 台服务器。每台单独设置一至四张网卡。不同规则可使用不同服务器，一条连接始终使用同一服务器。桌面向导默认选择双栈网关，物理网卡仅需 IPv4 即可连接节点。节点具有 IPv6 出口时，应用可以访问公网 IPv6 目标。旧版授权保持原范围。没有服务器时可到「高级工具 → 性能测试 → 本机对照」验证[自适应调度](adaptive.md)。

**逐卡选择传输。** 新线路默认「自动选择」。应用 TCP 可在 TCP + TLS 1.3 与 QUIC 之间切换，应用 UDP 走独立的 QUIC 数据报关联，版本 3 的上下行均可在同一关联内分配到多条线路。版本 2 只用一条线路。实时线路面板显示最近 30 秒的逐卡速率、延迟和连接状态。也可保留「按应用协议」，或逐卡指定仅 TCP、仅 QUIC。仅 TCP 的网卡不参与 UDP 转发。实际收益需在自己的线路和目标上测量。参见 [r4 大流量双向实测与限制](gateway-v3-r4.md)和 [r3 短样本对照](gateway-v3-r3.md)。

## 早期 QUIC 原型的实测

2026-12-26 · 代码基线 `79d52ee` · [双网卡直连实测](home-results.md)、[受控回环实测](lab-results.md)、[原型操作与复测](lab.md)和[帧格式](../../../protocol/multipath/v1/README.md)

首个测试节点的 5 轮实网对照中，双路上传中位数 71.05 Mbps，5 轮都快于当轮较快单路。双路下载中位数 1.835 Mbps，5 轮都慢于当轮较快单路。回环另测了重排、补发、限额、节点隔离与恢复。上述数据只覆盖当时的实验程序，没有测量新版 TCP + TLS 传输。

[加密跨网短测](direct-results.md)补充了逐路配速和共享限额两组对照。给两张网卡独立的 1.024 Mbps 预算时，双路下载是当轮较快单路的 1.98 倍（3 轮中位数）。改为共享 5.12 Mbps 后，单路和双路都达到约 5.15 Mbps（1 轮）。另一次中断有线测试路径 1.9 秒，原 TCP 连接完成双向传输。

下文保留设计草案 02 中的产品提案。多服务器和全局分流的实际能力请以[部署指南](deploy.md)为准。

## 01　用户看到什么

在「出口」里把两个决定分开。**从电脑到哪里出去**可以选本地或一台已配对的服务器。**电脑到出口用哪几条线路**可以选指定网卡或一组允许的网卡。把常用组合保存为有名字的出口，供进程、域名、IP、规则集和默认规则引用。

| 用户意图 | 选择 | 一条连接的实际行为 |
|---|---|---|
| 浏览器照常上网 | 本地 · 直连 | 延用现有 direct 行为 |
| 多任务下载沿用旧模式 | 本地 · 聚合 | 调度器为每条新连接选一次网卡，不产生服务器费用 |
| 局域网软件固定有线 | 本地 · 有线 | 保留原有网卡出口 |
| 推流软件合并上下行 | 节点 A · 有线 + Wi-Fi | 同一条 TCP 流按字节区间拆分，目标只看到节点 A |
| 有线和 Wi-Fi 分别使用两台服务器 | 有线 → 节点 A，Wi-Fi → 节点 B | 两组业务可以并发运行，每条连接遵守自己的网卡与服务器绑定 |
| 某个站点只走 Wi-Fi 和服务器 | 节点 B · 仅 Wi-Fi | 即使有线空闲也不能借用，Wi-Fi 断开时暂停或报错 |
| 全局经服务器，内网例外 | 默认节点 A · 双线，内网规则在前 | 内网按明确的本地规则处理，余下 TCP 走节点，未支持的协议按策略拦截 |

**允许同时添加多台服务器，分别绑定不同网卡。** 首版在规则中固定一个“网卡 + 节点”组合。第二阶段支持跟随网卡当前设置，以及每条新连接先选卡再查表。用户可以先预览换绑会影响哪些规则。既有本地模式保持原行为。详见[多服务器与网卡绑定](multi-server.md)，其中还对照了九个开源项目及方案。

连接详情应能回答三个问题。当前目标看到哪个出口，过去十秒哪些线路真正交付了有效数据，还有哪张卡因为丢包、费用或排队暂时没参与。即使有两条在线路径，也可以诚实地显示「双线已就绪，当前仅有线承载」。

## 02　一条连接的完整路径

~~~text
Windows                                                  Linux
应用  ── 单条 TCP ──► sing-box TUN
                         │ 命中进程 / 域名 / IP 规则
                         ├── 本地出口 ──► 现有 Core 调度器或直连
                         │
                         └── SOCKS5 CONNECT 到 127.0.0.1
                                      │
                                HypoMux Core                hypomux-server
                                同一个 flow                 同一个 flow
                                  ├── 有线 TCP + TLS ◄══► ┐
                                  └── Wi-Fi QUIC ◄══════► ┴── 顺序读写 ◄──► 目标 TCP
                                                               一次拨号
~~~

举例，推流软件写入连续 96 KiB。有线快，分配前 32 KiB 和最后 32 KiB，Wi-Fi 分配中间 32 KiB。服务端可以先写第一段，缓存提前到达的第三段，等第二段到齐再写余下部分。若 Wi-Fi 在中途断线，只需从仍然获准的有线补齐缺口。下载时由服务器做同样的选择，不能照抄上传权重。

应用使用一条连接，目标收到一条来自服务器的普通 TCP 连接。两段 TCP 在代理处分别终止，中段由我们保证字节顺序。无需网站支持 MPTCP，无需下载器开多线程或 HTTP Range。HTTPS 仍由应用和网站完成 TLS 握手，服务端能看到目标地址、流量特征和原本未加密的内容。源地址会变成节点出口，可能影响地区、登录风控和 CDN 命中。首次启用时应明确告知。

## 03　哪些经验可以借鉴

| 参考 | 采纳的思路 | 具体落点 |
|---|---|---|
| [OpenMPTCProuter 向导](https://github.com/Ysurac/openmptcprouter-feeds/blob/efe2a59dc2091576be2fd4fda2730950bd7c159e/luci-app-openmptcprouter/docs/wizard-guide.md#L115-L134)与 [OMR-Tracker](https://github.com/Ysurac/openmptcprouter-feeds/blob/efe2a59dc2091576be2fd4fda2730950bd7c159e/luci-app-omr-tracker/docs/tracker-guide.md) | 网关和公网汇合点配合，多层探测分开判断 | 网关职责移入 Windows。分别记录物理线路、该线路到节点、节点到目标三段健康度 |
| [MQVPN 的 TCP Boost](https://docs.mqvpn.org/guide/hybrid-mode)与[测试说明](https://docs.mqvpn.org/benchmarks/) | 把应用 TCP 变为可靠流，单独验证一条连接 | 从现有 SOCKS 入口取字节。只在远端拨号成功后返回 SOCKS 成功，验证目标端连接数 |
| [LinkFuse 的调度](https://github.com/Zettoch/linkfuse/blob/v0.9.1/crates/linkfuse-wire/src/multipath/scheduler.rs#L1-L23)与[重排](https://github.com/Zettoch/linkfuse/blob/v0.9.1/crates/linkfuse-wire/src/multipath/reorder.rs#L1-L18) | 双向选路，考虑费用和实时性 | 引入方向独立的带宽估计。TCP 缺口必须补齐，不能沿用实时报文跳过迟到包的策略 |
| [Aggligator](https://docs.rs/aggligator/latest/aggligator/) 与 [Speedify](https://support.speedify.com/article/273-how-speedify-works) | 逻辑连接与路径寿命分离，速度与冗余分开表达 | 流可以比其中一条路径活得更久，重复字节单独计费和展示 |

这些项目仅作为设计和实验方法的参考。自研部分包括会话协议、分段、重排、跨路径修复、调度、规则集成、节点服务和运维工具。保留项目已有的官方 sing-box，选择维护中的标准 QUIC/TLS 库实现基础传输。安装包无需额外安装整套网关、VPN 或其他项目的服务端。

## 04　为何这样划分

- **sing-box 的价值在入口。** 现有 [TUN 配置生成器](../../../desktop/internal/services/tun_config.go)已能把规则指向不同的回环 SOCKS5 端口。继续使用它的 [TUN](https://sing-box.sagernet.org/en/docs/configuration/inbound/tun/)、[规则](https://sing-box.sagernet.org/en/docs/configuration/route/rule/)和 [SOCKS 出站](https://sing-box.sagernet.org/en/docs/configuration/outbound/socks/)。[multiplex](https://sing-box.sagernet.org/en/docs/configuration/shared/multiplex/)解决连接复用，单开这个开关无法把一条应用流条带化到多张网卡。
- **Windows 上的协议选择。** [sing-box v1.14.10 的拨号器](https://github.com/SagerNet/sing-box/blob/v1.14.10/common/dialer/default.go#L173-L175)把 `tcp_multi_path` 交给 Go。[当前 Go 非 Linux 实现](https://github.com/golang/go/blob/go1.26.12/src/net/mptcpsock_stub.go#L5-L22)仍走普通 TCP。仅在 VPS 打开 [内核 MPTCP](https://www.mptcp.dev/) 不能让这台 Windows 客户端自动获得两个子流。
- **首选每条物理路径一条标准 QUIC 连接。** 两端均用 Go，先用 [quic-go Transport](https://quic-go.net/docs/quic/transport/) 验证接口绑定和性能。每条路径有独立拥塞控制，HypoMux 在上层决定有序字节属于哪条路径。代价是跨连接重排、双层缓冲和共享瓶颈公平性都由我们处理。把 [RFC 10069 多路径 QUIC](https://datatracker.ietf.org/doc/rfc10069/)列为同一测试台上的备选实现，选择前实测 Windows 绑卡、双向调度控制、断线恢复及维护成本。
- **转发 TCP 字节流。** 避开第二块虚拟网卡、整包隧道的内层 TCP 重传和服务端内核转发。新版可以在同一出口混用 QUIC 和 TCP + TLS。后者不依赖 UDP，丢包时仍要考虑 TCP 队头阻塞。两种传输都使用双向证书认证。

## 05　产品边界与立项判断

1. 首版覆盖 Windows TUN 模式下经过 HypoMux 的 TCP，支持节点单卡、双卡及多卡白名单。先打通 IPv4，再补齐原生双栈后才开放全局默认。未支持的 IPv6、UDP、QUIC 应用流量按显式规则处理，禁止因远端不可用而暗中改成本地直连。DNS 的实际出口单独展示。
2. 先给显式规则做远端出口。保留现有本地代理、热点和自动调度。首版不承诺热点终端的应用识别、任意 IP 包转发、服务器之间无缝迁移或服务端重启后保活。严格的远端保证只覆盖接管期间已命中规则的流量。
3. 能否提速取决于两条线路到**同一节点**的同时可用带宽、节点双向能力、目标单流限制、延迟差和 CPU。两张网卡可能共用一条宽带。最好的策略有时是只用快线，让慢线随时接替。
4. 产品验收要同时证明目标只建立一次 TCP、两个接口交付了不同字节、有效吞吐超越最佳单路。故障连续性单独评分。只满足连续性时可发布为保活实验，不能宣传为提速。

## 06　开发分册

| 阅读顺序 | 需要做出的决定 |
|---|---|
| [一 · Windows、sing-box 与规则接入](integration.md) | 现有代码改哪里，如何保证网卡、规则与当前连接一致 |
| [二 · 传输协议与双向调度](transport.md) | 一条流如何拆分、补洞、限内存、半关闭和排空 |
| [三 · Linux 服务端与自托管](server.md) | 用户怎样安装、配对、限制出口、计费、升级和撤销设备 |
| [四 · 实施顺序与验收](validation.md) | 第一批提交、依赖、实验分组、量化门槛和回滚 |
| [五 · 多服务器与网卡绑定](multi-server.md) | 各张网卡走哪台服务器、一个出口如何汇合多条路径、同类开源项目做到了哪一步 |

现阶段继续用[实验程序](lab.md)验证真实物理线路和节点瓶颈。只有在可核实的直连路径上完成独立测量，才能评估日常应用是否受益。

# HypoMux 云端网关 v3 Beta 验收记录

本文记录早期版本。新版请看 [r3 调度、桌面多服务器与双向实测](gateway-v3-r3.md)。

**有线网卡仅有 IPv4 也可以参与。** 客户端用已授权网卡的 IPv4 连接网关，网关按每次请求的目标选择 IPv4 或 IPv6。网关需要 IPv4 入口，访问公网 IPv6 还需要服务器有 IPv6 出口。双栈进程、域名或 IPv6 网段规则会请求 Windows 的 IPv6 TUN 地址，即使本机的实体网卡都只有 IPv4。此功能不支持仅有 IPv6 的网关入口。

## 启用与升级

1. 按[部署指南](deploy.md)使用同一版客户端和服务端，选择「双栈 · IPv4 + IPv6」。命令行初始化必须显式指定 `-target dual`。版本 1 的固定授权和版本 2 的 IPv4 授权不会因更新程序而改变。
2. 已有服务先停服并保留原目录，在新目录生成版本 3 资料，重新配对、批准设备，给分流规则重新选择出口。每张参与的实体网卡均须通过验证。
3. 至少两条线路可用 QUIC 才能同时分担 UDP。推荐「按应用协议」。网关的同一端口需要允许 TCP 和 UDP 入站。只允许 TCP 的网卡不会被用于 UDP。
4. 启动或重启 TUN，打开「云端网关 → 实时线路」。每秒采样，保留最近 30 秒。上传与下载仅计网关业务流量。TCP 以首次交付为准，UDP 的上传表示已交给 QUIC。看延迟时须考虑 TCP 心跳等待，空闲时不发探测流量。暂停图表不影响业务传输。

## 验证结果

| 检查 | 结果与测量范围 |
| --- | --- |
| 本机网络 | 以太网有 IPv4 默认路由，WLAN 有 IPv4 和 IPv6 默认路由。分别绑定两张网卡的 IPv4，均与阿里 DNS 握手成功 |
| 双栈公网出口 | 两条 IPv4 回环隧道连接临时网关。网关绑定 WLAN 后，访问阿里 DNS 的 IPv4 和 IPv6 目标均完成证书验证和 TLS 握手。默认出口的这两次握手命中 Mihomo 的 DoH 拒绝规则。r2 单独为 IPv6 选择 WLAN 后，普通站点的双栈 TLS 和公网 IPv6 QUIC 验证通过，见[复测记录](gateway-v3-network.md) |
| 单条 TCP 大流量 | 用两个 IPv4 回环通道访问映射至 IPv6 回环的目标，下载 4,295,000,067 字节。路径分别交付 2,194,799,872 和 2,100,200,195 字节，目标拨号一次，收发 SHA-256 一致。另测 IPv4 目标同样通过 |
| UDP 双路径 | 同一 SOCKS5 关联通过两条实际 QUIC 连接收发 8 个 1,400 字节的 IPv6 报文和 4 个 200 字节的 IPv4 报文。两路分别上传、下载各 6,000 字节，第三条仅 TCP 的线路贡献为零。每个地址族只有一个出口套接字。回显目标映射至本机，未做公网 UDP 吞吐测试 |
| 断路 | 单路中断后其他线路继续收发，恢复后以原票据重新加入。仅有一条路径的重连也通过。所有路径失效时，最后一条被移除约 8 秒后关闭关联。UDP 不提供保序或重传保证 |
| 实时数据 | TLS 回环的有效载荷、UDP 逐路收发和实时采样吻合。真实桌面子进程覆盖三种授权下的连续采样与停止清理。前端离线截图使用模拟数据 |
| Windows 集成 | 随包 sing-box 的 52 组回环分流场景通过。另测 IPv6 网段和进程、域名的双栈 TUN 配置、真实 Core 的 WLAN 地址恢复和 Windows 只读预检 |
| 自动测试 | r2 引擎通过 1,084 项、跳过 6 项。此前桌面通过 1,496 项、跳过 25 项，含子测试。前端 75 份测试共 671 项通过。以上最终回归均无失败。网关相关 10 个 Go 包的竞态检测、静态检查、前端生产构建及离线 Edge 网关验收通过 |
| 构建 | 未签名 Windows x64 测试包，附 Linux amd64、arm64 网关。r2 ZIP 中 26 个文件逐个核对 SHA-256，启动脚本只读预检通过 |

默认跳过项主要是需要真实网络条件、管理员权限、专用安装器或设备的系统测试。其中 WLAN 绑定恢复和只读预检已单独启用并通过。r2 通过临时 Linux 节点完成[双物理网卡公网单流、独立并发、限速回环和默认出口复测](gateway-v3-network.md)。应用 TCP 经 QUIC 和高负载 UDP 测得增益，默认 TLS/TCP 的两条线路未同时就绪。测试结束已撤销临时部署，未接管真实系统 TUN/WFP。

## 复测入口

- [双栈公网 TLS](../../../engine/internal/relay/dual_network_test.go) 需在 Windows 显式启用 `HYPOMUX_GATEWAY_PUBLIC_TLS=1`，使用 `multipathintegration` 构建标签。默认跟随系统路由，设置 `HYPOMUX_GATEWAY_EGRESS6_INTERFACE=WLAN` 可单独为 IPv6 选择出口。
- [大流量单连接](../../../engine/internal/relay/large_transfer_test.go) 使用相同构建标签，按名称运行 `TestDualGatewayIPv6Over4GiB`。不需要公网访问。
- [UDP 逐路计数与重入](../../../engine/internal/relay/udp_bond_test.go)、[全部中断](../../../engine/internal/relay/udp_outage_test.go)和[传输协议](../../../protocol/multipath/v1/README.md)记录会话和数据报语义。

本轮功能参考 Speedify 的[多线路分配](https://support.speedify.com/article/273-how-speedify-works)和[逐线路实时图表](https://support.speedify.com/article/241-graphs-stats)。本版 UDP 在可用线路之间轮转完整报文，跳过失效或队列满的路径，不复制报文。

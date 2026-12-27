# 三 · Linux 服务端与自托管

[方案首页](README.md) · [Windows 接入](integration.md) · [传输协议](transport.md) · [验收计划](validation.md)

## 1. 用户实际需要什么

一台可从所选网卡访问的 Linux 主机，一个允许入站的 UDP 端口，允许对目标建立 TCP 连接的出站网络，足够的带宽和流量额度。首选 Linux amd64，随后用相同的协议向量验证 arm64。默认端口拟用 UDP 7443，可修改。节点侧不要求额外的软路由、TUN、内核 MPTCP、IP 转发或 NAT 规则。

服务端只做三件事。验证设备与路径，管理会话和流，把经过授权的每条流接到一个目标 socket。客户端负责决定哪些应用走哪条规则，服务端负责决定该设备能否访问目标以及下行块走哪条已授权路径。管理命令经受保护的本地 Unix socket 操作，不开放公网管理页面、SOCKS 或任意回显服务。

## 2. 最短部署与配对流程

以下为拟交付的 CLI 契约，当前仓库尚无这些命令。安装包提供独立二进制、签名验证说明、样例配置和 systemd 单元。优先把原生服务跑通，再提供使用同一二进制的容器镜像。

~~~text
hypomux-server init --listen 0.0.0.0:7443 --name relay.example.org
hypomux-server check --config /etc/hypomux/server.json
hypomux-server device approve --request desktop.request --out desktop.profile
hypomux-server status
hypomux-server device revoke device_a
hypomux-server drain --timeout 30s
~~~

1. 管理员在服务器初始化本机信任根、服务证书与配置。打印可核验的公钥指纹和监听信息，已有配置禁止无提示覆盖。签发密钥与运行身份分离，常驻服务无权读取签发私钥。端点可以用 IP 连接，证书必须能验证配置中的名称或 IP。
2. 用户在 Windows 选择「添加服务器」，由实际握手的 Core 身份生成设备密钥和证书请求。导出的 `desktop.request` 只有公钥、请求标识和便于核对的设备标签。将文件经已有可信管理通道交给节点管理员。
3. 管理员核对请求指纹，批准设备和策略，签发客户端证书，返回 `desktop.profile`。其中包含节点地址、验证名、可信根、设备证书、设备 ID、有效期和策略摘要。首次导入需通过独立可信渠道核对信任根，验证公钥与待配对的本机请求一致。避免通过未经验证的同一连接自证身份。
4. Core 用每张获准网卡依次做双向认证、版本协商和空载探测。成功后用户保存一个或多个命名出口。默认不启用全局代理，也不开始满速测试。
5. 首版以离线请求和批准作为最小可信流程。后续增加短时一次性配对码，导入时仍要验证节点公钥，配对码绑定待签的公钥和单次审批，有效期、次数和速率受限。配对接口不能建立业务流，也不把签发私钥交给转发进程。

**凭据归属。** 普通用户 Agent 和已安装的系统服务可能处在不同安全上下文。[Windows DPAPI](https://learn.microsoft.com/en-us/windows/win32/api/dpapi/nf-dpapi-cryptprotectdata) 的用户作用域不能假定跨身份通用。首版将密钥保存在使用它的 Core 身份下，访问记录绑定已验证的 Windows 用户 SID、设备 ID 和安装实例。服务模式与用户模式分别建库，变更运行身份时提示重新配对。Agent 只持不透明引用。禁止以放宽目录 ACL、明文导出私钥或关闭证书校验来兼容运行模式。

## 3. 节点配置与安全默认值

下面是单设备、单测试目标的拟议配置。地址示例属于文档保留网段，实际配置必须替换，检查器应指出这一点。启动时没有获批设备或可用目标时保持拒绝状态。

~~~json
{
  "format_version": 1,
  "listen_udp": "0.0.0.0:7443",
  "control_socket": "/run/hypomux/admin.sock",
  "tls": {
    "certificate": "/etc/hypomux/tls/server.pem",
    "private_key": "/etc/hypomux/tls/server.key",
    "client_ca": "/etc/hypomux/tls/devices.pem",
    "alpn": "hypomux/1"
  },
  "egress": {
    "mode": "allowlist",
    "allow_tcp": [{"cidr": "192.0.2.45/32", "ports": [8443]}],
    "deny_special_ranges": true,
    "deny_node_addresses": true
  },
  "limits": {
    "devices": 1,
    "sessions_per_device": 4,
    "paths_per_session": 4,
    "flows_per_session": 128,
    "pending_dials_per_device": 16,
    "buffer_mib_global": 256,
    "dial_timeout_ms": 8000,
    "resume_grace_ms": 8000
  },
  "telemetry": {"log_destinations": false, "public_metrics": false},
  "test_service": {"enabled": false}
}
~~~

| 边界 | 服务端强制执行的行为 |
|---|---|
| 身份 | 使用标准 [Go TLS](https://pkg.go.dev/crypto/tls) 和 [X.509](https://pkg.go.dev/crypto/x509) 校验证书链、用途、有效期、节点名和已批准设备。每条 QUIC 连接均需双向认证，首次实现禁用 0-RTT 和传输层会话恢复。失败时不给业务权限 |
| 加路 | HELLO 生成短期随机票据，绑定设备证书、服务实例、会话和出口代次。JOIN 还要再次核验设备和路径代次。提前轮换票据并保留短暂交接期，服务器重启全部作废。不能把 IP 地址当作设备身份 |
| 出站 | 先按设备与全局规则取交集。初始只允许指定公网目标与端口。用户明确切换到公网模式后仍拒绝特殊用途网段、机房内网、云元数据、本机接口和管理地址。端口访问也需符合设备策略 |
| 并发 | 未认证握手、每来源、每设备、每出口分别限速。设置待拨号数、文件描述符、流数、内存和测试流量上限。拒绝超额请求时返回受限的错误类别，不能耗尽其他会话 |
| 撤销 | 吊销设备后立即从许可表移除、失效票据、终止活跃会话和目标连接。证书更新需要新旧身份短期重叠及明确截止时间。发现信任根泄露时要求重新配对 |
| 运维 | 非特权服务账户，端口高于 1024。依据 [systemd.exec](https://www.freedesktop.org/software/systemd/man/latest/systemd.exec.html) 限制可写目录、禁止提权并保护系统文件。服务只读证书和配置，仅状态目录可写。云安全组仅开放选定 UDP 端口及已有管理通道 |

目标验证必须使用规范化后的地址。统一处理 IPv4 映射 IPv6、双栈、链路本地作用域、回环、私网、运营商共享地址、广播、多播、未指定地址和已知转换网段。参考 IANA 的 [IPv4](https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry.xhtml) 与 [IPv6](https://www.iana.org/assignments/iana-ipv6-special-registry/iana-ipv6-special-registry.xhtml) 特殊用途登记。仅调用 [IsGlobalUnicast](https://pkg.go.dev/net/netip#Addr.IsGlobalUnicast) 不足以识别所有应拒绝目标。内核或云侧再设出站限制，防止节点成为访问内部服务的跳板。

后续开放节点域名解析时，对每次解析得到的全部候选分别检查，只向最终批准的字面 IP 拨号，不在校验后再把域名交给另一层解析。按 [OWASP 的目标校验建议](https://cheatsheetseries.owasp.org/cheatsheets/Server_Side_Request_Forgery_Prevention_Cheat_Sheet.html) 覆盖 DNS 变化和重绑定。首版不对任意域名提供独立的递归解析服务。

## 4. 数据面和进程生命周期

1. **监听。** 启动前检查配置、证书、系统时间、状态目录权限、UDP 端口和内存预算。控制 socket 与公开数据面分离。为每个已认证设备建立带上限的会话表，以服务实例 epoch 杜绝重启前的请求误入新实例。
2. **建流。** 接到 OPEN 后先登记流号，再校验设备、目标、配额和剩余资源。只允许一次有期限的目标拨号。成功后返回 OPEN_OK，失败后返回稳定的错误码并回收槽位。禁用目标级自动重试。目标 socket 与逻辑流绑定到会话，不能绑定到某条 QUIC 路径的 context。
3. **上行。** 解码多个路径的数据，按偏移重排，写入同一个目标 socket。只有实际顺序写入的字节才计入 ACK。目标读得慢时逐步收紧接收信用，不能由其他流承担排队。
4. **下行。** 收到 READY 后按可用额度读取目标，服务端独立调度，使用客户端分路径报告、剩余额度和禁用通知。上行仅剩有线可用时，下行也须遵守最新授权。客户端硬撤销时关闭相应路径，节点停止派发并在获准路径修复。
5. **退出。** 支持只加载限额、设备和授权的安全更新。影响协议或监听地址的更新进入 GOAWAY，拒绝新流并给旧流排空窗口。到期后显式 RESET。单节点升级会中断未排空的长连接，不能标称无损升级。保留上一个可验证的二进制和配置，回滚时重新认证。

## 5. 诊断、成本与维护

- **独立自测。** 预留仅已认证设备可调用的限时 source/sink，节点生成或校验带序号的数据，独立于普通 OPEN 和公网目标。必须由管理员显式启用，有总字节、持续时间和速率上限，无任意转发参数。它回答“客户端到节点能否叠加”，另用真实第三方目标检验服务器转发。
- **观测。** 分开记录服务进程、设备、出口、路径、逻辑流五层状态。给出节点接收和发送字节、目标写入速率、拨号时延、错误分类、补洞开销、最大重排等待、连接数、队列和内存。管理员本机查看汇总。默认不落目标地址、域名、进程名、用户内容、密钥、票据和配对码，诊断包同样脱敏。
- **成本。** 用户每上传 1 GB 有效数据，节点大致接收 1 GB 再向目标发送 1 GB。下载时方向反过来。隧道、确认、重传和探测都会增加开销。按云厂商实际收费方向统计，不能直接把进出合计当账单。客户端区分应用有效量、隧道 UDP 负载、网卡实际流量与账单估算。
- **异常定位。** 某卡到全部允许目标都差，检查本地线路。仅某卡到节点差，降权该路径。所有卡到节点差，检查节点、共同上游或 UDP 策略。节点自测好但特定网站慢，检查节点出口、目标限速与 CDN。没有足够证据时显示“待确认”，禁止将单站失败写入全局网卡隔离。
- **自托管交付物。** 发布前提供二进制与校验信息、依赖清单、systemd 单元、首次部署与卸载步骤、设备撤销演练、证书到期预警、最小防火墙要求和版本兼容表。断开节点不会自动删除桌面规则。删除仍被引用的出口必须先显示影响范围。

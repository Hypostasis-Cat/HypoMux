# 运行单连接多路径原型

[设计概览](README.md) · [实验协议](../../../protocol/multipath/v1/README.md) · [原验收方案](validation.md)

命令行实验用 `hypomux-mpbench` 和 `hypomux-server` 传输测试数据，另附离线校验程序 `hypomux-mpverify`。默认只使用 IPv4 回环，不启用 TUN、系统代理、WFP 或桌面后台服务。原有本地出口和已安装版本不需要升级。新开发版也可以在「云端网关 → 性能测试」中[验证自适应调度](adaptive.md)。下文的历史对照命令保留原有调度方式。

## 先跑一条双向连接

从仓库根目录使用 Go 1.26 与 PowerShell 7。已有二进制时，直接从对应平台目录执行最后一行。

~~~powershell
New-Item -ItemType Directory -Force .cache/multipath | Out-Null
go -C engine build -mod=readonly -trimpath -o ../.cache/multipath/ ./cmd/hypomux-mpbench ./cmd/hypomux-server ./cmd/hypomux-mpverify
Set-Location .cache/multipath
./hypomux-mpbench.exe self -paths 2 -kbps 20000 -rtt 30ms -up 8388608 -down 8388608
~~~

Linux 将程序名中的 `.exe` 去掉。`self` 会创建临时设备和节点身份，建立一个带口令的回环 SOCKS5 入口、两条独立的 QUIC 连接、一个节点和一个独立的 TCP 测试目标。每条路径都使用真实 UDP 套接字，额外延迟和限速施加在 UDP 数据报上。程序核对目标接收次数、请求随机标识、两个方向的 SHA-256、每条路径首次交付的字节以及 TCP 半关闭。出错时以非零状态退出。

| 字段 | 如何判断 |
|---|---|
| `accept_sequence` | 在隔离的 `self` 中必须为 1。在持续运行的节点上按目标接收顺序累加 |
| `test` 和 `transport.flow` | 分别关联目标回执和中继事件。两者均为随机标识，只表示本次实验 |
| `upload.mbps`、`download.mbps` | 接收端在计量窗口内收到的应用字节 × 8 ÷ 秒数 ÷ 1,000,000。上下行分别计量 |
| `transport.paths[].delivered` | 此路径传到节点且已顺序写入目标 TCP 的唯一上行字节 |
| `transport.paths[].received` | 此路径送到客户端 TCP 的唯一下行字节 |
| `repair_sent`、`repair_received` | 两方向的跨路径补发量，单独计数。`quic_lost_packets` 是底层丢包计数 |
| `retained_peak`、`reorder_peak` | 本端未确认峰值与接收重排缓冲峰值。`self` 还输出 `relay_transport`，可对照另一端 |
| `impairments` | 人为切断上行、切断下行、随机丢包、模拟队列溢出、临时降速影响的包数 |
| `generation`、`max_gap_ms` | 路径重新接入后的代次与应用层两次有效读取的最大间隔。后者包含预热与收尾 |

每轮的计量只统计应用内容。传输层另外包含 52 字节请求头和 112 字节回执。跨路径重发、QUIC 重传和 ACK 也会占用带宽。吞吐读数不能直接用作计费流量。

## 复现实验

从仓库根目录执行。脚本只接受本机实验参数，不接受公网节点。报告默认写入 `.cache/multipath`。指定 `-ReportPath` 时只新建文件，避免覆盖先前结果。也可用 `-Benchmark` 指定已构建的可执行文件。

~~~powershell
./tools/qualification/Test-Multipath.ps1 -Suite Symmetric -ReportPath ./symmetric.jsonl
./tools/qualification/Measure-Multipath.ps1 ./symmetric.jsonl -Strict
./tools/qualification/Test-Multipath.ps1 -Suite Continuity
./tools/qualification/Test-Multipath.ps1 -Suite Impairments
./tools/qualification/Test-Multipath.ps1 -Suite NodeCaps
~~~

| 组别 | 工作量与判断依据 |
|---|---|
| `Symmetric` | 每方向交替 A、B、AB，默认 5 轮。各路径 20 Mbps、30 ms RTT，发送端留 8% 余量。预热 5 秒，计量 30 秒。标准验收要求无模拟丢包、双路相对同轮快线的中位增益至少 1.5 倍、效率至少 75%、最小贡献至少 25%、胜率至少 80% |
| `Unpaced` | 保持 UDP 限速，去掉发送端配速。过载时队列可能丢包，独立报告。非标准组不会获得标准通过标记 |
| `Duplex` | 在同一个 TCP 套接字上同时上传和下载，交替单路与双路，各方向仍独立核算，每轮只允许一次目标拨号 |
| `Asymmetric` | 快线 80 Mbps、40 ms，慢线 20 Mbps、180 ms。下载时交换路径槽位。比较快线、按字节平衡与预计到达时间调度。默认 5 轮、预热 5 秒、计量 60 秒。`-ShortWindow` 只用于快速诊断 |
| `Continuity` | 应用持续 1 Mbps，分别切断第 1、2 条路径 10 秒，各 10 轮。每次检查重入和停顿。另测全断 3 秒可恢复与全断 10 秒明确报错 |
| `Impairments` | 仅丢上行或下行、单线 0.5% 和 2% 随机丢包、额外抖动和临时降速。固定随机种子影响丢包序列，实际发包时序可变化 |
| `NodeCaps` | 对比单路和双路共用 5、30、100 Mbps 节点发送预算。每组交替 5 轮，预热 5 秒，计量 30 秒。`-ShortWindow` 缩短为预热 1 秒、计量 6 秒。节点总量只能计算一次 |

回环上的 A 和 B 是分别启动的同规格单路径对照。AB 在同一次连接内并行。配对比值按每轮 `AB / max(A, B)` 计算，效率为 `AB / (A + B)`，再对各轮取中位数。传输时先比较两端摘要。PowerShell 脚本核对记录之间的一致性，离线程序还可以重新生成测试内容并校验摘要。

加上 `-Strict` 后，复核程序还要求双端记录、完整分组、默认轮数和矩阵摘要一致。用自定义的 `-Rounds` 跑完一套时，在复核命令中传入相同的 `-ExpectedRounds`。`-Json` 输出机器可读的统计。`standard_gate` 只评价标准对称组，非标准组、诊断窗口和轮数不足时不判定。每个方向的结论单独计算。双向组中同一个流的模拟丢包计数会列在两个方向，不能相加。

## 离线复算内容与核对双端记录

`hypomux-mpverify` 仅读取本地文件。它根据每次测试的 16 字节随机标识、方向和总长度，分块还原 HMB1 合成内容并重新计算 SHA-256，还会核对首次交付的路径贡献和双端提交量。单次最多还原 64 GiB，可用 `-max-bytes` 调小，最大 128 GiB。测试内容按流式生成，不保存载荷。配置的额度包含预热和收尾。它不适用于真实业务流或外部应用自行生成的随机内容。

~~~powershell
./.cache/multipath/hypomux-mpverify.exe ./symmetric.jsonl
./.cache/multipath/hypomux-mpverify.exe -server ./node.jsonl ./client.jsonl
~~~

第一行支持 `self`、`matrix` 或七组实验脚本生成的原始 JSONL。第二行用于两个独立进程，`client.jsonl` 只含同一次节点运行期间的 `run` 标准输出。`node.jsonl` 只含对应 `serve` 进程的标准输出，保留所有 `target`、`flow` 和最后的 `stopped`，可省略开头的 `ready`。两份文件不能混入标准错误或命令提示符。若目标记录、流号、摘要、对应路径、接收顺序或累计配额不一致，程序返回非零状态。单独校验摘要无法证明日志的来源、网卡走向或分组完整性。还应使用 `Measure-Multipath.ps1 -Strict` 复核实验轮数，跨机时另查两端的接口观测。

## 小流量跨网复测

先看[跨网下载对照与单路中断记录](direct-results.md)。选用 `serve` 的内置目标时，节点可同时设置两种字节额度。以下命令使用回环和已配对的实验身份。

~~~powershell
./hypomux-server.exe serve -identity node -peer device/identity.pem -listen 127.0.0.1:7443 -lifetime 2m -budget 3145728 -udp-send-budget 5242880 -kbps 1024 -node-up-kbps 2400 -node-down-kbps 1500 -chunk 4096 -scheduler balanced
~~~

- `-budget` 是整个进程所有连接的合成应用数据总量，上传和下载相加。测试开始时按请求量预留。
- `-udp-send-budget` 仅适用于 `serve`，限制该进程 UDP 套接字发送的全部载荷字节，包括握手、确认、重传和跨路径补发。将超额的数据报会被拒绝，节点停止并返回非零状态。它不计客户端发往节点的包、UDP/IP 头、SSH 或部署开销。换进程后重新计数，多组实验要提前分配总量。
- 可选额度默认是 0，使用原生 UDP 套接字。正值启用逐数据报计量，停用批量发送和 GSO 快速路径。比较性能时各组保持相同设置。`ready` 记录 `udp_send_budget`，`stopped` 同时记录额度、`udp_sent_bytes` 和 `udp_send_exceeded`。离线校验会拒绝超额、缺失结算或两端额度不符的记录。
- 客户端下载时显式设 `-up 0 -kbps 0 -down-kbps 0 -rtt 0s`，按需加 `-down`、`-warmup`、`-measure`。这里的客户端 `-kbps` 控制模拟链路，服务端同名选项控制每路应用配速。比较自然吞吐时要避免把单路限速翻倍误作链路增益。

使用 Python 3.10+ 运行 `python tools/qualification/summarize-multipath-direct.py <记录目录>` 可核对本次格式的 `client.jsonl`、`server.jsonl`、`samples.jsonl`。每个目录对应一次节点进程。采集文件每行用 `test` 关联一条连接，记录分组、轮次、网卡顺序和各接口的过滤计数。离线工具不抓包，不联网，按完整配对轮次计算倍率，并单列不完整轮次。摘要另用 `hypomux-mpverify -server` 复算。

## 怎样模拟节点的带宽限制

`NodeCaps` 使用的是客户端从内置目标下载的方向，限制的是节点发送。非对称模型为节点上行 100 Mbps、下行 1000 Mbps，各客户端路径上限 80 Mbps。低带宽模型按 5 Mbps 发送、每条路径 20 Mbps 处理，入站带宽未推定为 5 Mbps。另设 30 Mbps 的共享预算对照。这里的硬件带宽是场景参数，实测只在回环进行。

一个位于节点外部的目标会增加第二段传输。无论用户上传还是下载，节点都要接收并再次发送同一份应用数据，双向业务共同消耗节点出口。若只是上传到节点本身的接收器，就不会再从节点向外部目标发送这些内容。这两种实验应分开解释。

## 运行两个独立进程

### 自动校验两个节点和三种出口

使用 Python 3.10 或更新版本，无需第三方包。在仓库根目录运行，`--bin` 指向构建好的程序目录。该脚本以普通用户身份启动两个临时节点，使用动态回环端口与一次性身份，逐一验证 `remote_a`、`remote_b` 和 `remote_ab`。最后用独立实现的 SOCKS5 和 HMB1 客户端验证口令、目的地址、双向摘要和半关闭。输出里的 `failed: 2` 是预期拒绝的两次负向测试，目标端只应接收 3 条和 1 条连接。进程退出后删除临时身份。

~~~powershell
python ./tools/qualification/multipath-processes.py --bin ./.cache/multipath
~~~

### 手动启动单个节点

以下例子仍全程回环。先将两个程序和 [plan.loopback.json](plan.loopback.json) 放到同一可写的实验目录。身份目录必须尚不存在。运行生成命令的用户也是后续读取私钥的用户。

~~~powershell
./hypomux-mpbench.exe init -identity device
./hypomux-server.exe init -identity node
./hypomux-server.exe serve -identity node -peer device/identity.pem -listen 127.0.0.1:7443 -lifetime 5m -budget 67108864 -kbps 10000 -node-up-kbps 20000 -node-down-kbps 20000
~~~

服务端 `serve` 和 `forward` 新增可选参数 `-chunk`，单位为字节，范围 1–32768，默认 16384。它设置节点从目标 TCP 每次最多读取多少字节，影响节点向客户端发送的 DATA 帧大小。客户端同名参数只控制反方向。两端无须使用同一值。这个参数不指定 UDP 数据报大小，也不改 MTU。缩小分块会提高同等吞吐下的调度和确认频率，需结合实际测量判断效果。

节点 `ready` 日志会回显 `chunk_bytes`、`path_kbps`、`node_up_kbps` 与 `node_down_kbps`，便于对照本次配置。`-kbps` 是单条路径的载荷配速，`-node-up-kbps` 与 `-node-down-kbps` 是节点共享的两个方向的预算，单位均为 kbit/s。旧版实验包没有服务端 `-chunk` 和这四个回显字段。协议不变。

等到 `ready` 事件后，在该目录的第二个终端运行上传、下载或双向测试。单机实验中两条路径都显式使用回环地址。

~~~powershell
./hypomux-mpbench.exe run -plan plan.loopback.json -exit remote_ab -up 4194304 -down 4194304 -rtt 30ms
~~~

检查节点输出的 `target` 与 `flow` 两个事件。用各自的 ID 和客户端记录关联，核对方向相反的提交量、路径贡献、目标连接数和 `ok`。节点到期或收到 Ctrl+C 后关闭监听并输出 `stopped`。此时可重启同端口。两个独立进程没有隐藏的回传管理连接，`run` 的单端 JSON 不含独立节点日志。

样例还包括未启动的 `second` 节点。`remote_a` 固定选第一台和 A，`remote_ab` 固定选第一台和 A+B，`remote_b` 固定选第二台和 B。只有选用对应出口时才会读取该节点的配对文件。要试第二台，在独立终端为 `device_b` 和 `node_b` 生成另一对身份，第二个节点仅监听 `127.0.0.1:7444`。不允许把一条流的各条路径分到不同节点。

### 物理网卡与服务器

- 双方在各自机器上独立生成身份，只交换 `identity.pem` 并核对指纹。`identity.key` 必须留在原机。Windows 使用当前用户的 DPAPI，Linux 私钥必须是所有者私有的普通文件。实验身份 24 小时后过期，换用新目录重新配对。
- 对真实节点使用操作者明确授权的 IPv4 和 UDP 端口。`if_index` 与 `source_ipv4` 必须指向同一可用接口，同一物理源不能有两个别名。Windows 只允许硬件以太网或 Wi-Fi，并在使用套接字前读回接口选项。Linux 绑定指定设备并读回设备名。索引 0 限回环模拟。
- 每条路径都须在 `allow_nodes` 内，且列入该出口的 `adapter_ids`。配置上限为 16 个节点、16 个网卡、64 个出口、每出口 4 条路径。未知字段、重复键、同卡重复和越权绑定都会被拒绝。节点不可达、卡断开或配置无效时不会悄悄切换到其他出口。
- 双端先确认数据包经过指定的真实接口并由节点观察到对应来源。不能仅凭绑定成功就认定公网直连。没有获准的可达路径时停止实网试验。避免把测试数据装进管理 SSH、系统代理或其他隧道。
- `serve` 只连接进程自己创建的回环测试目标。`192.0.2.1:7443` 是匹配测试协议的虚拟标识。不要将试验 SOCKS 入口发布到网络，也不要对公网放开任意目标。

### 固定目标转发的边界

`hypomux-server forward` 需要操作者显式指定 `-node-ip`（节点公网 IPv4，含云 NAT）和 `-target`（单个外部 IPv4 与端口）。服务端在启动和每次拨号前核对[目标策略](../../../engine/internal/multipath/policy/fixed.go)。拒绝节点自身、已分配本机地址、保留地址、私网、元数据地址和不允许的端口。不能选择域名、IPv6、任意目的地或 UDP。策略以 [IANA IPv4 特殊用途登记表](https://www.iana.org/assignments/iana-ipv4-special-registry/iana-ipv4-special-registry.xhtml)为基础，并额外排除基础设施虚拟地址。

`hypomux-mpbench proxy` 只监听 `127.0.0.1`，需要 `-plan`、`-exit`、与服务端一致的 `-target`。`-target bench` 只能配合合成测试服务。启动器把独立的一行 `username:password` 通过私有标准输入管道交给进程。口令至少 16 字节，建议每次使用随机凭据。程序只输出就绪端口和汇总计数。应用须通过认证 SOCKS5 CONNECT 请求完全相同的 IPv4 和端口。应用到本机入口的 SOCKS 协议仍为明文，跨机段走双向认证 QUIC。应用到目标的机密性由应用自身的 TLS 保证。

两个程序的节点模式均默认仅监听回环，限时 5 分钟、最多两条并发会话、累计 64 MiB 应用数据。`-kbps` 限制节点每条路径的发送载荷。`-node-up-kbps`、`-node-down-kbps` 为共享速率。内置源或接收器只消耗对应方向的预算。转发到外部目标时，两个方向的业务都进入并离开节点，保守地共用节点上、下行中较小的限额。网络协议开销另计。此模型用于实验保护，实际用量以网络接口和提供商记录为准。

## 开发回归

~~~powershell
pwsh -NoProfile -File ./Verify.ps1 -Scope Core
go -C engine test -race ./internal/multipath/... ./internal/relay ./internal/remoteclient ./internal/mpbench ./cmd/hypomux-mpbench ./cmd/hypomux-server ./cmd/hypomux-mpverify
go -C engine test -run '^$' -fuzz '^FuzzRead$' -fuzztime 60s ./internal/multipath/wire
go -C engine test -run '^$' -fuzz '^FuzzReceive$' -fuzztime 90s ./internal/multipath/flow
~~~

`TestBundledSingBoxPairedExits` 用仓库随包二进制和受认证回环入口验证两个出口隔离。`TestWindowsPhysicalSocketBinding` 只绑卡和读取套接字选项，不发包。长时间混合负载可单独执行，每分钟建立一条持续流和 59 条短流，轮换故障方向，收集堆、协程和短流延迟。

~~~powershell
$env:HYPOMUX_MP_SOAK_MINUTES = '45'
try {
    go -C engine test -count=1 -v -timeout 60m -run '^TestMixedSessions$' ./internal/mpbench
} finally {
    Remove-Item Env:HYPOMUX_MP_SOAK_MINUTES
}
~~~

### 共享带宽与交互延迟

设置 `HYPOMUX_MP_SHARED_ROUNDS` 可运行共享节点的长窗口对照。三组轮换顺序，前台每轮 30 次独立短连接，均为一条 40 Mbps、RTT 30 ms 路径。计时包含 SOCKS 与 QUIC 建连、上传 2 KiB、下载 4 KiB、回执与收尾。后台分别为空闲、单路下载、双路下载。所有会话共用 30 Mbps 的节点发送预算。满载组对后台流预热 1 秒、计量 14 秒，检查所有短连接在下载结束前完成。日志中 `SHARED` 后为逐样本 JSON，可对同组所有短连接计算百分位。`MIXED` 中只保留每分钟的百分位，不能从它们反推全部短连接的 P95。

~~~powershell
$env:HYPOMUX_MP_SHARED_ROUNDS = '5'
try {
    go -C engine test -count=1 -v -timeout 10m -run '^TestSharedEgress$' ./internal/mpbench
} finally {
    Remove-Item Env:HYPOMUX_MP_SHARED_ROUNDS
}
~~~

本机流量整形器保留已提交给模拟线路的 UDP 数据报，发送方关闭时最多等待 400 毫秒让它们按原时序离开。这包括最终 QUIC 关闭包。丢包、故障与限速规则在此期间保持有效。

## 当前适用范围

这是双端传输实验，不接管日常业务。Windows 双网卡到 Linux 节点已有[双网卡直连](home-results.md)和[加密跨网短测](direct-results.md)记录。受控吞吐与故障恢复结果只适用于相应条件。TUN 接管前后回捕、实际拔线与漫游、外部目标和一整天的稳定性仍需分别验收。

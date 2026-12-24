# HypoMux 后端架构设计

**独立用户后台 Agent 已有实现，桌面界面可以单独退出。** 本文保留完整设计目标。进程入口和界面行为见[实现与验收记录](../validation/agent-desktop-2026-12-21.md)。配置、分流、更新和网络恢复的实现见[后续回归](../validation/backend-completion-2026-12-21.md)。CLI 提供本地自动化入口，MCP 为独立可选的只读工具。

- [进程通信、授权与故障处理](backend-control.md) 定义命令、状态订阅、并发、重连和清理。
- [配置迁移、发布与架构验收](backend-migration.md) 定义数据转换、安装升级、回滚及可执行的验收条件。

## 1. 用户能依赖的行为

| 场景 | 结果 |
| --- | --- |
| 仅关闭界面、结束界面进程、界面崩溃 | 只断开客户端。正在下载的连接、DNS、TUN、热点和已接受的网络操作继续由后台管理 |
| 再次打开 | 连接同一个 Agent，恢复当前会话、操作进度和最近速率曲线。不能隐式重新启动、重置计数或恢复用户代理 |
| 点击「停止聚合」 | 取消等待自启及自动恢复，释放本次网络资源。后台和托盘保留，可再次启动 |
| 在托盘选择「退出 HypoMux」 | 进入退出流程，清理网络，关闭 UI 和后台。清理失败时保留可见的处理入口，不冒充成功 |
| 锁屏、睡眠后恢复 | 锁屏不主动停机。唤醒后重新核对设备、地址、系统路由和连接，保留仍有效的会话 |
| 注销、关机或切换交互用户 | 会话归属于登录用户。注销时执行限时清理，来不及完成则保留恢复记录。用户切换见[进程协议](backend-control.md) |
| Agent 或 Core 故障 | 明确标记网络状态未知，核对资源并恢复系统设置。只有 UI 断开承诺不影响聚合，后台故障可能中断连接 |

新安装默认「关闭窗口」退出界面，原生托盘仍可用。旧安装按已有关闭行为迁移，并首次提示可以调整。「关闭时停止并退出」会发送完整退出请求。UI 被强制结束永远不推断为用户选择了停止。

## 2. 进程、权限与依赖方向

```mermaid
flowchart TB
  subgraph U["当前 Windows 用户"]
    GUI["hypomux-ui.exe · Wails / React"] -->|本地管道| Entry
    CLI["hypomux-cli.exe · 命令与 JSON"] -->|本地管道| Entry
    MCP["可选 hypomux-mcp.exe · stdio"] -->|受限接口| Entry
    subgraph A["hypomux.exe · Agent"]
      Tray["原生托盘 · 登录自启"] --> Entry["应用用例和来源授权"]
      Entry -->|读| Views["只读视图和订阅"]
      Entry -->|网络命令| Session["会话协调器"]
      Entry -->|普通偏好| Store["配置存储"]
      Session --> Plan["网卡 · 调度 · DNS · 分流规划"]
      Session --> Store
      Session --> UserOS["用户代理 · 热点 · 规则发布"]
      Session --> Client["Core 客户端"]
      Monitor["采样与监测"] --> Client
      Monitor --> Views
      Monitor -->|恢复建议| Session
      Session --> Views
    end
  end
  Client -->|私有 Core 协议| Server
  subgraph C["hypomux-engine.exe · Core"]
    Server["协议、校验和命令调度"] --> Control["网络资源与状态机"]
    Control --> Proxy["连接池 · 选路 · DNS · 转发"]
    Control --> Platform["TUN 监督 · WFP · 系统操作"]
    Proxy --> Steam["可选 Steam 优选"]
  end
  Platform --> SB["sing-box"]
  SB -->|按规则选择通道| Proxy
```

**三个主要角色，按需启动辅助进程。** 沿用 Go、Wails 和现有 Core 部署方式。安装版服务、便携版提权、sing-box、热点工作进程和更新助手各自保留所需权限。一次会话只有一个控制者，每条连接的收发只经过数据路径。

| 程序 | 拥有的职责和资源 | 不允许做的事 |
| --- | --- | --- |
| `hypomux.exe` | 登录用户的 Agent，兼作启动入口。优先普通权限，降权失败时沿用已有管理员权限。拥有唯一网络意图、配置写入、进程级任务、托盘、Core 连接、当前用户代理和热点工作进程 | 初始化 Wails/WebView2，解析任意系统命令，按客户端传来的地址直接绑定网卡 |
| `hypomux-ui.exe` | 主窗口、文件选择、展示、未提交草稿、外观和界面资源。只通过本地客户端访问业务能力 | 持有 Core、写共享配置、恢复代理、承担后台定时任务 |
| `hypomux-engine.exe` | 非特权代理模式按需启动。需要系统权限时使用已安装服务或合规的便携版提权路径。掌握实际网络资源，独立验证请求 | 管理用户偏好、等待桌面批准、直接接受 UI 或第三方调用 |
| `hypomux-cli.exe` | 短期运行的自动化客户端，提供帮助、命令、结构化结果及退出码。不依赖 UI 或 MCP 进程 | 直连 Core、覆盖共享文件、通过命令行自授权限 |
| 可选 `hypomux-mcp.exe` | 由外部客户端按需启动，独立分发。仅将选定的工具映射到本地业务接口 | 调用模型、代为批准、启动常驻监听、执行通用命令 |
| 辅助进程 | Core 监督 sing-box。Agent 控制热点工作进程，必要时启动用户代理恢复助手。安装助手负责程序文件与服务事务 | 任一辅助进程不得自行成为新的网络控制者 |

选择保留主程序名有实际原因。[服务策略](../../engine/cmd/hypomux-engine/service_policy_windows.go) 核对调用程序路径和摘要，[便携版](../../engine/cmd/hypomux-engine/pipe_host_windows.go) 核对宿主位置。安装时固定新 Agent 的实际摘要，UI 单独打包签名。当前[服务](../../engine/cmd/hypomux-engine/service_windows.go)按受信管道创建 Server，[通道结束](../../engine/internal/server/server.go)将尝试清理本次网络资源。因此 Agent 持有长连接，界面重连只重建 UI 到 Agent 的通道。

## 3. 代码如何拆分

仓库包含两个 Go 模块。当前 Agent 入口位于 [desktop/main.go](../../desktop/main.go)，[客户端](../../desktop/internal/agentclient/)与[服务端](../../desktop/internal/controlapi/)分别负责拨号和监听，共用[协议类型](../../desktop/internal/control/)与[进程核对](../../desktop/internal/agentpeer/)。[adapters](../../desktop/internal/adapters/) 处理网卡快照、偏好、源地址冲突和绑定变化，[networkplan](../../desktop/internal/networkplan/) 计算出口依赖和通道。下表对应当前目录。

| 位置 | 边界 |
| --- | --- |
| `desktop/main.go`、`desktop/cmd/hypomux-ui` | 分别创建 Agent 和 UI。原 [main.go](../../desktop/main.go) 的自启、WebView2、业务服务、单实例四类工作拆开 |
| `desktop/internal/ui`、`agentclient` | UI 的 Wails 适配和通用本地控制客户端。界面和 CLI 共用协议库。原有页面方法可以保留，清除对业务服务的直接依赖 |
| `desktop/internal/agent`、`controlapi` | 选主、就绪、用户会话通知、关闭。管道适配层只做身份验证、解码、限流和订阅 |
| [app](../../desktop/internal/app/) | 手动规则和规则集各自提供版本化快照。编辑、下载与发布的调用顺序在这里定义，过期编辑不能覆盖新草稿 |
| [config](../../desktop/internal/config/) | Agent 持有唯一写入口。区分完整配置、页面偏好及启动读集。发布配置和版本之前，完成校验、备份与落盘 |
| [routing](../../desktop/internal/routing/) | 校验与标准化、备份兼容、订阅解析、排序、冲突处理和纯规则编译 |
| [rulepublish](../../desktop/internal/rulepublish/)、[subscription](../../desktop/internal/subscription/) | 前者协调启动与在线保存的同一批文件，失败后补偿。后者负责有界下载、条件刷新与本地源校验 |
| [update](../../desktop/internal/update/)、[maintenance](../../desktop/internal/maintenance/) | 版本和渠道、下载任务、签名校验、安装交接与维护标记。Agent 负责暂停写入并停止网络 |
| [services](../../desktop/internal/services/) | 启停、运行期选卡、TUN、热点、体检与支持日志。保留依赖当前会话与实际资源的协调工作 |
| `desktop/internal/session` | 独占网络写入权、操作代次、取消和清理进度。只负责顺序和结果有效性，不构建配置或执行领域算法 |
| `desktop/internal/networkplan`、`adapters` | 用给定的事实计算目标、依赖和差异。设备枚举与纯计算分开。领域模块不发 RPC，不获取其他模块的锁 |
| `desktop/internal/observe`、`storage`、`jsonobject` | 分别负责只读观测、文件提交和 JSON 字段一致性。观测快照不持有写配置能力 |
| `desktop/internal/engineclient`、`systemproxy`、`hotspot`、`platform` | 按需提供类型化 Core 调用、代理恢复、共享资源和平台操作。只能由对应的用例取得写能力 |
| `engine/internal/server`、`control`、`runtime` | 分别负责协议、实际资源、Core 状态转换。解析器不拥有资源，状态机不调用操作系统 |
| `engine/internal/proxy`、`dns`、`tun`、`wfp`、`diagnostic` | 负责连接数据路径、解析、侧车、过滤器和系统检测。Steam 逻辑通过专用扩展接入连接建立和传输结束 |
| [protocol/control](../../protocol/control/README.md)、[protocol/v1](../../protocol/v1/README.md) | 前者定义客户端到 Agent 的业务契约，后者保留 Agent 到 Core 的私有资源契约。两者独立协商能力 |

**控制共享状态的范围。** [启动事务](../../desktop/internal/services/engine_start.go)保留本次配置、前置条件和待发布的 TUN 状态。[会话协调器](../../desktop/internal/session/)负责网络命令的顺序与取消，[观测模块](../../desktop/internal/observe/)保留只读快照和速率基线。[EngineService](../../desktop/internal/services/engine.go)仍协调多种资源。继续拆分时应按资源的创建、发布与释放边界迁移，避免新领域逻辑反向依赖应用入口。桌面与 Core 分别用[桌面依赖测试](../../desktop/architecture_test.go)和[核心依赖测试](../../engine/cmd/hypomux-engine/architecture_test.go)检查实际编译依赖。

## 4. 四种状态，各自有唯一来源

| 问题 | 权威来源 | 关键内容 |
| --- | --- | --- |
| 用户保存了什么 | Agent 的 Config | 分域版本、允许出口、聚合成员、权重、DNS、分流、模式、偏好 |
| 用户当前要求什么 | Agent 的 Session | 期望启动或停止、操作 ID、恢复许可、等待确认和取消信息 |
| 实际启用了什么 | Agent 已提交计划与 Core、系统资源的确认结果 | 真正的监听端口、接管范围、地址族、规则生效情况、热点及系统代理所有权 |
| 最近测到了什么 | Observe 只读视图 | 采集时刻、有效性、流量、连接数量、健康度和错误。缺样本不代表零 |

保存设置不能自动覆盖正在运行的事实。例如，TUN 的池已进入 Core 的 `running`，侧车可能还没激活。只有目标接管建立并得到确认后，Agent 才能向用户报告「聚合中」。同样，UI 断开应显示「正在连接后台」，不能推断网络已经停止。

### 配置与设备身份

- 每个配置域拥有独立版本。网络、DNS、调度及分流计划记录所有读取域的版本，改语言不使网络计划作废。不同域的关联修改由同一次提交完成。只有 Agent 的配置存储可以写共享设置，磁盘写入失败不发布新版本。
- 网卡用系统接口 GUID 对应的稳定 ID 标识。名称只用于展示和旧配置匹配，接口索引和 IP 地址只属于本次绑定。运行时重新枚举，记录双栈源地址、各自索引、路由及绑定代次。重名、重装、换址时不能把旧流量或授权交给另一张卡。
- **允许出口**规定 HypoMux 可以主动使用的网卡。**聚合成员**是允许出口的子集，只承担新聚合流量。**实际绑定**由在用的聚合通道、显式规则、DNS、系统直连依赖和未结束的流共同决定。用户意图、设备可用性、实际占用分别保存或计算。
- 允许在停止时保存未就绪的设备意图并显示缺项。启动至少需要一个可用聚合成员。运行时不能主动移除最后一个可用成员。物理掉线不改写用户选择，恢复时按身份重新验证。明确指定的出口不可用时，阻止依赖它的操作并标出引用，不悄悄改成直连。

### 用同一份计划处理启动、变更和恢复

输入是候选配置与版本、设备和路由事实、当前已确认的资源、Core 能力。纯规划函数先推导从空闲启动所需的完整依赖，再和当前状态比较。每次输出包括受影响的资源、保留的连接、预计中断、确认要求、执行步骤和独立清理步骤。端口、上游探测、权限等运行时结果通过步骤返回，规划不预设成功。

| 结论 | 典型操作 | 对用户的承诺 |
| --- | --- | --- |
| 无变化 | 重复选择相同策略 | 无 Core 写入，不重置连接 |
| 仅保存 | 代理模式下编辑 TUN 分流、停止时更换模式 | 标明生效条件和已保存版本 |
| 在线应用 | 出口已齐备时调权、退出聚合池、切换支持的调度策略 | 只影响后续选路，保留现有流和监听 |
| 发布规则 | 当前 sing-box 配置已声明所需出口和规则集 | 区分文件发布和运行实例采用，未确认时明确标记 |
| 需要重建 | 切换接管方式、增加缺少的通道、改变需要重新绑定的 DNS 出口 | 展示连接中断、热点影响和替代方案。用户可只保存或确认应用 |
| 冲突或能力不足 | 删除仍被指名的出口、设备身份不明、缺少必要能力 | 返回具体引用，保持原计划和配置。不能以重启冒充热更新 |

[桌面通道规划](../../desktop/internal/services/network_plan.go)与 [Core 校验](../../engine/internal/proxy/config.go)通过 `sparse_nic_channels` 协商缺省空组。没有无线网卡时不创建无线组，指向缺失组的规则会报告冲突。旧 Core 未声明该能力且缺少有线组或无线组时，桌面端会提示更新核心，避免把其他网卡放入空组。

**例子。** 有线和 Wi-Fi 都参与聚合，一个游戏指定 Wi-Fi，DNS 也固定 Wi-Fi。首页选择「退出聚合」后，新聚合连接只走有线，现有 Wi-Fi 下载自然结束，游戏和指定 DNS 仍走 Wi-Fi。重启后同样的配置仍能使用这两个出口。若选择「停止使用此出口」，先列出游戏、DNS、旧连接和可能的重建影响，用户解决固定依赖后再提交。系统自行路由的流量仍由 Windows 决定。

这消除了[运行中选卡](../../desktop/internal/services/scheduling.go)只改[默认调度器](../../engine/internal/proxy/scheduling.go)，下次启动却用缩小后的列表校验全部出口的矛盾。也让自动恢复能在停止旧池之前发现确定的配置冲突。

## 5. Core 如何处理流量

```mermaid
flowchart LR
  App["应用或热点客户端"] -->|TUN| SB["sing-box 规则匹配"]
  App -->|本地代理| In["HTTP / SOCKS5"]
  SB -->|聚合| Pool["聚合通道"]
  SB -->|指定出口| Fixed["指定网卡或网卡组"]
  SB -->|direct| Direct["普通直连 · 系统路由"]
  SB -->|system-direct| System["自进程等旁路 · 物理绑定"]
  In --> Pool
  Pool --> Choose["候选过滤与选路"]
  Fixed --> Choose
  Choose --> Dial["双栈绑定与建连"]
  Dial --> Transfer["TCP / UDP 传输"]
  Transfer --> Stats["分通道计数"]
```

| 模块 | 运行规则 |
| --- | --- |
| 入口与路由 | 代理模式分别处理 HTTP、SOCKS5 和 UDP 语义，按设置选择是否接管系统代理。TUN 模式由受监督的 sing-box 按规则分流。按实际通道定义区分聚合、网卡组、具体网卡和直连，不能把代理模式误报为 TUN 分流生效。`direct` 不指名网卡，`system-direct` 为自进程等旁路绑定物理接口，二者不能混用 |
| 调度 | 只在新建流或明确允许重选时取不可变策略快照。先筛选通道、地址族、可用绑定、健康和域名隔离，再执行轮询、权重、自适应吞吐或低延迟策略。候选为空时返回结构化原因 |
| 连接与资源 | TCP 保持原连接，UDP 保留已建立的会话绑定，低延迟策略沿用有证据的重选例外。旧绑定退出候选后继续服务原有流。按实际引用释放，旧代次完成事件不能扣减新绑定 |
| 双栈与 WFP | 启动和热更新使用同一个绑定转换。先准备新旧并集和过滤规则，确认后原子发布新调度快照，最后回收无引用的资源。失败时旧规则仍须可用。区分 IPv4、IPv6、DNS64/NAT64 的路由与健康证据 |
| DNS | Agent 决定出口策略和允许的兼容回退，Core 管理解析、缓存、上游和按绑定隔离的健康状态。区分自动、指定、跟随系统，系统默认取接管前的物理路由。指定出口不暗换，DoT 或用户强制的加密策略不得静默降为明文 |
| Steam 优选 | 在合适的连接建立时选择性参与，扩展拥有候选、首包、背压、失败归因和计数。关闭时普通转发不发起额外探测。已建立的连接不中断，扩展清理或统计失败不能阻断普通转发 |
| 可观测性 | 收发路径只更新本地计数和必要的连接记录。分别统计引擎可见总量、聚合通道、指定出口和可观测直连，未经过引擎的流量不估算。不能把[含直连的总量](../../engine/internal/proxy/registry.go)当作聚合贡献 |

Core 复用[六态状态机](../../engine/internal/runtime/runtime.go)。[协议处理](../../engine/internal/server/server.go)校验请求和受信路径，[资源控制器](../../engine/internal/control/)负责代理池、TUN 代次、DNS 豁免、热调度和重试清理。网络事件携带资源事实和原因，是否重启由 Agent 结合用户意图决定。Core 在失去宿主时独立尝试清理所属资源。连接处理不需要逐包调用 Agent。

## 6. 横向能力

| 功能 | 常驻后台的处理方式 |
| --- | --- |
| 热点 | 仅在 TUN 确认可用后启动。[工作进程](../../desktop/internal/services/hotspot.go)的输入管道由 Agent 持有，固定本次 TUN GUID。区分热点开启、共享出口已验证、客户端联网。绝不自动改用物理出口 |
| 体检、NAT、MTU、WFP 维护 | 显式作业产生探测流量，提供进度和取消。需要停机的操作获取网络独占权后复核资源，状态未知时不执行。MTU 原值按接口身份独立保存，退出聚合不撤销用户主动保存的永久修改 |
| 规则和订阅 | 下载、解析、编译在网络执行权之外有界运行，带版本提交。原子替换和失败恢复由发布器管理。订阅失败保留最后有效规则，配置和生效状态分别报告 |
| 域名隔离 | Core 负责实时决策，Agent 持久化和管理用户编辑。采样发出前记录隔离版本，删除后到达的旧样本不得恢复条目 |
| 自动化 | UI、CLI、可选 MCP 都直接使用 Agent 定义的业务命令，按来源缩小权限。CLI 可独立完成查询和申请变更，MCP 与 CLI 互不依赖。Agent 只提供通用授权和操作记录，无模型配置、聊天、助手、工具循环或内置 MCP 服务 |
| 诊断日志 | Agent 单写、轮换和脱敏。Core 传递结构化日志，UI 分段导出。记录操作、阶段、耗时、失败原因和清理结果，不记录密码、API 密钥、令牌或完整敏感连接信息 |
| 更新 | 下载与验证属于后台。安装需要显式触发并进入维护状态。UI 断开不等于用户批准安装，文件替换由独立安装事务处理 |

以上能力都按[通信与恢复契约](backend-control.md)实现。网络资源的判断以实时核对为准，展示数据不具备操作授权。

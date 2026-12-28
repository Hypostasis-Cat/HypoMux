# Windows CLI 验收记录（2026-12-28）

本轮实机检查覆盖合并前[命令行手册](../../desktop/cmd/hypomux-cli/README.md)中的 34 个命令入口，含别名。后续合入的离线 `commands` 由命令目录测试单独覆盖。已安装版本缺少新增命令。实机检查使用项目单独构建的测试程序、Core 和临时配置，未替换安装文件。命令解析、角色权限、确认及回执另做隔离联调。

## 本机网络

| 项目 | 结果 | 证据和边界 |
| --- | --- | --- |
| Windows 热点启停 | 通过 | 有线物理出口，空闲无线网卡发射。独立 Core 启动真实 TUN，复用 CLI 确认后的 `PrepareSharing`、`ApplySharing`。工作进程报告 `running`，本地 IPv4 网关就绪。停止后 Windows 确认关闭，原热点配置和节能选项恢复，TUN 清理完成，默认路由与启动前相同 |
| 热点共享出口 | 未验证 | `sharing_verified=false`，客户端数为 0。未验证终端 DHCP、DNS、上网或聚合吞吐。本轮采样发生在新增 `sharing_check` 之前，无法回推具体原因 |
| IPv4 NAT | 探测成功，完整分类未确定 | 物理网卡经 `RunApprovedNAT` 访问内置 STUN，CLI 角色读取 `nat.summary`。约 7.6 秒，已收到映射地址。`mapping=address_port_dependent`，`filtering=inconclusive`，`host_firewall_limited=true`。未更改防火墙或添加入站规则 |
| IPv6、本机代理及预检 | 通过 | Windows ICMPv6 回环、真实 Core IPv6 SOCKS/TLS 换绑、手动代理 HTTP 和 SOCKS5、DNS 出口读取、只读 TUN 预检、无 TUN 时拒绝开启热点均通过。未验证公网 IPv6 可达性 |

最后复查没有活动的热点虚拟网卡或测试 TUN，原有第三方隧道仍运行。系统代理开关与测试前同为关闭。Windows 移动热点服务已停，共享服务 `SharedAccess` 仍运行，保留 Windows 的服务管理状态。没有对其他应用、系统服务或持久配置执行恢复写入。

## 隔离回归

- CLI、Agent、权限、会话、配置、协议等 18 个包通过 355 项，服务和 Core 客户端相关检查通过 128 项，均含子用例。Windows 原生检查单独统计。沙箱内 CIM 访问受限的用例在宿主机复验通过。
- 命令帮助和 PowerShell 示例语法检查通过。CLI、Agent、UI、MCP 和 Core 构建通过，`go vet`、依赖边界和版本一致性检查通过。
- CLI 联调调用实际参数解析与 Agent 路由。测试替身提供本机确认和网卡清单，代理转发使用真实 Core 和回环地址。另用替身验证热点、体检和 NAT 的命令投递、撤销授权、拒绝、重复启动、旧会话停止保护和回执脱敏。没有通过旧安装目录中的 CLI 操作真实热点。
- 物理测试在诊断展示及会话保护补丁前完成。补丁后仅使用隔离、本机回环和只读检查，不再次接管系统网络。

## 重测条件

[物理热点测试](../../desktop/internal/services/hotspot_physical_windows_test.go)默认跳过。需单独编译 Windows 服务测试程序，在其同级 `bin` 目录准备配套 Core 和项目捆绑的运行时，经用户授权提升后仅运行 `TestWindowsPhysicalHotspot`，显式指定 `-hypomux.hotspot-uplink`。测试会临时修改系统路由，需要空闲无线网卡且不能有既有 TUN 或共享。自动生成临时凭据，不记录密码和网关地址。

[物理 NAT 测试](../../desktop/internal/agent/automation_live_windows_test.go)默认跳过。仅在明确允许公网探测时设置 `HYPOMUX_RUN_NAT_TEST=1`、`HYPOMUX_NETWORK_TEST_ADAPTER`，单独运行 `TestWindowsPhysicalNATSummary`。测试通过说明检测和摘要链路一致，判断类型仍需检查 `state`。两项均无须公网 IPv6。

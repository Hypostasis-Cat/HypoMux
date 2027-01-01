# HypoMux 文档

仓库入口、现行工具版本与验证命令见 [开发与验收指南](../GUIDE.md)。

## 发布与版本

- [3.0 RC1 验收记录](validation/3.0-rc1-2026-12-29.md)汇总 Wails 与 sing-box 升级复验、IPv6、断线恢复、窗口重开、升级回滚及正式发布前的实机清单。
- [版本与发布渠道](RELEASE_VERSIONING.md)：正式版、Beta / RC、版本同步命令与更新渠道选择。

## 功能说明

- [热点聚合](AGGREGATION_HOTSPOT.md)：移动热点下的多网卡聚合行为与限制。
- [MTU 检测](MTU_DETECTION.md)：MTU 探测流程与恢复动作。
- [支持与诊断工具](../tools/support/README.md)：安装诊断、网络诊断与升级修复脚本的用法。

## 方案与验证

- [单连接多路径传输与自托管服务端](architecture/multipath/README.md) 提供[自适应调度与桌面实验](architecture/multipath/adaptive.md)、[双端原型与复测方法](architecture/multipath/lab.md)、[家庭节点双网卡实测](architecture/multipath/home-results.md)和[受控回环记录](architecture/multipath/lab-results.md)，设计分册涵盖 Windows 与 sing-box 接入、双向调度、节点部署、单流验收和[多服务器与网卡绑定](architecture/multipath/multi-server.md)。
- [桌面交互与验证](architecture/frontend-redesign.md) 记录窗口行为、数据来源和交互检查项。
- [后端架构设计](architecture/backend-redesign.md) 描述独立后台 Agent、桌面界面、CLI 和 Core 的分工。[可选 MCP](../desktop/cmd/hypomux-mcp/README.md)提供只读工具。
- [后台控制接口与故障处理](architecture/backend-control.md) 定义授权、重连和网络生命周期。[配置迁移、发布与架构验收](architecture/backend-migration.md) 列出升级、回滚和测试条件。
- [Agent 与桌面端验收记录](validation/agent-desktop-2026-12-21.md)列出多网卡、背景、清理重试和实机验证的范围。[本机控制协议](../protocol/control/README.md)记录当前可用的角色和方法。
- [配置、分流、更新与重连回归](validation/backend-completion-2026-12-21.md)记录新版架构边界、热点重启复现、6 项 IPv6 复测与当前限制。
- [独立 Agent 重构修复复测](validation/refactor-fixes-2026-12-21.md)记录安装中断、配置只读恢复、启动取消、网卡确认和采样的验证范围。
- [重构复查与验证边界](validation/refactor-audit-2026-12-21.md)记录真实 Core 回环传输、客户端重连、配置冲突、恢复保护、[托盘菜单预览](validation/refactor-audit-2026-12-21.md#托盘菜单)、常驻路径基准和发布前待验项目。
- [IPv6 适配与验收](ipv6-adaptation-plan.md)：双栈、IPv6-only、DNS64/NAT64、测试证据与实机验收条件。
- [网卡新连接调度优化方案](architecture/adapter-health-optimization.md) 说明如何合并并发失败、区分 IPv4 和 IPv6 故障、恢复新连接分配并验证聚合性能。
- [算法与性能优化方案](algorithm-performance-plan.md)：分阶段路线、第一阶段实现与微基准结果。
- [Steam 下载节点优选](steam-cdn-optimization.md)：双模式实现方案、开关行为和验证结果。
- 其余 `steam-*`、`*_2026-*` 等文件记录各阶段的方案与评审结果。

## 目录

- `architecture/` 收录 Engine、TUN、DNS、双栈出口与 Windows 资格验证的架构记录。
- `migration/` 保存早期 Wails 客户端的功能清单、迁移计划、UI 对照矩阵与变更记录。文中的组件和布局仅供历史查阅。
- `validation/` 收录 Wails 各批次验证报告及截图证据（`wails/`），以及安装器、更新器、IPv6 与发布评审记录。
- [旧版内置助手存档](archive/assistant/README.md) 保存旧版本的功能说明、皮肤规范和示例。

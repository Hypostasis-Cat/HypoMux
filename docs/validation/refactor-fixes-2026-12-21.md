# 独立 Agent 重构修复复测

2026-12-21，Windows amd64，Go 1.26.12。基于 `refactor/independent-agent-desktop` 的工作树。已同步本地 `origin/main` 的 UDP 兼容性修复和两个 Go 模块的依赖更新。以下为本轮复测，早前记录见[后端验收](backend-completion-2026-12-21.md)。

## 回归结果

| 范围 | 通过 | 跳过 | 失败 |
| --- | ---: | ---: | ---: |
| React，60 个文件 | 458 | 0 | 0 |
| 桌面正式 Go 包 | 711 | 5 | 0 |
| Core 全部 Go 包 | 349 | 6 | 0 |
| 合计 | **1,518** | **11** | **0** |

Go 按包名与顶层测试名去重。两个模块用 `-race` 复跑，最终通过与跳过的用例清单分别和普通回归一致，表中只统计一次。桌面包范围依照[桌面开发说明](../../desktop/README.md)，不含本地临时演示程序。

前端样式检查、TypeScript 与生产构建、两个模块的 `go vet` 和 `go mod verify`、版本检查、差异格式检查均通过。Agent、UI、CLI、Core 和可选 MCP 均可编译。独立进程检查了 CLI 帮助、Core 版本命令及 MCP 标准输入输出握手和只读工具清单。本轮未打包或签名发布，签名校验用例使用已有的 2.8.0 安装包。

## 验证范围

| 场景 | 验证结果 |
| --- | --- |
| UDP 关联 | [回环用例](../../engine/internal/proxy/udp_test.go)覆盖原始请求、IPv4 控制连接带 `[::1]:0` 提示和不匹配地址。 |
| 安装与卸载 | [事务测试](../../desktop/internal/setup/transaction_test.go)覆盖未完成标记和恢复，[自启测试](../../desktop/internal/setup/autostart_windows_test.go)覆盖写入失败与撤销。[NSIS 测试](../../desktop/installer_recovery_windows_test.go)用占位载荷编译用户和机器安装脚本，单独执行卸载恢复片段，注入成功、失败、超时及 Core 缺失。 |
| 配置保护 | [只读测试](../../desktop/internal/agent/recovery_test.go)确认损坏原文件保持不变、网络操作受阻、修复后可重开。[迁移测试](../../desktop/internal/config/settings_migration_test.go)区分自动升级和手动导入，检查关窗偏好及提示状态。 |
| 取消与确认 | [启动预检](../../desktop/internal/services/engine_preflight_test.go)验证停止可以中断慢检查，继续执行前会重新核对输入。[设备确认](../../desktop/internal/services/consent_test.go)验证旧确认不会用于已变化的网卡，也不会清除自动恢复意图。 |
| 桌面与托盘 | [托盘](../../desktop/internal/tray/tray_test.go)与[首页](../../desktop/frontend/src/pages/HomePage.test.tsx)覆盖系统代理、本地端口和等待网络等状态。热点保存测试等待异步设置加载完成。 |
| 采样 | [虚拟时钟测试](../../desktop/internal/observe/store_test.go)验证无订阅时每两秒采样，有订阅时每秒采样，多个客户端共享同一生产者，生命周期变更可立即刷新。 |
| 并发清理 | 原 Steam 观察器测试重复注册关闭回调，测试与清理回调反向加锁，曾在并行回归中超时。修正后用[实际注册逻辑](../../engine/internal/proxy/steam_observer_test.go)验证已取消的上下文只释放一次观察器名额，竞态检测连续 300 轮通过，相关测试组连续 65 轮通过。 |

## 仍需实机验收

本轮使用独立数据目录，运行了真实 Core 回环测试、只读 Windows 检查以及离线 TUN 配置准备。11 项环境相关用例跳过，涉及受信任的已安装服务、符号链接权限、实际系统代理、主动网卡诊断、物理 IPv6 换址、三项 WFP 检查和公网 IPv6、IPv6 UDP、NAT64。

发布前按[系统验收矩阵](../architecture/backend-migration.md)在可恢复的 Windows 环境复核真实接管和热点、用户切换、睡眠唤醒、无 WebView2、托盘及强退 UI 后的传输连续性、签名升级、断电恢复和卸载。采样次数测试不能证明整机 CPU、内存、吞吐或尾延迟的改善，仍需在同机同流量条件下比较。

---
name: hypomux-development
description: 在 HypoMux 仓库中定位和验证桌面 UI、Windows 后台 Agent、Go Core、控制协议或安装更新改动。用于从干净检出开始开发、复现故障或选择适当的测试范围。
---

# 开发与验证 HypoMux

1. 先根据改动定位状态所有者。界面交互从 `desktop/frontend/src` 查起，后台会话与配置从 `desktop/internal/agent` 和 `desktop/internal/services` 查起，数据转发与网卡调度从 `engine/internal` 查起。具体入口及验证范围见 [GUIDE.md](GUIDE.md)。
2. 从仓库根目录运行 `pwsh -NoProfile -File ./Verify.ps1 -Scope <范围>`。界面改动按需使用 `Frontend` 和 `Browser`，Core 改动用 `Core`，后台与 Core 的联调用 `Desktop`，安装更新用 `Installer`。跨模块改动可先跑默认 `Check`，需要对齐桌面 PR 构建时用 `All`。
3. 涉及 IPC 时沿调用从前端 `platform/services.ts`、Go `ui.Bridge` 和后台路由找到相应契约。更新 [控制协议](protocol/control/manifest.json) 或 [Core 协议](protocol/v1/manifest.json) 涉及的测试，并核对兼容字段及能力协商。联调时使用同一提交构建的相关进程。
4. 根据测试结果判断覆盖范围。浏览器夹具覆盖模拟交互，真实 Core 回环覆盖协议及本地传输，NSIS 夹具覆盖编译和模拟分支。实际网卡、TUN/WFP、原生窗口和签名包升级见 [Windows 验收矩阵](docs/architecture/backend-migration.md#3-验收矩阵)。交付时说明跳过项及原因。

处理官网任务时按 [子模块说明](GUIDE.md#官网子模块) 获取源码。桌面验证可以在空的 `website/` 下运行。

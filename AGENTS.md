# HypoMux 仓库指引

先读 [SKILL.md](SKILL.md) 选择工作路径。环境、验证命令与模块入口见 [GUIDE.md](GUIDE.md)。

- `desktop/` 和 `engine/` 是两个 Go 模块。根目录运行 `pwsh -NoProfile -File ./Verify.ps1`。针对单个模块使用 `-Scope` 或 `go -C <模块>`。
- 全量桌面 Go 检查会嵌入 `desktop/frontend/dist`。`-Scope Desktop` 会先按锁文件安装依赖、构建前端，再构建测试用 Core。
- 修改跨进程字段时，核对 [后台控制协议](protocol/control/README.md) 或 [Core 协议](protocol/v1/README.md) 的清单、版本能力和契约测试。前端通过 `src/platform` 调用服务，后台 Agent 持有配置和网络会话。
- 自动化使用 [HypoMux CLI](desktop/cmd/hypomux-cli/README.md)。用 `commands --json` 获取参数数组和权限要求，用 `capabilities --json` 核对当前后台能力。写操作先保存实例 ID 和操作 ID，中断后查询原回执。监视可用 `--count` 或 `--duration` 限定，通过 `-Scope CLI` 验证命令行和控制协议契约。
- 浏览器预览使用 `?fixture=design`，完整离线交互验收使用 `-Scope Browser`。原生窗口、系统网络接管和真实安装升级使用 [实机验收矩阵](docs/architecture/backend-migration.md#3-验收矩阵)。
- 交付时报告通过、失败和跳过的检查。真实 Core 回环探测与 Windows 实机验收分别记录。

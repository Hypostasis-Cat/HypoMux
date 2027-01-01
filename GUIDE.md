# HypoMux 开发与验收指南

[SKILL.md](SKILL.md) 提供 Agent 的任务入口。本文包含环境、代码地图和验证命令。

## 开发环境

常规桌面开发使用 Windows 10/11 和 PowerShell 7。工具版本来源如下。

| 工具 | 版本来源 |
| --- | --- |
| Go | [engine/go.mod](engine/go.mod) 与 [desktop/go.mod](desktop/go.mod) 的 `toolchain` |
| Node.js | [.node-version](.node-version) 指定 22 系列。桌面前端的 jsdom 31 和 Stylelint 18 要求至少 22.22.2 |
| pnpm | [前端 package.json](desktop/frontend/package.json) 的 `packageManager` |
| Wails CLI | [桌面 Go 模块](desktop/go.mod) 指定的 Wails 版本，供原生开发与打包使用 |
| NSIS | [桌面 CI](.github/workflows/build.yml) 指定的版本，供安装器编译与回归夹具使用 |
| Microsoft Edge | `Browser` 和 `All` 使用本机 Edge 的无头模式。Playwright 随前端锁文件安装 |

验证脚本会优先使用 `PATH` 上的固定版本 pnpm。找不到该版本时，通过 npm 将它安装到仓库的 `.tools/verify/`，并仅为本次运行加入 `PATH`。直接运行 `pnpm` 命令或原生开发时，可在仓库根目录按清单手动准备工具。

`Installer` 和 `All` 同样会核对 Wails CLI 与 `desktop/go.mod` 中的版本。缺少对应版本时，会通过 Go 安装到 `.tools/verify/` 并用于本次打包。

```powershell
$manager = (Get-Content -Raw desktop/frontend/package.json | ConvertFrom-Json).packageManager
npm install --global $manager
$wailsVersion = go -C desktop list -mod=readonly -m -f '{{.Version}}' github.com/wailsapp/wails/v3
go install "github.com/wailsapp/wails/v3/cmd/wails3@$wailsVersion"
```

如已有其他版本 pnpm 生成的 `node_modules`，用当前清单版本在交互终端重装依赖，或使用干净工作树。NSIS 可通过 `PATH` 发现，也可把 `MAKENSIS` 指向 `makensis.exe`。随仓库提供的 `sing-box.exe` 和 `wintun.dll` 见 [运行时说明](bin/README.md)。

## 选择验证范围

从仓库根目录运行。默认 `Check` 适合日常提交，`All` 对应桌面 CI 的测试和未签名打包步骤。

```powershell
pwsh -NoProfile -File ./Verify.ps1
pwsh -NoProfile -File ./Verify.ps1 -Scope CLI
pwsh -NoProfile -File ./Verify.ps1 -Scope Browser
pwsh -NoProfile -File ./Verify.ps1 -Scope All
```

| 范围 | 验证内容 |
| --- | --- |
| `CLI` | 命令行、MCP、发布工具、Agent 角色和协议契约测试。仅需要 Go |
| `Frontend` | 冻结锁文件安装、CSS 检查、Vitest、TypeScript 和生产构建 |
| `Core` | `engine` 的 Go 格式、依赖、测试、vet 和可执行文件构建 |
| `Desktop` | 生成前端 `dist`，构建测试用 Core，再检查 `desktop` Go 模块。真实 Core 的握手、代理遥测及 TUN 池回环可随套件运行 |
| `Browser` | 构建隔离的 Vite 夹具，通过 Edge 执行离线交互回归 |
| `Installer` | Wails/NSIS 未签名打包、NSIS 夹具、原生安装更新助手和打包后的 CLI 端到端检查 |
| `Check` | `Frontend`、`Core` 和 `Desktop`。具备 NSIS 时也会运行桌面 Go 套件中的安装器夹具 |
| `All` | `Check`、`Browser` 与 `Installer` |

Go 套件会输出通过、失败和跳过的用例数，包含子用例，并逐条列出跳过原因。桌面测试与 vet 共用项目的包清单，临时 `build/tray-review` 程序可以保留在原位。`Verify.ps1` 自行编译测试用 Core，并为本次桌面测试设置 `HYPOMUX_ENGINE_PATH` 与 `HYPOMUX_TEST_ENGINE_PATH`。`Installer` 和 `All` 在打包后必须通过原生助手和 CLI 端到端检查。CLI 夹具需要当前 Windows 用户的 Agent 管道空闲，请在隔离的测试会话运行。构建产物写入 `desktop/frontend/dist`、`.cache/verify`、`.cache/desktop-fixture` 或 `desktop/bin`。

Core 会先探测主机的 IPv6 UDP 回环，再运行依赖它的集成用例。主机探测失败时会记录跳过原因。CI 设置 `HYPOMUX_REQUIRE_IPV6_UDP_LOOPBACK=1`，要求这些用例完成实际验证。

可视调试时从根目录运行 `pnpm --dir desktop/frontend dev`，在本地地址附加 `/?fixture=design`。网卡数量、重连、TUN 和更新场景的参数见 [桌面预览说明](desktop/README.md#开发)。原生开发在 `desktop/` 中运行 `wails3 task dev`。

## 代码地图

| 工作 | 入口 |
| --- | --- |
| React 页面、外观、状态与语言 | [前端源码](desktop/frontend/src/)、[平台服务](desktop/frontend/src/platform/services.ts)、[模拟预览](desktop/frontend/src/preview/) |
| Wails 窗口、后台启动和控制层 | [UI 入口](desktop/cmd/hypomux-ui/main.go)、[后台入口](desktop/main.go)、[后台路由](desktop/internal/agent/)、[本地控制协议](protocol/control/README.md) |
| 配置、会话、网络恢复和系统代理 | [config](desktop/internal/config/)、[session](desktop/internal/session/)、[services](desktop/internal/services/)、[systemproxy](desktop/internal/systemproxy/) |
| DNS、代理、调度、TUN/WFP | [Core 入口](engine/cmd/hypomux-engine/main.go)、[控制器](engine/internal/control/)、[proxy](engine/internal/proxy/)、[DNS](engine/internal/dns/)、[TUN](engine/internal/tun/)、[WFP](engine/internal/wfp/)、[Core 协议](protocol/v1/README.md) |
| 安装、升级、诊断及发布 | [安装事务](desktop/internal/setup/)、[更新器](desktop/internal/update/)、[NSIS](desktop/build/windows/nsis/)、[支持工具](tools/support/README.md)、[发布版本](docs/RELEASE_VERSIONING.md) |
| 外部自动化 | [CLI 命令和 JSON 契约](desktop/cmd/hypomux-cli/README.md)、[随 CLI 分发的排障 Skill](desktop/cmd/hypomux-cli/skills/hypomux/SKILL.md)、[可选 MCP](desktop/cmd/hypomux-mcp/README.md)、[角色权限](protocol/control/README.md#权限与状态) |

[文档索引](docs/README.md) 可按主题查阅。核对当前实现时优先读上述入口和协议清单。`docs/migration/`、`docs/validation/` 和 `docs/archive/` 提供迁移背景与历史证据。

## 官网子模块

`website/` 指向独立的私有仓库。开发桌面端、Core 或网关时直接运行 `git clone https://github.com/Hypostasis-Cat/HypoMux.git`，省略 `--recurse-submodules`。如果递归克隆只在官网步骤报 `Repository not found`，可保留已检出的主仓库并直接运行验证，`website/` 可以为空。只有官网开发者才需要在有权限的 Git 会话中运行 `git submodule update --init -- website`。

## 实机验收和发布

常规验证使用模拟数据、临时目录和本机回环。实际网卡切换、系统代理、TUN/WFP、原生 WebView2、热点及安装升级，按 [Windows 验收矩阵](docs/architecture/backend-migration.md#3-验收矩阵) 在对应环境检查。未签名产物的路径为 `desktop/bin/hypomux-amd64-installer.exe`。签名及发布条件见 [构建工作流](.github/workflows/build.yml) 和 [发布文档](docs/RELEASE_VERSIONING.md)。

本机诊断优先使用 `hypomux-cli status --json` 或只读 MCP。外部工具受同目录、同用户会话和 Agent 授权约束。启停和调度写入走本机确认。涉及配置或网络状态时，优先经项目提供的接口和隔离夹具复现。

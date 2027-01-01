# 正式版、Beta 与 RC 发布

## 版本格式

- 正式版：`2.7.0`，Git 标签为 `v2.7.0`。
- Beta：`2.8.0-beta.1`、`2.8.0-beta.2`。
- RC：`2.8.0-rc.1`、`2.8.0-rc.2`。
- 同一基础版本按 `beta.2 < beta.10 < rc.1 < 正式版` 排序。

使用小写 `beta.N` / `rc.N`，序号从 1 开始，不接受 `beta1`、`bata1`、前导零或构建元数据后缀。三个基础版本段为 0–65535，预发布序号为 1–29999，以便映射 Windows 版本资源。

## 统一设置版本

在仓库根目录执行（只修改本地文件，不创建标签或发布）：

```powershell
go -C desktop run ./cmd/release-version -version 2.7.0 -write
# 后续预发布版本示例
go -C desktop run ./cmd/release-version -version 2.8.0-beta.1 -write
go -C desktop run ./cmd/release-version -check
```

`desktop/VERSION` 是本地版本源。命令同步前端展示、package.json、Core Taskfile、更新器、Wails 配置、Windows EXE / NSIS / MSIX 元数据。README 中面向公众的最新正式版标识由正式发布时维护，不随 Beta / RC 改动。

Windows 数字版本和产品展示版本分别生成。例如：

| 展示版本 | Windows 数字版本 |
| --- | --- |
| 2.8.0-beta.1 | 2.8.0.1 |
| 2.8.0-rc.1 | 2.8.0.30001 |
| 2.8.0 | 2.8.0.65535 |

这样安装包和 EXE 的版本资源保持纯数字，正式版排在同一基础版本的所有预发布版之后。不要手动修改生成的版本字段；重新生成 Wails build assets 后再执行版本同步命令。

## 更新签名环境

首次使用新版工作流前，由仓库管理员在 GitHub 的 **Settings → Environments** 设置 `release-signing`。单独在 YAML 中指定环境名不会启用审批。参见 [GitHub 环境保护说明](https://docs.github.com/en/actions/reference/workflows-and-actions/deployments-and-environments)。

1. 开启 **Required reviewers**，指定能够核对标签、提交和工作流的维护者。团队有独立审批人时启用 **Prevent self-review**，并按需禁用管理员绕过。将允许的部署来源限制为分支 `main` 和标签 `v*`。
2. 从安全备份把现有更新签名私钥写入该环境的 `RELEASE_MANIFEST_ED25519_PRIVATE_KEY`。请勿在仓库级或组织级创建这个同名密钥。工作流只在签名步骤将其映射到签名工具的 `UPDATE_MANIFEST_ED25519_PRIVATE_KEY` 环境变量。缺少密钥时签名会失败。
3. 合入新工作流后，从 `main` 运行 **Release Trust Smoke Test** 并指定已发布的标签。确认审批生效，签名与内置公钥匹配，两端渠道检查通过，再删除旧的仓库级 `UPDATE_MANIFEST_ED25519_PRIVATE_KEY`。GitHub 无法导出已有密钥的明文，迁移前应先核对备份。旧标签引用旧工作流，请使用新标签发布。
4. **Build Desktop** 的 `release` 任务也需审批。核对待发布标签指向经过审查的提交后再批准。普通 PR、未签名构建和版本校验不读取更新签名密钥。SignPath 的代码签名使用独立凭据。

更新第三方 Action 时，在上游仓库核对目标版本的完整提交 SHA，修改 `uses` 并同步行尾的版本注释。运行 `actionlint` 和桌面测试核对工作流。

## 发布步骤

1. 准备 `.github/release-notes/<完整标签>.md`，例如 `v2.8.0-beta.1.md`，内容不能为空；把代码和说明合入 main。
2. 在 main 上运行 **Create Release Tag**，填入完整标签。工作流先验证格式和发布说明，再同步 GitHub / CNB 标签。
3. 运行 **Build Desktop**，选择该标签，`signing_mode` 选择 `publish`。标签版本会在构建、测试、签名前注入所有产品版本字段，避免安装包文件名与内部版本不一致。
4. 发布验证成功后，工作流会[自动同步并核对官网](#同步并核对官网)。可从发布任务摘要查看官网部署进度。
5. 可用 **Release Trust Smoke Test** 指定同一标签，只读核对对应更新渠道和签名。

普通 main / PR 构建会校验 `VERSION` 和生成字段是否一致。发布 Beta / RC 仍使用正式代码签名；`test` signing mode 只是签名测试，不是预发布渠道。

`publish` 从同一个标签生成签名的 Windows 安装器、`HypoMux-Server-<版本>-linux-amd64.tar.gz`、`HypoMux-Server-<版本>-linux-arm64.tar.gz` 和 `SHA256SUMS.txt`。校验文件只覆盖两个 Linux 包。服务端版本写入二进制，可执行 `./hypomux-server version` 核对。仅在 GitHub 与 CNB 的四个附件分别下载比对通过后才更新 Windows 签名渠道。重跑只补缺失附件，同名内容不一致时停止，保留已发布文件。

桌面部署入口使用本机完整版本号选择标签。新建网关的命令带 `-client-version`，版本不一致会在初始化前停止。已有配对仍按原有协议验证。配对资料中的 `version` 表示授权格式，不能用来比较产品版本。服务端更新和回退步骤见[网关部署说明](architecture/multipath/deploy.md)。

签名构建依次提交后台、桌面界面、CLI、Core、卸载程序和安装包。NSIS 先用签名后的恢复组件生成卸载程序，等 SignPath 返回后再将签名文件原样打包。发布前会从最终安装包中提取 `uninstall.exe`，比对 SignPath 返回文件的 SHA-256，并对安装包与卸载程序分别执行发布者和签名验证。

更新清单签名由 `go -C desktop run ./cmd/update-manifest-sign` 生成。签名与清单使用不同路径。传入 `-verify-public-key` 时，工具先验证新签名，再替换输出文件。`-verify-only` 用于只读核对已有签名。

## 同步并核对官网

**Build Desktop** 在 `publish` 任务核对完 GitHub 和 CNB 的发布附件、更新清单和签名后，自动把完整标签发给[官网同步任务](https://github.com/Hypostasis-Cat/hypomux-web/actions/workflows/sync-changelog.yml)。正式版、Beta 和 RC 共用这一步，沿用本次发布的环境审批。普通构建和签名测试不会触发官网更新。

官网从公开的 GitHub Releases 读取已发布内容，等待目标安装包可见后生成中英文日志。有变化时，官网仓库会自动提交两份文件并触发 Cloudflare 部署。同步任务会核验两个语言版本的线上日志和下载链接。重复通知不会产生相同的提交。

**一次性配置**　在主仓库受保护的 `release-signing` 环境中设置 `WEBSITE_ACTIONS_TOKEN`。使用仅限 `Hypostasis-Cat/hypomux-web` 的细粒度令牌，授予 Actions 读写和默认的元数据读取权限。官网使用自己的 `GITHUB_TOKEN` 提交日志。更换凭据时，先替换环境密钥，验证能触发同步后再撤销旧令牌。

**故障恢复**　官网同步独立于软件发布。触发失败会在发布任务中显示警告，官网仍保留定时同步。需要重试时，在主仓库 `main` 运行 **Retry website sync** 并填写已发布的标签。此操作仅补发官网通知，不会重新签名、发版或发送 Discord 公告。

- 查看 [版本接口](https://hypomux.com/api/releases) 中对应渠道的标签。接口和静态页面分别更新，接口可能先返回新版。
- 核对[中文下载页](https://hypomux.com/download/)和[英文下载页](https://hypomux.com/en/download/)的安装包文件名、GitHub 和 CNB 链接，以及[中文更新日志](https://hypomux.com/changelog/)和[英文更新日志](https://hypomux.com/en/changelog/)的版本标题。检查页面原始 HTML，避免浏览器加载后的版本刷新掩盖旧页面。
- 主仓库的 `website` 子模块只记录开发快照。官网部署跟随网站仓库的 `main`，无需移动已发布的标签。

## 更新渠道

用户在 **设置 → 全局设置 → 更新渠道** 选择：

- **正式版**（默认）：只读取 `update-channel/latest.json`。
- **预览版（Beta / RC）**：同时读取正式渠道与 `update-channel-preview/latest.json`，选择版本最高的有效更新。

选择持久化保存，重启及升级后继续生效。安装了预发布版本也可以切回正式渠道；程序不会自动降级，等同版本或更高版本的正式版发布后再提示升级。预览渠道用户可以升级到正式版，且仍保留预览渠道偏好。

两个渠道使用同样的 Ed25519 清单验证、安装包 SHA-256 / 大小与 Authenticode 校验。正式渠道若误放预发布清单，客户端会拒绝该来源。首次预发布前预览渠道可能不存在，此时选择预览渠道仍可使用有效的正式渠道。

Beta / RC 的 GitHub 与 CNB Release 标为预发布，不设置为 latest，也不会覆盖正式渠道。旧版客户端继续读取原正式渠道，无需识别 beta / rc。首次参与测试的旧版用户需要先升级至含此功能的正式版，或手动安装新版预发布包。

发布流程在写入 Release 前检查目标渠道在 GitHub 和 CNB 的现有清单。发布版本必须更新，或与该版本已发布的清单逐字节一致。如果渠道在检查后变化，发布步骤会报错，下一次发布会重新检查两端。

桌面构建会扫描安装包随附的 TUN 可执行文件。二进制扫描命中公告时，PR 和未发布构建保留扫描结果，`publish` 在签名之前失败。升级随附运行时后需要重新检查该文件。

发布操作须使用包含这些工作流改动的新提交；旧标签仍会使用旧工作流。两个渠道共享应用、配置和服务身份，不支持同时安装稳定版与预览版两个实例。

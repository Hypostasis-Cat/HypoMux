# HypoMux

<p align="center">
  <img src="support/icon.ico" alt="HypoMux 图标" width="128" height="128"><br><br>
  <a href="README.md">简体中文</a> | <a href="README_EN.md">English</a>
</p>

<p align="center">
  <img src="https://img.shields.io/badge/Version-3.0.1-0078d4?style=flat-square" alt="Version 3.0.1">
  <img src="https://img.shields.io/badge/Core-Go-00ADD8?style=flat-square&logo=go&logoColor=white" alt="Go">
  <img src="https://img.shields.io/badge/Desktop-Wails%20v3-CB3837?style=flat-square" alt="Wails v3">
  <img src="https://img.shields.io/badge/UI-React%20%2B%20HeroUI-61DAFB?style=flat-square&logo=react&logoColor=black" alt="React and HeroUI">
  <img src="https://img.shields.io/badge/Platform-Windows%2010%20%2F%2011-0078D4?style=flat-square&logo=windows" alt="Windows 10 and 11">
</p>

HypoMux 是一款开源的 Windows 多网卡聚合与分流工具。下载 Steam 游戏或使用 IDM 时，它可以把多个连接分配到有线网络、Wi-Fi 和手机热点上，同时利用多条线路的带宽。本地聚合按连接分配流量，每条 TCP 连接使用一条线路。

[官网](https://hypomux.com/) · [使用文档](https://hypomux.com/docs/) · [常见问题](https://hypomux.com/faq/) · [Ko-fi 赞助](https://ko-fi.com/hypomux) · 商务合作 [business@hypomux.com](mailto:business@hypomux.com)

## 下载

**Windows 10 / 11**　[GitHub Releases](https://github.com/Hypostasis-Cat/HypoMux/releases/latest) · [腾讯 CNB 镜像](https://cnb.cool/Hypostasis-Cat/HypoMux/-/releases/latest)

下载最新版 `HypoMux_Setup_*.exe`，安装前确认[数字签名](#赞助方)的发布者为 **SignPath Foundation**。

**[3.0.1 正式版更新日志](.github/release-notes/v3.0.1.md)**　从 2.x、Beta 或 RC 升级时，请先备份配置并停止聚合，再运行完整安装包。本地聚合无需服务器。要让一条 TCP 连接或一个 UDP 会话同时使用多条线路，可部署与 Windows 客户端完整版本号一致的 [Linux 云端网关](docs/architecture/multipath/deploy.md)。

## 界面预览

<p align="center">
  <img src="assets/ui_idle_2.5.png" alt="HypoMux 默认桌面界面" width="49%">
  <img src="assets/paper_dark.png" alt="HypoMux 深色自定义主题" width="49%">
</p>

## 快速开始

新安装时，Windows 显示语言为中文的用户默认使用简体中文，其他用户默认使用英文。可在「设置 → 常规 → 软件语言」切换，后续启动会优先使用已保存的选择。启动聚合前，可在首页点击「快速开始」查看操作步骤。

1. 同时连接至少两条可用网络，例如有线宽带和手机 USB 网络共享。
2. 在首页刷新并勾选要聚合的网卡，运行「网络体检」确认各条线路可用。
3. 按下表选择模式，开启聚合后再开始下载。如果 Steam 已在运行，按提示重启它。
4. 用完后点击「停止聚合」或从托盘退出。默认情况下，关闭窗口后聚合仍会继续。

| 运行模式 | 适用场景 |
| --- | --- |
| 系统代理 | 适合 Steam、IDM 和浏览器等支持代理的应用。可使用 Windows 系统代理，也可手动配置 HTTP 或 SOCKS5 端口。 |
| 虚拟网卡 | 适合 WeGame 等不读取系统代理的应用。通过 Core 服务和虚拟网卡处理更广泛的 TCP/UDP 流量。 |

## 核心功能

- **多网卡调度**　为每条连接选择网卡，避开无法访问目标域名的线路。
- **[分流规则](https://hypomux.com/docs/routing)**　按进程、域名或 IP/CIDR 选择多卡聚合、直连或指定网卡。
- **[本机和局域网代理](desktop/README.md#本机和局域网代理)**　在「分流规则 → 代理服务器」中添加 SOCKS5 或 HTTP CONNECT 服务，再为手动规则选择代理，或在「设置 → 高级网络」指定默认代理，下次启动 TUN 时生效。「活动连接」可按代理名称搜索原进程和目标。SOCKS5 默认转发 TCP 和 UDP（含 QUIC），HTTP CONNECT 仅转发 TCP。「检测代理」可分别检查端口、HTTPS 和 UDP 回包。常用代理设置支持热更新，新连接使用新配置。
- **网络诊断**　实时查看各网卡速率、连接数和总吞吐量，检查延迟、抖动、丢包与 DNS。
- **加密 DNS**　支持 DoH 和自定义 DoT。DoT 查询失败时不会降级为明文 DNS。

## 使用须知

- 本地聚合时，各条线路沿用原有公网 IP。经网关或代理转发时，目标服务看到相应的出口 IP。聚合不保证降低延迟，竞技游戏、语音和会议建议设为直连。
- 避免多个程序同时接管系统代理或通过虚拟网卡接管默认路由。详见[兼容性说明](https://hypomux.com/docs/routing#第三方代理与加速器)。
- 桌面界面无需常驻管理员权限，Core 服务在本机处理网络流量。停止聚合时，HypoMux 会尝试恢复接管的网络设置，保留其他程序对系统代理的更改。若恢复失败，可在首页或托盘重试。
- HypoMux 不读取游戏内存、不注入 DLL，也不修改游戏私有协议数据包。使用时请遵守游戏平台和反作弊规则。
- 仅在自有或获授权的设备与网络上使用，不得绕过访问控制、安全措施或平台限制。

<details>
<summary>查看 IDM、Steam 和 WeGame 下载实测</summary>

截图来自早期版本，实际速度取决于网络线路、下载源、并发数、磁盘和 CPU。

| IDM 多线程下载 | Steam 游戏更新 |
| --- | --- |
| <img src="assets/screenshot_2.0_idm.png" alt="IDM 多网卡并发下载" width="420"> | <img src="assets/screenshot_steam.png" alt="Steam 多网卡并发更新" width="420"> |

| WeGame 游戏下载 | 任务管理器多网卡吞吐 |
| --- | --- |
| <img src="assets/screenshot_2.0_wegame.png" alt="WeGame 多网卡并发下载" width="420"> | <img src="assets/screenshot_taskmgr.png" alt="任务管理器多网卡吞吐" width="300"> |

</details>

想知道下载时两张网卡是否都在传输？在安装目录打开 PowerShell，运行 `.\hypomux-cli.exe traffic summary` 查看短时分卡汇总。`.\hypomux-cli.exe skill` 可导出 [AI 助手排障指南](desktop/cmd/hypomux-cli/skills/hypomux/SKILL.md)。旧版可用 `.\hypomux-cli.exe --help` 核对支持的命令，接入方法见 [CLI 说明](desktop/cmd/hypomux-cli/README.md#给-ai-助手接入-hypomux)。

开发指引见 [SKILL.md](SKILL.md) 和 [GUIDE.md](GUIDE.md)。

桌面端和 Core 只需普通的 `git clone`。请省略 `--recurse-submodules`，因为 [官网子模块](GUIDE.md#官网子模块) `website/` 使用私有仓库，未授权的递归克隆会在该步骤失败。安全问题请按 [SECURITY.md](SECURITY.md) 私下报告。

<details>
<summary>开发环境与构建命令</summary>

使用 Windows 10/11、PowerShell 7 及指南列出的 Go、Node.js 和 pnpm 版本。浏览器回归使用 Edge，原生打包需要 Wails CLI 和 NSIS。

当前随附 sing-box **1.14.13**（包含 gVisor 和依赖安全更新），来源与 SHA-256 校验信息见 [运行时说明](bin/README.md)。

```powershell
pwsh -NoProfile -File ./Verify.ps1
pwsh -NoProfile -File ./Verify.ps1 -Scope Browser
pwsh -NoProfile -File ./Verify.ps1 -Scope Installer

Set-Location desktop
wails3 task dev
```

完整发布流程以 [`.github/workflows/build.yml`](.github/workflows/build.yml) 为准。

</details>

## 致谢

<details>
<summary>开源依赖与用途</summary>

| 项目 | 在 HypoMux 中的用途 |
| --- | --- |
| [Wails](https://github.com/wailsapp/wails) | 桌面应用框架 |
| [sing-box](https://github.com/SagerNet/sing-box) | 虚拟网卡模式的 TUN 核心 |
| [Wintun](https://www.wintun.net/) | Windows 虚拟网卡驱动 |
| [gVisor](https://github.com/google/gvisor) | sing-box 使用的用户态网络栈 |
| [React](https://github.com/facebook/react) · [HeroUI](https://github.com/heroui-inc/heroui) · [Lucide](https://lucide.dev/) · [Motion](https://motion.dev/) | 桌面界面、图标与动效 |
| [pion/stun](https://github.com/pion/stun) | STUN 与 NAT 检测 |
| [go-winio](https://github.com/microsoft/go-winio) | Windows 命名管道通信 |
| [NSIS](https://nsis.sourceforge.io/) | Windows 安装程序 |

</details>

感谢所有为本项目贡献代码的开发者，欢迎提交 Pull Request：

<a href="https://github.com/Hypostasis-Cat/HypoMux/graphs/contributors">
  <img src="https://contrib.rocks/image?repo=Hypostasis-Cat/HypoMux" alt="HypoMux 贡献者" />
</a>

## 赞助方

<p>
  <a href="https://signpath.io/"><img src="support/SignPath/SignPath.png" alt="SignPath" height="38" /></a>
</p>

Windows 代码签名服务由 [SignPath.io](https://signpath.io/) 免费提供，证书由 [SignPath Foundation](https://signpath.org/) 颁发。

**代码签名政策（Code signing policy）**

- **发布**：官方安装包由本仓库的 GitHub Actions 构建并经 SignPath 签名，发布者应显示为 **SignPath Foundation**。GitHub Releases 是权威发布页，腾讯 CNB Release 是中国大陆官方镜像，两处分发同一安装包。自动更新通过独立的 signed update channel 分发，并校验 Ed25519 清单、安装包大小、SHA-256 与 Authenticode 签名。
- **提交者与审阅者**：[Hypostasis-Cat](https://github.com/Hypostasis-Cat)。非提交者发起的 Pull Request 须经其审阅后方可合并。
- **签名审批者**：[Hypostasis-Cat](https://github.com/Hypostasis-Cat)。每次生产环境签名请求都在 SignPath 中人工批准。
- **隐私政策**：HypoMux 不出售个人数据，也不默认上传遥测。程序只在用户或软件操作者请求相应功能时与其他网络系统通信：转发所选流量、检查更新、下载安装包和验证连通性。桌面端没有内置聊天或模型调用。[可选 MCP 工具](desktop/cmd/hypomux-mcp/README.md)只向调用它的外部客户端返回精简的状态与链路数据。诊断默认脱敏，但应用名称、网卡标识、规则匹配值和手动输入内容仍可能包含个人信息。详见 [本地控制协议与角色权限](protocol/control/README.md)。

## 支持项目

HypoMux 由在校学生在业余时间独立开发和维护，核心功能永久免费。如果它帮到了你，欢迎[通过 Ko-fi 请我喝杯咖啡](https://ko-fi.com/hypomux)，也可以用微信或支付宝扫码赞赏。感谢[赞助墙](https://hypomux.com/sponsor/wall/)上的每一位支持者。赞赏属于无偿赠予，不等同于商业定制，也不影响项目的开发方向。

<div align="center">
  <table>
    <tr>
      <td align="center" width="320">
        <img src="support/wei.png" alt="微信赞赏码" width="260" />
        <br />
        <sub>微信赞赏（请备注昵称，未备注则显示为匿名）</sub>
      </td>
      <td align="center" width="320">
        <img src="support/zhi.jpg" alt="支付宝赞赏码" width="260" />
        <br />
        <sub>支付宝赞赏（请备注昵称，未备注则显示为匿名）</sub>
      </td>
    </tr>
  </table>
</div>

## Star 历史

<a href="https://www.star-history.com/?repos=Hypostasis-Cat%2FHypoMux&type=date&legend=top-left">
 <picture>
   <source media="(prefers-color-scheme: dark)" srcset="https://api.star-history.com/chart?repos=Hypostasis-Cat/HypoMux&type=date&theme=dark&legend=top-left&sealed_token=TqDZoh8oANl5EOyQEV_OiCtR6pkXcRlH3EJEWuYR_VZq2Kuenl7rWWNzwKjvQjVFjahCDAL-e5Qcr0PqhEKIXMv1kyYwrH0xIWcn6A724P7r5jNz3Hqqg7XNtaPU3Rf2h4olUGuG0rLh54fUCS2zB_m5GSgH5uEP7jnJJQi7yxaGmGgC6JlI4M-hQiIC" />
   <source media="(prefers-color-scheme: light)" srcset="https://api.star-history.com/chart?repos=Hypostasis-Cat/HypoMux&type=date&legend=top-left&sealed_token=TqDZoh8oANl5EOyQEV_OiCtR6pkXcRlH3EJEWuYR_VZq2Kuenl7rWWNzwKjvQjVFjahCDAL-e5Qcr0PqhEKIXMv1kyYwrH0xIWcn6A724P7r5jNz3Hqqg7XNtaPU3Rf2h4olUGuG0rLh54fUCS2zB_m5GSgH5uEP7jnJJQi7yxaGmGgC6JlI4M-hQiIC" />
   <img alt="Star History Chart" src="https://api.star-history.com/chart?repos=Hypostasis-Cat/HypoMux&type=date&legend=top-left&sealed_token=TqDZoh8oANl5EOyQEV_OiCtR6pkXcRlH3EJEWuYR_VZq2Kuenl7rWWNzwKjvQjVFjahCDAL-e5Qcr0PqhEKIXMv1kyYwrH0xIWcn6A724P7r5jNz3Hqqg7XNtaPU3Rf2h4olUGuG0rLh54fUCS2zB_m5GSgH5uEP7jnJJQi7yxaGmGgC6JlI4M-hQiIC" />
 </picture>
</a>

## 开源协议

本项目基于 **AGPL-3.0** 开源协议，软件按“原样”提供，作者不承担因使用本工具导致的任何直接或间接损失。

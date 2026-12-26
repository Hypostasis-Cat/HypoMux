# HypoMux 支持与诊断工具

本目录收录随官方安装包分发的自助诊断与修复脚本。双击对应的 `.cmd` 启动器即可使用；所有脚本只读取本机信息或执行下述明确列出的修复动作。

## 入口

| 启动器 | 作用 | 是否需要管理员 |
| --- | --- | --- |
| `Start-HypoMux-Network-Diagnostics.cmd` | 采集网络与聚合运行诊断（网卡、路由、DNS、引擎日志摘要等），全程只读、不改动任何网络设置 | 否 |
| `Start-HypoMux-Install-Diagnostics.cmd` | 采集安装/升级事务诊断（SetupTransaction 报告、安装目录、服务状态），输出到 `%TEMP%` 下的独立报告目录 | 否 |
| `Start-HypoMux-Repair.cmd` | 打开检查与修复菜单。检查为只读，选择修复后会单独确认 | 检查否，修复是 |

## 各脚本说明

- `Collect-HypoMuxNetworkDiagnostics.ps1`：只读采集；输出自动脱敏（去除用户目录、URL 参数、疑似密钥/令牌与 Authorization 头），`settings.json` 按白名单字段复制并排除 AI 凭据与 sing-box 控制器密钥。采集结果用于附带在支持反馈中。
- `Collect-HypoMuxInstallDiagnostics.ps1`：只读采集安装事务与目录布局信息；`Test-HypoMuxNetworkDiagnostics.ps1` 是网络采集脚本的参数化自测（quoting 与超时路径）。
- `Repair-HypoMuxUpgrade.ps1`：
  - 默认显示菜单。`-Mode Check -InstallDir <安装路径> -NoPause` 可直接执行只读检查并返回退出码。普通用户无法读取进程路径时，报告会标明进程检查不完整、记录进程名和 PID，并继续检查。
  - `-Repair` 需 UAC 提权：仅停止可执行路径核实属于本安装目录的进程与 Core 服务，调用已验证 Authenticode 签名（SignPath Foundation）的恢复程序，并清除 Core 文件的只读属性后探测可写性。**不会**删除配置、重置网络或修改杀软设置。
  - 完整边界见脚本头部注释；中文使用说明见 [使用说明.txt](使用说明.txt) 与 [安装诊断说明.txt](安装诊断说明.txt)。

## 独立回环检查

在源码目录运行 `./tools/support/Test-HypoMuxIPv6Loopback.ps1` 可以对比 IPv4 和 IPv6 回环。脚本只访问本机 `127.0.0.1` 和 `::1`，不需要启动 HypoMux。它分别检查 ICMP、系统选源与绑定源地址的 TCP、UDP。加 `-AsJson` 输出结构化结果。任何探测失败时退出码为 1。

若 `listen` 成功、`connect` 返回 10013，请检查系统网络策略和当前虚拟网卡软件对 IPv6 回环的限制。单个错误码不能识别具体拦截方。请保留原有联网和防护设置，先在独立的测试环境中对照。

## 有线与 Wi-Fi 并行

若接上网线后 Wi-Fi 反复断开，先按时间核对 WLAN-AutoConfig 与 WCM 的事件，再从源码根目录运行 [Set-HypoMuxParallelConnections.ps1](Set-HypoMuxParallelConnections.ps1)。默认 `Status` 只读。驱动断开、无线认证超时和系统连接偏好需要分别排查。

```powershell
.\tools\support\Set-HypoMuxParallelConnections.ps1
.\tools\support\Set-HypoMuxParallelConnections.ps1 -Mode Allow -WhatIf
```

[Windows 并行连接策略](https://learn.microsoft.com/en-us/windows/client-management/mdm/policy-csp-admx-wcm#wcm_minimizeconnections)影响整台设备。允许并行连接可能让计费网络也保持在线。只有在确认本机需要这一行为时，才在管理员 PowerShell 中执行 `-Mode Allow`。脚本要求本机未加入域、使用未受管的默认设置且没有对应注册表值。它只新增 `fMinimizeConnections` 的 DWORD 0，不更改驱动或 Wi-Fi 配置文件。

恢复前确认此值由上面的操作创建，此后没有其他管理程序接管。先预览，再在管理员 PowerShell 中删除该值以恢复未配置状态。若策略已变化，请先核实来源。

```powershell
.\tools\support\Set-HypoMuxParallelConnections.ps1 -Mode Restore -WhatIf
.\tools\support\Set-HypoMuxParallelConnections.ps1 -Mode Restore
```

## 反馈

提交问题（GitHub Issues 或 CNB）时，请附上诊断脚本输出的报告目录/压缩包。报告已自动脱敏，但仍请自行确认其中不含你手动输入的敏感信息。

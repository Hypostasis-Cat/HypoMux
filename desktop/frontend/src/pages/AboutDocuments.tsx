import { ExternalLink } from "../components/ui/ExternalLink";
import { useI18n } from "../i18n/i18n";
import { productInfo } from "../product";
import interLicense from "../../Inter Font License.txt?raw";
import notoLicense from "../../Noto Sans SC License.txt?raw";

export function TermsOfUse() {
  const { locale, t } = useI18n();
  const en = locale === "en";
  return <>
    <h3>{t("about_notice_title")}</h3>
    <p>{t("about_notice_text")}</p>
    <h3>{en ? "Changes to Windows" : "Windows 网络设置"}</h3>
    <p>{en
      ? "Depending on the mode you choose, HypoMux can change the system proxy or network routes. Avoid running other tools that manage the same settings. Closing the window keeps aggregation running by default."
      : "启动聚合后，HypoMux 会根据所选模式调整系统代理或路由。请避免让多个工具同时接管这些设置。默认情况下，关闭窗口后聚合仍会在后台运行。"}</p>
    <p>{en
      ? "When you stop aggregation, HypoMux tries to restore the settings it changed. If recovery fails, retry from Home or the system tray."
      : "停止聚合时，HypoMux 会尝试恢复接管的网络设置。如果恢复失败，可在首页或系统托盘中重试。"}</p>
    <h3>{en ? "Performance and latency" : "速度与延迟"}</h3>
    <p>{en
      ? "Performance depends on your connections and the download source. Aggregation may increase latency. For competitive games, voice calls and meetings, use direct routing or pause aggregation."
      : "实际速度取决于网络线路和下载源。聚合不保证降低延迟，竞技游戏、语音和会议建议设为直连，或在使用时暂停聚合。"}</p>
    <h3>{en ? "License and warranty" : "许可与担保"}</h3>
    <p>{en
      ? "HypoMux is provided as is under the GNU AGPL-3.0. See “Open-source license” for the full terms, including the warranty and liability provisions."
      : "HypoMux 基于 GNU AGPL-3.0 开源，软件按原样提供。有关使用、修改、分发、担保和责任的完整条款，请查看「开源许可」。"}</p>
  </>;
}

export function PrivacyNotice() {
  const en = useI18n().locale === "en";
  return <>
    <h3>{en ? "Data and network requests" : "数据与网络请求"}</h3>
    <p>{en
      ? "HypoMux does not sell personal data or upload telemetry by default. Forwarding traffic, testing connectivity, checking for updates and downloading installers contact the relevant network services."
      : "HypoMux 不出售个人数据，默认不上传遥测数据。转发流量、检测连通性、检查更新和下载安装包时，程序会访问相应的网络服务。"}</p>
    <h3>{en ? "Local routing and gateways" : "本地分流与网关"}</h3>
    <p>{en
      ? "Local aggregation assigns connections to adapters on this computer. If you route traffic through a proxy or cloud gateway, that service forwards the selected traffic and the destination sees its exit IP address."
      : "本地聚合在这台电脑上为连接分配网卡。选择代理或云端网关后，匹配的流量会经该服务转发，目标服务看到的是相应的出口 IP 地址。"}</p>
    <h3>{en ? "Sharing diagnostics" : "分享诊断信息"}</h3>
    <p>{en
      ? "Diagnostics are redacted by default. App names, adapter identifiers, routing rules and text you enter may still contain personal information. Review logs and screenshots before posting an issue."
      : "诊断信息默认脱敏，但应用名称、网卡标识、分流规则和手动输入的内容仍可能包含个人信息。公开反馈问题前，请先检查日志和截图。"}</p>
    <h3>{en ? "Optional MCP tools" : "可选的 MCP 工具"}</h3>
    <p>{en
      ? "The desktop app has no built-in chat or model calls. If you use the optional MCP tools, the client that calls them receives a summary of status and link data."
      : "桌面端没有内置聊天或模型调用。使用可选的 MCP 工具时，发起调用的外部客户端会收到精简的状态与链路数据。"}</p>
  </>;
}

export function FontLicenses() {
  return <>
    <h3>Inter</h3>
    <pre lang="en">{interLicense.trim()}</pre>
    <h3>Noto Sans SC</h3>
    <pre lang="en">{notoLicense.trim()}</pre>
  </>;
}

export function CodeSigning() {
  const { locale, t } = useI18n();
  const en = locale === "en";
  return <>
    <h3>{t("about_signpath_title")}</h3>
    <p>
      <ExternalLink href="https://signpath.io/">SignPath.io</ExternalLink>
      {en ? " provides free Windows code signing. " : " 免费提供 Windows 代码签名服务。"}
      <ExternalLink href="https://signpath.org/">SignPath Foundation</ExternalLink>
      {en ? " issues the certificate. Thank you for supporting HypoMux and open-source software." : " 颁发签名证书。感谢他们对 HypoMux 与开源软件的支持。"}
    </p>
    <h3>{en ? "Verify the installer" : "核对安装包"}</h3>
    <p>
      {en
        ? "Official Windows releases are built with GitHub Actions and signed through SignPath. Download the installer from "
        : "官方 Windows 版本由本仓库的 GitHub Actions 构建，经 SignPath 签名。请从 "}
      <ExternalLink href={productInfo.releases}>GitHub Releases</ExternalLink>
      {en ? " or the " : " 或 "}
      <ExternalLink href="https://cnb.cool/Hypostasis-Cat/HypoMux/-/releases/latest">{en ? "CNB mirror" : "腾讯 CNB 镜像"}</ExternalLink>
      {en ? ". Confirm that the publisher is " : " 下载安装包，并确认发布者显示为 "}
      <strong>SignPath Foundation</strong>{en ? "." : "。"}
    </p>
  </>;
}

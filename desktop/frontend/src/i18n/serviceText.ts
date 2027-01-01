import type { Locale } from "./i18n";

// Some Agent responses only have a Chinese message. Translate at the point of
// display, keeping the original for diagnostics and error-code classification.
const instructions: [RegExp, string][] = [
  [/已回滚迁移结果/, "Previous settings restored. The original v2.x file is still available."],
  [/首次启动已迁移旧版配置，回滚将恢复默认设置/, "The old profile was imported at startup. Rolling back will restore the defaults."],
  [/已迁移旧版|旧版网络配置与分流规则已迁移/, "Legacy settings and rules were imported. The original file is unchanged."],
  [/检测到 HypoMux v2.x 配置/, "A HypoMux v2.x profile is available to import."],
  [/检测到 Steam 正在运行/, "Restart Steam so new downloads use the selected links."],
  [/未获得管理员权限|用户取消了管理员权限请求/, "Aggregation did not start. Approve the Windows permission prompt to use TUN."],
  [/管理员兼容模式已阻止系统代理接管/, "HypoMux could not verify the signed-in user. Turn off system proxy control to use local proxy ports."],
  [/TUN 预检结果无效|启动期间网络配置已更改/, "The network settings changed. Check your links and start again."],
  [/正在进行 TUN 启动检查/, "Startup checks are in progress. Wait for them to finish."],
  [/未选择活动网卡|至少选择一张|请选择一张拥有/, "Select an active adapter with a usable IP address."],
  [/使用相同的源 IP/, "Two adapters share a source IP. Select only one and rescan."],
  [/网卡当前不可用|请刷新网卡列表|扫描网络适配器失败/, "Check your connections and choose Rescan on Home."],
  [/上次网卡扫描尚未返回/, "The previous scan is still running. Wait for it to finish."],
  [/等待.*网卡.*恢复可用地址/, "Waiting for the selected adapters to get an IP address."],
  [/自动更新网卡绑定未完成|已暂缓重新绑定|重新绑定后仍检测到相同变化|已暂停自动重新绑定/, "Link updates are paused. Check your adapters and restart aggregation if needed."],
  [/全局默认规则引用了/, "Choose an available default exit in Settings → Advanced Network."],
  [/请先重试恢复网络设置|网络设置尚未恢复/, "Choose Retry cleanup on Home before starting again."],
  [/请先停止聚合/, "Stop aggregation and wait for network cleanup before trying again."],
  [/Core 不支持 DNS 优先级/, "Update the Core to use DNS priority settings."],
  [/当前 Core 不支持|当前 Core 要求/, "Update HypoMux Core to use the selected feature."],
  [/系统代理恢复助手意外退出/, "HypoMux restarted the system proxy recovery helper."],
  [/无法维持系统代理恢复保护/, "System proxy control was released. The local proxy ports still work."],
  [/TUN IPv6 地址配置失败/, "TUN could not configure IPv6. Only IPv4 traffic is using the tunnel."],
  [/兼容模式重启失败/, "Compatibility mode failed to restart. Check your connection and support logs."],
  [/兼容模式已生效.*热点/, "Compatibility mode is active. Check the hotspot in Tools before reconnecting."],
  [/暂缓兼容模式重启/, "The switch to compatibility mode was postponed."],
  [/WFP 严格路由不兼容/, "HypoMux restarted in TUN compatibility mode because strict routing was unavailable."],
  [/DoH 不兼容/, "DNS over HTTPS failed. HypoMux restarted using standard DNS."],
  [/域名隔离设置或记录同步失败/, "Domain isolation is out of sync. HypoMux will retry automatically."],
  [/后台已更换|后台已重启/, "The background service restarted. Refresh the current state before retrying."],
  [/设置文件已在程序外发生变化/, "The settings file changed outside HypoMux. Check the file and restart the app."],
  [/设置文件尚未成功加载|无法读取设置|读取设置失败/, "Check the settings file and restart HypoMux. Your file has not been overwritten."],
  [/SOCKS5 与 HTTP 端口不能相同/, "Choose different ports for SOCKS5 and HTTP."],
  [/端口必须在 1.*65534/, "Use a port number from 1 to 65534."],
  [/端口必须在 1.*65535|DoH 端口无效/, "Use a port number from 1 to 65535."],
  [/端口.*占用|地址已被使用/, "The port is already in use. Choose another port in Settings."],
  [/DNS 出口网卡|指定 DNS 出口/, "Select an available adapter for DNS in Settings."],
  [/DNS 设置无效|DNS 地址|解析器地址|DNS 服务器.*无效/, "Check the DNS addresses in Settings and save again."],
  [/网络体检已在运行|NAT 类型检测已在运行/, "A check is already running. Wait for it to finish or cancel it."],
  [/进程名不能为空/, "Enter an executable name without a path or colon."],
  [/请输入有效域名|域名(?:标签)?格式无效/, "Enter a domain without a protocol, port or path."],
  [/请输入有效 IP 或 CIDR/, "Enter a valid IP address or CIDR range."],
  [/相同类型和匹配值的规则已存在|当前规则中已存在/, "A matching rule already exists."],
  [/批量输入中存在重复项/, "This entry appears more than once."],
  [/未知出口通道|多路径目标与出口不符/, "Choose a valid exit for this rule."],
  [/热点会话已变化|热点发射网卡列表无效/, "The hotspot changed. Refresh the adapter list and try again."],
  [/热点控制进程|热点仍在运行或清理中/, "Check Mobile hotspot in Windows Settings before trying again."],
  [/热点.*仅支持 Windows/, "Mobile hotspot requires Windows 10 or 11."],
];

export const hasChineseText = (message: string) => /\p{Script=Han}/u.test(message);

export function englishInstruction(message: string) {
  if (!hasChineseText(message)) return undefined;
  return instructions.find(([pattern]) => pattern.test(message))?.[1];
}

// Only call this for service messages, never user-supplied names or paths.
export function serviceText(message: string, locale: Locale, fallback: string) {
  if (locale !== "en" || !hasChineseText(message)) return message;
  return englishInstruction(message) ?? fallback;
}

import type { Preferences } from "./usePreferences";
import { SettingGroup, SettingRow, SettingSwitch } from "./Fields";

type Props = Pick<Preferences["advanced"], "settings" | "text" | "loading" | "loadFailed" | "saving" | "patchAndSave">;

export function AutomationPreferences({ settings, text, loading, loadFailed, saving, patchAndSave }: Props) {
  const busy = loading || loadFailed || saving;
  const enabled = !settings.disable_external_control;
  const requests = [
    ["disable_cli_network", text("启停聚合", "Start and stop aggregation"),
      text("使用已保存的网络配置。停止会断开现有连接。", "Use the saved network plan. Stopping disconnects existing sessions.")],
    ["disable_cli_configure", text("修改聚合配置", "Change aggregation settings"),
      text("选择已授权的网卡，调整权重、调度策略或模式。", "Select approved adapters and change weights, scheduling or mode.")],
    ["disable_cli_probe", text("主动网络体检", "Network diagnostics"),
      text("通过已选网卡向内置目标发送探测。", "Probe built-in targets through selected adapters.")],
    ["disable_cli_nat", text("检测 NAT 类型", "Detect NAT type"),
      text("聚合停止后，通过一张已选网卡向内置 STUN 服务器发送 UDP 数据包。", "While aggregation is stopped, send UDP packets to built-in STUN servers on a selected adapter.")],
    ["disable_cli_hotspot", text("启停热点", "Start and stop the hotspot"),
      text("使用桌面保存的热点配置共享 TUN 出口。CLI 无法读取热点密码。", "Share the TUN connection using saved settings. The CLI cannot read the password.")],
  ] as const;
  return (
    <SettingGroup title={text("本地自动化", "Local automation")}>
      <SettingRow title={text("允许外部工具连接", "Allow external tools")}
        description={text(
          "CLI 和独立 MCP 可读取脱敏状态。下列操作仅限 CLI 申请，每次都需要你在本机确认。修改权限会取消待确认请求和进行中的 CLI 探测。",
          "CLI and MCP can read limited status. Only the CLI can request the actions below. Each needs local approval. Changing permissions cancels pending prompts and CLI probes.",
        )}>
        <SettingSwitch checked={enabled} disabled={busy}
          onChange={checked => void patchAndSave({ disable_external_control: !checked })} />
      </SettingRow>
      {requests.map(([key, title, description]) =>
        <SettingRow key={key} title={title} description={description}>
          <SettingSwitch checked={enabled && !settings[key]} disabled={busy || !enabled}
            onChange={checked => void patchAndSave({ [key]: !checked })} />
        </SettingRow>
      )}
    </SettingGroup>
  );
}

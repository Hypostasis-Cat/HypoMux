import { Button, Chip, Label, Meter, NumberField, Popover } from "@heroui/react";
import { Activity, Gamepad2, History, Info, SlidersHorizontal, Unplug } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import type { AdapterView, LinkUsage, LocalLink, LocalPolicy } from "../../platform/contracts";
import { InterfaceGlyph, interfaceKind } from "../home/InterfaceGlyph";
import { SettingRow, SettingSwitch } from "../ui/SettingRow";
import { Panel } from "../ui/Surfaces";

export function NumericSetting({label, value, max, disabled, onChange, placeholder = "0", unit}: {
  label: string; value?: number; max: number; disabled: boolean; onChange: (value: number) => void;
  placeholder?: string; unit?: string;
}) {
  return <NumberField value={value || NaN} isDisabled={disabled} minValue={0} maxValue={max}
    isWheelDisabled step={1} formatOptions={{useGrouping: false}}
    onChange={n => onChange(Number.isFinite(n) ? n : 0)}>
    <div className="policy-field-label">
      <Label>{label}</Label>
      {unit && <span className="policy-unit" aria-hidden="true">{unit}</span>}
    </div>
    <NumberField.Group>
      <NumberField.Input placeholder={placeholder} aria-description={unit} />
    </NumberField.Group>
  </NumberField>;
}

export function LinkIdentity({adapter, fallback}: {adapter?: AdapterView; fallback: string}) {
  const en = useI18n().locale === "en";
  return <div className="policy-device" data-kind={adapter && interfaceKind(adapter)}>
    <span className="device-symbol" aria-hidden="true">{adapter ? <InterfaceGlyph adapter={adapter} /> : <Unplug size={20} />}</span>
    <div>
      <strong>{adapter?.name ?? (en ? "Offline adapter" : "离线网卡")}</strong>
      <small data-copyable>{adapter ? adapter.address || adapter.source_ipv6 : fallback}</small>
    </div>
  </div>;
}

export function UsageSummary({usage, link}: {usage: LinkUsage; link?: LocalLink}) {
  const en = useI18n().locale === "en";
  const periods = [
    {label: en ? "Today" : "今日", used: usage.day_bytes / 1048576, limit: link?.daily_mib},
    {label: en ? "This month" : "本月", used: usage.month_bytes / 1048576, limit: link?.monthly_mib},
  ];
  const over = periods.some(({used, limit}) => limit && used >= limit);
  return <div className="policy-usage">
    {periods.map(({label, used, limit}) => (
      <div key={label}>
        <span>{label} <b>{used.toFixed(1)}</b> MiB</span>
        {!!limit && <Meter aria-label={label} size="sm" color={used >= limit ? "warning" : "accent"}
          value={Math.min(used, limit)} maxValue={limit} aria-valuetext={`${used.toFixed(1)} / ${limit} MiB`}>
          <Meter.Track><Meter.Fill /></Meter.Track>
        </Meter>}
      </div>
    ))}
    {over && <Chip size="sm" color="warning" variant="soft">{en ? "Limit reached" : "已达上限"}</Chip>}
  </div>;
}

export function SchedulingPreferences({data, locked, onChange}: {
  data: LocalPolicy; locked: boolean; onChange: (value: LocalPolicy) => void;
}) {
  const en = useI18n().locale === "en";
  const title = en ? "Scheduling preferences" : "调度偏好";
  return <Panel className="pref-list policy-preferences" aria-label={title}>
    <div className="policy-heading"><h2><SlidersHorizontal size={18} aria-hidden="true" />{title}</h2></div>
    <SettingRow title={en ? "Game mode" : "游戏优化"} icon={<Gamepad2 size={19} />}
      description={en
        ? "Prefer stable, low-latency links for game and voice UDP. Sends ICMP probes to destinations and reference hosts when enabled."
        : "游戏和语音 UDP 优先走低延迟、低抖动线路。启用后会向目标和参考地址发送 ICMP 探测。"}>
      <Popover>
        <Button isIconOnly size="sm" variant="ghost" className="policy-game-info" aria-label={en ? "About game mode" : "游戏优化说明"}>
          <Info size={15} aria-hidden="true" />
        </Button>
        <Popover.Content className="policy-game-help" placement="bottom end">
          <Popover.Dialog>
            <Popover.Heading>{en ? "How game mode selects a link" : "游戏优化如何选路"}</Popover.Heading>
            <p>{en ? "TUN is recommended. Game mode identifies aggregated UDP traffic by port. All TCP traffic and UDP ports 53 and 443 keep their usual routes."
              : "建议使用 TUN。按端口识别聚合的 UDP 流量，所有 TCP 流量及端口为 53、443 的 UDP 流量仍按原策略分配。"}</p>
            <p>{en ? "Healthy sessions stay on their link. Failover may require a reconnect."
              : "正常对局保持原线路，故障切换时可能需要重连。"}</p>
            {data.only_apps && <p>{en ? "Check that your game or voice app is on the app list."
              : "已开启仅聚合指定应用，请确认游戏或语音应用也在名单内。"}</p>}
          </Popover.Dialog>
        </Popover.Content>
      </Popover>
      <SettingSwitch disabled={locked} checked={!!data.game_mode} onChange={game_mode => onChange({...data, game_mode})} />
    </SettingRow>
    <SettingRow title={en ? "First download" : "首次下载选路"} icon={<Activity size={18} />}
      description={en
        ? "With two elastic links, verify the faster one first if reference speeds differ by 4× or more. Some connections may wait up to 200 ms. Turn off if speeds often reverse."
        : "双线路弹性聚合时，参考下行相差至少 4 倍会先验证快线，部分新连接最多等待 200 毫秒。快慢经常互换时建议关闭。"}>
      <SettingSwitch disabled={locked} checked={!data.disable_startup} onChange={enabled => onChange({...data, disable_startup: !enabled})} />
    </SettingRow>
    <SettingRow title={en ? "Reuse recent throughput" : "短时复用下载速度"} icon={<History size={18} />}
      description={en
        ? "With two elastic links of very different speeds, reuse the faster one for a minute. Leave off if speeds fluctuate, as a reversal can slow the download."
        : "双线路弹性聚合且速度相差明显时，1 分钟内再次下载会优先走上次的快线。快慢互换可能拖慢下载，网速波动大时建议关闭。"}>
      <SettingSwitch disabled={locked} checked={!!data.reuse_recent} onChange={reuse_recent => onChange({...data, reuse_recent})} />
    </SettingRow>
  </Panel>;
}

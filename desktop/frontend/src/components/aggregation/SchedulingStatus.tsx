import { Chip, Meter } from "@heroui/react";
import { Activity, Gamepad2 } from "lucide-react";
import { Panel } from "../ui/Surfaces";
import { useI18n } from "../../i18n/i18n";
import type { EngineSnapshot, AdapterView } from "../../platform/contracts";

const reasons: Record<string, [string, string]> = {
  "elastic-warmup": ["正在观察各线路起速，优先补齐空闲位置", "Observing link ramp-up and filling open slots"],
  "elastic-resume": ["正在用近期下载速度分配首批连接", "Using recent throughput for the first connections"],
  "elastic-refill": ["根据交付速度和在途下载分配新连接", "Placing new connections by delivery rate and active downloads"],
  "warming-up": ["正在采集下载样本", "Collecting download samples"],
  "adapting": ["根据近期速度调整分配比例", "Adjusting shares using recent throughput"],
  "throughput-guard": ["吞吐下降，暂时恢复均分", "Throughput fell. Using equal shares temporarily."],
  "insufficient-demand": ["有效下载样本不足，暂时均分", "Not enough download samples. Using equal shares."],
  "balanced": ["线路分配已平衡", "Link shares are balanced"],
};

const standbyReasons: Record<string, [string, string]> = {
  busy: ["按需待命，等待主线持续并发下载", "On standby until parallel downloads keep primary links busy"],
  backup: ["故障备用", "On standby for failover"],
  quota: ["用量已达上限", "Usage limit reached"],
  unavailable: ["暂不分配新连接", "Temporarily unavailable for new connections"],
};

type StatusProps = {snapshot: EngineSnapshot; adapters: AdapterView[]};

function GameStatus({snapshot, adapters}: StatusProps) {
  const en = useI18n().locale === "en";
  const active = (snapshot.adapters ?? []).filter(link => link.game_udp);
  return <Panel className="scheduling-status">
    <div className="policy-heading">
      <h2><Gamepad2 size={18} aria-hidden="true" />{en ? "Game mode · UDP" : "游戏优化 · UDP"}</h2>
    </div>
    {!active.length && <p>{en ? "Waiting for eligible UDP traffic." : "已开启，等待符合条件的 UDP 流量。"}</p>}
    {active.map(link => {
      const {target, reference, fallback} = link.game_udp!;
      const count = target + reference + fallback;
      return <div key={link.id} className="schedule-row schedule-udp">
        <strong>{adapters.find(a => a.id === link.id)?.name ?? link.id}</strong>
        <Chip variant="soft" size="sm" color="accent">{en ? `${count} UDP flows` : `${count} 条 UDP 流`}</Chip>
        <div className="schedule-probes">
          {target > 0 && <span>{en ? `Destination probes · ${target}` : `目标探测 ${target} 条`}</span>}
          {reference > 0 && <span>{en ? `Reference probes · ${reference}` : `参考估计 ${reference} 条`}</span>}
          {fallback > 0 && <span>{en ? `No comparable samples · ${fallback}` : `缺少可比样本 ${fallback} 条`}</span>}
        </div>
      </div>;
    })}
    {active.length > 0 && <p>{en ? "Counts reflect how each open flow chose its link. Probes do not measure in-game ping." : "按当前连接建立时的选路依据统计。探测延迟与游戏内延迟可能不同。"}</p>}
  </Panel>;
}

export function SchedulingStatus(props: StatusProps) {
  if (props.snapshot.stale) return null;
  return <>
    {props.snapshot.game_mode && <GameStatus {...props} />}
    <TCPStatus {...props} />
  </>;
}

function TCPStatus({ snapshot, adapters }: StatusProps) {
  const en = useI18n().locale === "en";
  const state = snapshot.scheduling_state;
  const links = (snapshot.adapters ?? []).filter(l => l.scheduling);
  if (!state || !reasons[state] || !links.length) return null;
  const available = links.filter(l => !l.quota && !l.scheduling?.activity?.standby).length;
  const summary = available === 0
    ? (en ? "No link can take new connections." : "暂无可接收新连接的线路。")
    : available === 1 && links.length > 1
      ? (en ? "One link is taking regular new connections." : "当前仅一条线路接收常规新连接。")
      : reasons[state][en ? 1 : 0];
  return <Panel className="scheduling-status">
    <div className="policy-heading">
      <h2><Activity size={18} aria-hidden="true" />{en ? "TCP scheduling" : "TCP 调度"}</h2>
      <p>{summary}</p>
    </div>
    {links.map(link => {
      const s = link.scheduling!;
      const age = s.sample_age_ms;
      const activity = s.activity;
      const standby = link.quota ? "quota" : activity?.standby;
      const name = adapters.find(a => a.id === link.id)?.name ?? link.id;
      const target = en ? "Target" : "目标份额";
      const share = !standby && available > 1 && s.allocation_share != null ? Math.round(100 * s.allocation_share) : null;
      return <div key={link.id} className="schedule-row">
        <strong>{name}</strong>
        <span className="schedule-rate">{(link.download_bps / 1048576).toFixed(2)} <small>MiB/s</small></span>
        <div className="schedule-counts">
          {activity
            ? <span>{en ? `${activity.downloading} downloading · ${activity.pending} connecting` : `${activity.downloading} 条下载中 · ${activity.pending} 条连接中`}</span>
            : <span>{s.active_downloads} {en ? "active / pending" : "条下载或待连接"}</span>}
          <small>{age < 0 ? (en ? "No sample" : "暂无样本") : en ? `Sample ${Math.floor(age / 1000)}s ago` : `样本距今 ${Math.floor(age / 1000)} 秒`}</small>
        </div>
        {share != null && <div className="schedule-share">
          <span>{target} {share}%</span>
          <Meter size="sm" aria-label={`${name} · ${target}`} value={share}>
            <Meter.Track><Meter.Fill /></Meter.Track>
          </Meter>
        </div>}
        {standby && <span className="schedule-standby" data-quota={!!link.quota}>{(standbyReasons[standby] ?? standbyReasons.unavailable)[en ? 1 : 0]}</span>}
        {!standby && activity?.no_reply && <span className="schedule-note">{en ? "Fewer connections to unresponsive destinations" : "暂时减少发往无响应目标的新连接"}</span>}
      </div>;
    })}
    <p>{en ? "Rates are measured traffic. Assignment targets only affect new connections." : "速率为实际转发量。调度只影响新连接，目标份额与实际流量占比可能不同。"}</p>
  </Panel>;
}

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

export function SchedulingStatus({ snapshot, adapters }: {snapshot: EngineSnapshot; adapters: AdapterView[]}) {
  const en = useI18n().locale === "en";
  const state = snapshot.scheduling_state;
  const links = (snapshot.adapters ?? []).filter(l => l.scheduling);
  if (!state || !reasons[state] || !links.length || snapshot.stale) return null;
  return <Panel className="scheduling-status">
    <h2>{en ? "TCP scheduling" : "TCP 调度"}</h2>
    <p>{reasons[state][en ? 1 : 0]}</p>
    {links.map(link => {
      const s = link.scheduling!;
      const age = s.sample_age_ms;
      return <div key={link.id} className="schedule-row">
        <strong>{adapters.find(a => a.id === link.id)?.name ?? link.id}</strong>
        <span>{(link.download_bps / 1048576).toFixed(2)} MiB/s</span>
        <span>{s.active_downloads} {en ? "active / pending" : "条下载或待连接"}</span>
        {link.quota && <span>{en ? "Usage limit reached" : "用量已达上限"}</span>}
        {!link.quota && s.allocation_share != null && <span>{en ? "Target" : "目标份额"} {Math.round(100 * s.allocation_share)}%</span>}
        <span>{age < 0 ? (en ? "No sample" : "暂无样本") : en ? `Sample ${Math.floor(age / 1000)}s ago` : `样本距今 ${Math.floor(age / 1000)} 秒`}</span>
      </div>;
    })}
    <p>{en ? "Rates are measured traffic. Assignment targets only affect new connections." : "速率为实际转发量。调度只影响新连接，目标份额与实际流量占比可能不同。"}</p>
  </Panel>;
}

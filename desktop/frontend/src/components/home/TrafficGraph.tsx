import { useId, useMemo, useState } from "react";
import { useI18n } from "../../i18n/i18n";
import type { TrafficPoint } from "../../platform/contracts";
import { baseline, chartWidth, rateLabel, timeline, trace } from "./timeline";

export function TrafficGraph({ samples, seconds }: { samples: TrafficPoint[]; seconds: number }) {
  const id = useId().replace(/:/g, "");
  const en = useI18n().locale === "en";
  const { visible, groups, y, peak } = useMemo(() => timeline(samples, seconds), [samples, seconds]);
  const curves = useMemo(() => (["down", "up"] as const).map(series => ({
    series, paths: groups.map(group => trace(group, series, y)),
  })), [groups, y]);
  const [cursor, setCursor] = useState<number | null>(null);
  const recent = visible[visible.length - 1];
  const hover = cursor === null ? -1 : visible.findIndex(item => item.at === cursor);
  const reading = visible[hover] ?? recent;
  const stamp = reading && new Date(reading.at).toLocaleTimeString(en ? "en-US" : "zh-CN", { hour12: false });
  const value = reading && `${stamp} · ↓ ${rateLabel(reading.down)} · ↑ ${rateLabel(reading.up)}`;
  const position = reading && `${reading.x / chartWidth * 100}%`;

  return (
    <div className="traffic-timeline">
      <div className="plot" role={reading ? "slider" : "img"} aria-label={en ? "Traffic history" : "网络速率历史"}
        tabIndex={reading ? 0 : undefined} aria-valuemin={reading && 0} aria-valuemax={reading && visible.length - 1}
        aria-valuenow={reading && (hover < 0 ? visible.length - 1 : hover)} aria-valuetext={value}
        onPointerMove={event => {
          if (!recent) return;
          const bounds = event.currentTarget.getBoundingClientRect();
          const x = (event.clientX - bounds.left) / bounds.width * chartWidth;
          const point = visible.reduce((nearest, item) => Math.abs(item.x - x) < Math.abs(nearest.x - x) ? item : nearest, recent);
          setCursor(Math.abs(x - point.x) * seconds / chartWidth < 1.5 ? point.at : null);
        }}
        onFocus={() => recent && setCursor(recent.at)}
        onPointerLeave={() => setCursor(null)}
        onBlur={() => setCursor(null)}
        onKeyDown={event => {
          if (!recent) return;
          const index = hover < 0 ? visible.length - 1 : hover;
          const positions: Record<string, number> = { Home: 0, End: visible.length - 1,
            ArrowLeft: index - 1, ArrowDown: index - 1, ArrowRight: index + 1, ArrowUp: index + 1 };
          if (event.key === "Escape") setCursor(null);
          if (!Object.prototype.hasOwnProperty.call(positions, event.key)) return;
          event.preventDefault();
          setCursor(visible[Math.min(Math.max(positions[event.key], 0), visible.length - 1)].at);
        }}>
        <svg className="traffic-curves" viewBox={`0 0 ${chartWidth} ${baseline}`} aria-hidden="true" preserveAspectRatio="none">
          {curves.map(({ series, paths }) => (
            <g key={series} className={`trace is-${series}`}>
              <defs>
                <linearGradient id={id + series} x1="0" y1="0" x2="0" y2="1">
                  <stop stopColor="currentColor" stopOpacity=".24" />
                  <stop offset="1" stopColor="currentColor" stopOpacity=".015" />
                </linearGradient>
              </defs>
              {paths.map((path, i) => path && <g key={i}>
                <path d={path.fill} className="plot-area" fill={`url(#${id + series})`} />
                <path d={path.line} className="plot-trace" vectorEffect="non-scaling-stroke" fill="none" />
              </g>)}
            </g>
          ))}
        </svg>
        {reading && <>
          {hover >= 0 && <>
            <div className="plot-guide" style={{ left: position }} />
            <div className="plot-readout" style={{ left: `clamp(92px, ${position}, 100% - 92px)` }} aria-hidden="true">
              <time>{stamp}</time>
              <span><b>↓</b> {rateLabel(reading.down)}</span>
              <span><b>↑</b> {rateLabel(reading.up)}</span>
            </div>
          </>}
          {(["down", "up"] as const).map(series => <i key={series} className={`plot-point is-${series}`}
            style={{ left: position, top: `${y(reading[series]) / baseline * 100}%` }} />)}
        </>}
      </div>
      <div className="plot-scale" aria-hidden="true">
        <span>{en ? `${seconds}s ago` : `${seconds} 秒前`}</span>
        <span>{recent && (en ? "Peak " : "峰值 ") + rateLabel(peak)}</span>
        <span>{en ? "Now" : "现在"}</span>
      </div>
    </div>
  );
}

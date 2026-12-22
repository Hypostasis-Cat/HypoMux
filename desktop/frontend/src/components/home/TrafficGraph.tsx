import { ArrowDown, ArrowUp } from "lucide-react";
import { useId, useMemo, useState, type PointerEvent } from "react";
import { useI18n } from "../../i18n/i18n";
import type { TrafficPoint } from "../../platform/contracts";
import { baseline, chartWidth, rateLabel, timeline, trace } from "./timeline";

export function TrafficGraph({ samples, seconds }: { samples: TrafficPoint[]; seconds: number }) {
  const id = useId().replace(/:/g, "");
  const en = useI18n().locale === "en";
  const { visible, groups, y, ticks, unit } = useMemo(() => timeline(samples, seconds), [samples, seconds]);
  const curves = useMemo(() => (["down", "up"] as const).map(series => ({
    series, paths: groups.map(group => trace(group, series, y)),
  })), [groups, y]);
  const [cursor, setCursor] = useState<number | null>(null);
  const [pointer, setPointer] = useState<number | null>(null);
  const recent = visible[visible.length - 1];
  const sampleAt = (x: number) => {
    if (!recent) return null;
    const nearest = visible.reduce((closest, item) =>
      Math.abs(item.x - x) < Math.abs(closest.x - x) ? item : closest, recent);
    return Math.abs(x - nearest.x) * seconds / chartWidth < 1.5 ? nearest.at : null;
  };
  const inspect = (event: PointerEvent<HTMLDivElement>) => {
    if (!recent) return;
    const bounds = event.currentTarget.getBoundingClientRect();
    if (!bounds.width) return;
    const x = Math.max(0, Math.min(1, (event.clientX - bounds.left) / bounds.width)) * chartWidth;
    if (event.pointerType === "touch") {
      setPointer(null);
      setCursor(sampleAt(x));
    } else {
      setPointer(x);
    }
  };
  const dismiss = () => { setCursor(null); setPointer(null); };
  const active = pointer === null ? cursor : sampleAt(pointer);
  const hover = active === null ? -1 : visible.findIndex(item => item.at === active);
  const reading = visible[hover] ?? recent;
  const stamp = reading && new Date(reading.at).toLocaleTimeString(en ? "en-US" : "zh-CN", { hour12: false });
  const value = reading && `${stamp} · ${en ? "Download" : "下载"} ${rateLabel(reading.down)} · ${en ? "Upload" : "上传"} ${rateLabel(reading.up)}`;
  const position = reading && `${reading.x / chartWidth * 100}%`;

  return (
    <div className="traffic-timeline">
      <div className="plot" role={reading ? "slider" : "img"} aria-label={en ? "Traffic history" : "网络速率历史"}
        tabIndex={reading ? 0 : undefined} aria-valuemin={reading && 0} aria-valuemax={reading && visible.length - 1}
        aria-valuenow={reading && (hover < 0 ? visible.length - 1 : hover)} aria-valuetext={value}
        onPointerDown={inspect} onPointerMove={inspect}
        onFocus={event => {
          if (recent && event.currentTarget.matches(":focus-visible")) setCursor(current => current ?? recent.at);
        }}
        onPointerLeave={() => setPointer(null)}
        onPointerCancel={dismiss}
        onBlur={dismiss}
        onKeyDown={event => {
          if (!recent || event.nativeEvent.isComposing || event.altKey || event.ctrlKey || event.metaKey) return;
          if (event.key === "Escape") { dismiss(); return; }
          const index = hover < 0 ? visible.length - 1 : hover;
          const positions: Record<string, number> = { Home: 0, End: visible.length - 1,
            ArrowLeft: index - 1, ArrowDown: index - 1, ArrowRight: index + 1, ArrowUp: index + 1 };
          if (!Object.prototype.hasOwnProperty.call(positions, event.key)) return;
          event.preventDefault();
          setPointer(null);
          setCursor(visible[Math.min(Math.max(positions[event.key], 0), visible.length - 1)].at);
        }}>
        <div className="chart-grid" aria-hidden="true">
          <span className="chart-unit">{unit}</span>
          {ticks.map((tick, index) => <span className="chart-rule" key={index} style={{ top: index * 25 + "%" }}>
            <span>{tick}</span>
          </span>)}
        </div>
        {!recent && <span className="plot-wait">{en ? "Waiting for traffic samples…" : "等待速率采样…"}</span>}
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
                <path d={path.fill} className="throughput-fill" fill={`url(#${id + series})`} />
                <path d={path.line} className="throughput-line" vectorEffect="non-scaling-stroke" fill="none" />
              </g>)}
            </g>
          ))}
        </svg>
        {reading && <>
          {hover >= 0 && <>
            <div className="plot-guide" style={{ left: position }} />
            <div className="plot-readout" data-left={reading.x > chartWidth * .5} style={{ left: position }} aria-hidden="true">
              <time>{stamp}</time>
              <span><ArrowDown size={14} /> {rateLabel(reading.down)}</span>
              <span><ArrowUp size={14} /> {rateLabel(reading.up)}</span>
            </div>
          </>}
          {(["down", "up"] as const).map(series => <i key={series} className={`plot-point is-${series}`} data-follow={hover < 0}
            style={{ left: position, top: `${y(reading[series]) / baseline * 100}%` }} />)}
        </>}
      </div>
      <div className="plot-scale" aria-hidden="true">
        {Array.from({length: seconds === 15 ? 5 : 6}, (_, i) => {
          const ago = seconds - i * (seconds === 15 ? 3 : seconds / 6);
          return <span key={ago}>{en ? ago + "s ago" : ago + " 秒前"}</span>;
        })}
        <span>{en ? "Now" : "现在"}</span>
      </div>
    </div>
  );
}

import { ArrowDown, ArrowUp } from "lucide-react";
import { useCallback, useId, useLayoutEffect, useMemo, useRef, useState, type PointerEvent } from "react";
import { createClockFormatter } from "../../i18n/clock";
import { useI18n } from "../../i18n/i18n";
import type { TrafficPoint } from "../../platform/contracts";
import { baseline, chartWidth, rateLabel, timeline, trace } from "./timeline";

export function TrafficGraph({ samples, seconds }: { samples: TrafficPoint[]; seconds: number }) {
  const id = useId().replace(/:/g, "");
  const { locale } = useI18n();
  const en = locale === "en";
  const formatClock = useMemo(() => createClockFormatter(locale), [locale]);
  const { visible, groups, y, ticks, unit } = useMemo(() => timeline(samples, seconds), [samples, seconds]);
  // Pointer and keyboard inspection move only the guide and readout.
  // Keep the SVG subtree intact until the actual time series changes.
  const curves = useMemo(() => {
    const traces = (["down", "up"] as const).map(series => ({
      series, paths: groups.map(group => trace(group, series, y)),
    }));
    return (
      <svg className="traffic-curves" viewBox={`0 0 ${chartWidth} ${baseline}`} aria-hidden="true" preserveAspectRatio="none">
        {traces.map(({ series, paths }) => (
          <g key={series} className={`trace is-${series}`}>
            <defs>
              <linearGradient id={id + series} x1="0" y1="0" x2="0" y2="1">
                <stop stopColor="currentColor" stopOpacity=".18" />
                <stop offset="1" stopColor="currentColor" stopOpacity="0" />
              </linearGradient>
            </defs>
            {paths.map((path, i) => path && <g key={i}>
              <path d={path.fill} className="throughput-fill" fill={`url(#${id + series})`} />
              <path d={path.line} className="throughput-line" vectorEffect="non-scaling-stroke" fill="none" />
            </g>)}
          </g>
        ))}
      </svg>
    );
  }, [groups, y, id]);
  const [cursor, setCursor] = useState<number | null>(null);
  // Only a change of sample needs a render. Retain the exact x coordinate
  // so new samples can move under a stationary pointer, including across gaps.
  const pointerX = useRef<number | null>(null);
  const [pointerIndex, setPointerIndex] = useState<number | null>(null);
  const recent = visible[visible.length - 1];
  const indexAt = useCallback((x: number) => {
    if (!visible.length) return -1;
    const index = visible.reduce((closest, item, i) =>
      Math.abs(item.x - x) < Math.abs(visible[closest].x - x) ? i : closest, visible.length - 1);
    return Math.abs(x - visible[index].x) * seconds / chartWidth < 1.5 ? index : -1;
  }, [visible, seconds]);
  useLayoutEffect(() => {
    if (pointerX.current !== null) setPointerIndex(indexAt(pointerX.current));
  }, [indexAt]);
  const leave = () => {
    pointerX.current = null;
    setPointerIndex(null);
  };
  const inspect = (event: PointerEvent<HTMLDivElement>) => {
    if (!recent) return;
    const bounds = event.currentTarget.getBoundingClientRect();
    if (!bounds.width) return;
    const x = Math.max(0, Math.min(1, (event.clientX - bounds.left) / bounds.width)) * chartWidth;
    if (event.pointerType === "touch") {
      leave();
      setCursor(visible[indexAt(x)]?.at ?? null);
    } else {
      pointerX.current = x;
      setPointerIndex(indexAt(x));
    }
  };
  const dismiss = () => { setCursor(null); leave(); };
  const hover = pointerIndex ?? (cursor === null ? -1 : visible.findIndex(item => item.at === cursor));
  const reading = visible[hover] ?? recent;
  const stamp = reading && formatClock(reading.at);
  const value = reading && `${stamp} · ${en ? "Download" : "下载"} ${rateLabel(reading.down)} · ${en ? "Upload" : "上传"} ${rateLabel(reading.up)}`;
  const position = reading && `${reading.x / chartWidth * 100}%`;

  const intervals = seconds === 15 ? 5 : 6;
  return (
    <div className="traffic-timeline">
      <div className="plot" role={reading ? "slider" : "img"} aria-label={en ? "Traffic history" : "网络速率历史"}
        tabIndex={reading ? 0 : undefined} aria-valuemin={reading && 0} aria-valuemax={reading && visible.length - 1}
        aria-valuenow={reading && (hover < 0 ? visible.length - 1 : hover)} aria-valuetext={value}
        onPointerDown={inspect} onPointerMove={inspect}
        onFocus={event => {
          if (recent && event.currentTarget.matches(":focus-visible")) setCursor(current => current ?? recent.at);
        }}
        onPointerLeave={leave}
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
          leave();
          setCursor(visible[Math.min(Math.max(positions[event.key], 0), visible.length - 1)].at);
        }}>
        <div className="chart-grid" aria-hidden="true">
          <span className="chart-unit">{unit}</span>
          {ticks.map((tick, index) => <span className="chart-rule" key={index} style={{ top: index * 25 + "%" }}>
            <span>{tick}</span>
          </span>)}
        </div>
        {!recent && <span className="plot-wait">{en ? "Waiting for traffic samples…" : "等待速率采样…"}</span>}
        {curves}
        {reading && <>
          {hover >= 0 && <>
            <div className="plot-guide" style={{ left: position }} />
            <div className="plot-readout" data-left={reading.x > chartWidth * .5} style={{ left: position }} aria-hidden="true">
              <time>{stamp}</time>
              <span><ArrowDown size={14} />{en ? "Download" : "下载"}<strong>{rateLabel(reading.down)}</strong></span>
              <span><ArrowUp size={14} />{en ? "Upload" : "上传"}<strong>{rateLabel(reading.up)}</strong></span>
            </div>
          </>}
          {(["down", "up"] as const).map(series => <i key={series} className={`plot-point is-${series}`} data-follow={hover < 0}
            style={{ left: position, top: `${y(reading[series]) / baseline * 100}%` }} />)}
        </>}
      </div>
      <div className="plot-scale" aria-hidden="true">
        {Array.from({ length: intervals + 1 }, (_, i) => {
          const ago = seconds - i * seconds / intervals;
          return <span key={ago} style={{ left: `${100 * i / intervals}%` }}>
            {ago ? (en ? ago + "s ago" : ago + " 秒前") : (en ? "Now" : "现在")}
          </span>;
        })}
      </div>
    </div>
  );
}

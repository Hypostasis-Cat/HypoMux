import { useEffect, useId, useRef, useState } from "react";
import { animate } from "motion/react";
import { useI18n } from "../../i18n/i18n";
import { prefersReducedMotion, springs } from "../../theme/motion";

type ThroughputPoint = { x: number; y: number };

const CHART_TOP = 6;
const CHART_BASELINE = 41;

function smoothValues(values: number[]) {
  const sanitized = values.map((value) => Number.isFinite(value) ? Math.max(0, value) : 0);
  return sanitized.map((value, index) => {
    const previous = sanitized[index - 1] ?? value;
    const next = sanitized[index + 1] ?? value;
    return previous * 0.2 + value * 0.6 + next * 0.2;
  });
}

function createPath(points: ThroughputPoint[]) {
  if (points.length < 2) return "";
  let path = `M ${points[0].x.toFixed(2)} ${points[0].y.toFixed(2)}`;
  for (let index = 1; index < points.length; index += 1) {
    const previous = points[index - 1];
    const current = points[index];
    const controlX = (previous.x + current.x) / 2;
    path += ` C ${controlX.toFixed(2)} ${previous.y.toFixed(2)} ${controlX.toFixed(2)} ${current.y.toFixed(2)} ${current.x.toFixed(2)} ${current.y.toFixed(2)}`;
  }
  return path;
}

export function createThroughputChart(values: number[]) {
  const smoothed = smoothValues(values.length >= 2 ? values : [0, ...(values.length === 0 ? [0] : values)]);
  const scale = Math.max(1, ...smoothed) * 1.1;
  const points = smoothed.map((value, index) => {
    const ratio = Math.min(1, value / scale);
    return {
      x: (index / Math.max(1, smoothed.length - 1)) * 100,
      y: CHART_BASELINE - ratio * (CHART_BASELINE - CHART_TOP),
    };
  });
  const linePath = createPath(points);
  return {
    linePath,
    areaPath: `${linePath} L 100 44 L 0 44 Z`,
  };
}

/** Rolls the readout to each new sample with the gentle spring; retargets mid-flight. */
function useRollingNumber(value: number) {
  const [shown, setShown] = useState(value);
  const current = useRef(value);
  useEffect(() => {
    if (!Number.isFinite(value) || value === current.current || prefersReducedMotion()) {
      current.current = value;
      setShown(value);
      return;
    }
    const controls = animate(current.current, value, {
      ...springs.gentle,
      onUpdate: (latest) => {
        current.current = latest;
        setShown(latest);
      },
    });
    return () => controls.stop();
  }, [value]);
  return shown;
}

export function Sparkline({ samples = [] }: { samples?: number[] }) {
  const id = useId().replace(/:/g, "");
  const { linePath, areaPath } = createThroughputChart(samples.slice(-32));
  return (
    <svg className="sparkline" viewBox="0 0 100 44" preserveAspectRatio="none" aria-hidden="true" data-empty={samples.length < 2}>
      <defs>
        <linearGradient id={id} x1="0" x2="0" y1="0" y2="1">
          <stop stopColor="currentColor" stopOpacity=".34" />
          <stop offset="1" stopColor="currentColor" stopOpacity=".02" />
        </linearGradient>
      </defs>
      <path className="throughput-fill" d={areaPath} fill={`url(#${id})`} />
      <path className="throughput-line-glow" d={linePath} vectorEffect="non-scaling-stroke" />
      <path className="throughput-line" d={linePath} vectorEffect="non-scaling-stroke" />
    </svg>
  );
}

export function rateUnits(mib: number) {
  if (!Number.isFinite(mib) || mib <= 0) return { number: 0, unit: "MB/s", digits: 1 };
  if (mib >= 1024) return { number: mib / 1024, unit: "GB/s", digits: 2 };
  if (mib >= 1) return { number: mib, unit: "MB/s", digits: mib >= 1000 ? 0 : 1 };
  if (mib >= 1 / 1024) return { number: mib * 1024, unit: "KB/s", digits: 0 };
  return { number: mib * 1024 * 1024, unit: "B/s", digits: 0 };
}

function Numeral({ number, digits }: { number: number; digits: number }) {
  const shown = useRollingNumber(number);
  return <strong>{Math.max(0, shown).toFixed(digits)}</strong>;
}

export function Rate({ direction, rate, unavailable }: { direction: "down" | "up"; rate: number; unavailable: boolean }) {
  const { locale } = useI18n();
  const down = direction === "down";
  const label = locale === "en" ? (down ? "Download" : "Upload") : (down ? "下载" : "上传");
  const { number, unit, digits } = rateUnits(rate);
  return (
    <div className={`throughput-display is-${direction}`}>
      <div className="rate-label">
        <svg aria-hidden="true" viewBox="0 0 20 20"><path d="M10 3v14M3.5 10.5 10 17l6.5-6.5" /></svg>
        {label}
      </div>
      <div className="rate-value">
        {unavailable ? <strong>—</strong> : <Numeral key={unit} number={number} digits={digits} />}
        <span>{unit}</span>
      </div>
    </div>
  );
}

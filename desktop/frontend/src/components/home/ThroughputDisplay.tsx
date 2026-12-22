import { ArrowDown, ArrowUp } from "lucide-react";
import { useEffect, useRef } from "react";
import { animate } from "motion/react";
import { useI18n } from "../../i18n/i18n";
import { springs, useMotionMode } from "../../theme/motion";

export function rateUnits(mib: number) {
  if (!Number.isFinite(mib) || mib <= 0) return { number: 0, unit: "MB/s", digits: 1 };
  if (mib >= 1024) return { number: mib / 1024, unit: "GB/s", digits: 2 };
  if (mib >= 1) return { number: mib, unit: "MB/s", digits: mib >= 1000 ? 0 : 1 };
  if (mib >= 1 / 1024) return { number: mib * 1024, unit: "KB/s", digits: 0 };
  return { number: mib * 1024 * 1024, unit: "B/s", digits: 0 };
}

// Animate only the glyphs. Retargeting a sample never causes the table
// or the graph to reconcile at the display frame rate.
function Readout({ value, digits }: { value: number; digits: number }) {
  const motion = useMotionMode();
  const target = useRef<HTMLElement>(null);
  const shown = useRef(value);
  const initial = useRef(value.toFixed(digits));
  useEffect(() => {
    const write = (n: number) => {
      shown.current = n;
      if (target.current) target.current.textContent = Math.max(0, n).toFixed(digits);
    };
    if (shown.current === value || motion !== "standard") {
      write(value);
      return;
    }
    const animation = animate(shown.current, value, { ...springs.snappy, onUpdate: write });
    return () => animation.stop();
  }, [value, digits, motion]);
  return <strong ref={target}>{initial.current}</strong>;
}

export function Rate({ direction, rate, unavailable }: { direction: "down" | "up"; rate: number; unavailable: boolean }) {
  const en = useI18n().locale === "en";
  const { number, unit, digits } = rateUnits(rate);
  return (
    <div className={`throughput-display is-${direction}`}>
      <div className="reading-label">
        {direction === "down" ? <ArrowDown size={18} /> : <ArrowUp size={18} />}
        {direction === "down" ? (en ? "Download" : "下载") : (en ? "Upload" : "上传")}
      </div>
      <div className="reading-value">
        {unavailable ? <strong>—</strong> : <Readout key={unit} value={number} digits={digits} />}
        <span>{unit}</span>
      </div>
    </div>
  );
}

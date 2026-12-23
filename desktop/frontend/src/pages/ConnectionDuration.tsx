import { memo, useEffect, useRef, useState } from "react";
import { usePageActive } from "../components/shell/PageActivity";

const formatDuration = (startedAt: string, now: number) => {
  const started = new Date(startedAt).getTime();
  if (!Number.isFinite(started)) return "—";
  const seconds = Math.max(0, Math.floor((now - started) / 1000));
  const hours = Math.floor(seconds / 3600);
  const minutes = Math.floor((seconds % 3600) / 60);
  const remaining = seconds % 60;
  return hours > 0
    ? `${hours}:${String(minutes).padStart(2, "0")}:${String(remaining).padStart(2, "0")}`
    : `${minutes}:${String(remaining).padStart(2, "0")}`;
};

// All visible duration cells tick together. The last cell leaving the page
// releases both the timer and the observer, including for a cached page.
export function createDurationClock() {
  type Update = (now: number) => void;
  const cells = new Map<Element, { update: Update; visible: boolean }>();
  let observer: IntersectionObserver | undefined;
  let timer: number | undefined;
  return (element: HTMLElement, update: Update) => {
    if (!cells.size) {
      if (typeof IntersectionObserver !== "undefined") {
        observer = new IntersectionObserver(entries => {
          for (const entry of entries) {
            const cell = cells.get(entry.target);
            if (!cell) continue;
            cell.visible = entry.isIntersecting;
            if (cell.visible && !document.hidden) cell.update(Date.now());
          }
        });
      }
      timer = window.setInterval(() => {
        if (document.hidden) return;
        const now = Date.now();
        for (const cell of cells.values()) if (cell.visible) cell.update(now);
      }, 1000);
    }
    cells.set(element, { update, visible: !observer });
    observer?.observe(element);
    if (!observer) update(Date.now());
    return () => {
      observer?.unobserve(element);
      cells.delete(element);
      if (!cells.size) {
        window.clearInterval(timer);
        observer?.disconnect();
        observer = undefined;
      }
    };
  };
}

export const ConnectionDuration = memo(function ConnectionDuration({ startedAt, clock }: {
  startedAt: string;
  clock: ReturnType<typeof createDurationClock>;
}) {
  const active = usePageActive();
  const ref = useRef<HTMLElement>(null);
  const [now, setNow] = useState(Date.now);
  useEffect(() => {
    if (active && ref.current) return clock(ref.current, setNow);
  }, [active, clock]);
  return <strong ref={ref}>{formatDuration(startedAt, now)}</strong>;
});

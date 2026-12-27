import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode, type RefCallback, type RefObject } from "react";

export type VirtualRow = { key: string; render: () => ReactNode; estimate?: number };

// Prefix sums are monotone even with measured, uneven rows. The last entry
// is the total height and doubles as the exclusive end of the last window.
function lowerBound(offsets: readonly number[], pixel: number) {
  let low = 0, high = offsets.length - 1;
  while (low < high) {
    const mid = low + Math.floor((high - low) / 2);
    if (offsets[mid] < pixel) low = mid + 1;
    else high = mid;
  }
  return low;
}

export function visibleWindow(offsets: readonly number[], scrollTop: number, height: number) {
  const total = offsets[offsets.length - 1];
  const top = Math.min(scrollTop, Math.max(0, total - height));
  return {
    start: Math.max(0, lowerBound(offsets, top - 300) - 1),
    end: lowerBound(offsets, top + height + 300),
    total,
  };
}

// Scrolling changes the window, not the data in overlapping rows. A new
// snapshot replaces the row object even when its connection ID is unchanged.
const WindowRow = memo(function WindowRow({ row, measure }: { row: VirtualRow; measure: RefCallback<HTMLDivElement> }) {
  return <div ref={measure} data-row-key={row.key}>{row.render()}</div>;
});

/** Window large lists; measured heights support wrapped labels and expanded groups. */
export function VirtualRows({ rows, scrollRef }: { rows: VirtualRow[]; scrollRef: RefObject<HTMLDivElement | null> }) {
  const [viewport, setViewport] = useState({ top: 0, height: 600 });
  const [heights, setHeights] = useState<Map<string, number>>(() => new Map());
  const rowObserver = useRef<ResizeObserver | null>(null);
  const virtual = rows.length > 80;
  useEffect(() => {
    setHeights(previous => {
      if (!previous.size) return previous;
      if (!virtual) return new Map();
      const keys = new Set(rows.map(row => row.key));
      for (const key of previous.keys()) {
        if (!keys.has(key)) return new Map([...previous].filter(([key]) => keys.has(key)));
      }
      return previous;
    });
  }, [rows, virtual]);
  const offsets = useMemo(() => {
    if (!virtual) return null;
    const values = [0];
    rows.forEach(row => values.push(values[values.length - 1] + (heights.get(row.key) ?? row.estimate ?? 72)));
    return values;
  }, [rows, heights, virtual]);

  useEffect(() => {
    const scroll = scrollRef.current;
    if (!scroll || !virtual) return;
    let frame = 0, lastTop = -Infinity, lastHeight = 0;
    const read = () => {
      frame = 0;
      const top = scroll.scrollTop, height = scroll.clientHeight || 600;
      // The 300px overscan covers small movements between window updates.
      if (height === lastHeight && Math.abs(top - lastTop) < 48) return;
      lastTop = top;
      lastHeight = height;
      setViewport({ top, height });
    };
    const schedule = () => { if (!frame) frame = requestAnimationFrame(read); };
    read();
    const observer = typeof ResizeObserver === "undefined" ? null : new ResizeObserver(schedule);
    observer?.observe(scroll);
    scroll.addEventListener("scroll", schedule, { passive: true });
    return () => { cancelAnimationFrame(frame); observer?.disconnect(); scroll.removeEventListener("scroll", schedule); };
  }, [scrollRef, virtual]);

  // Keep overlapping rows observed when the window shifts or a snapshot
  // arrives. React detaches the ref only when that particular row leaves.
  const measure = useCallback((element: HTMLDivElement | null) => {
    if (!element || typeof ResizeObserver === "undefined") return;
    const observer = rowObserver.current ??= new ResizeObserver(entries => {
      setHeights(previous => {
        let next = previous;
        entries.forEach(entry => {
          const key = (entry.target as HTMLElement).dataset.rowKey!;
          const height = entry.borderBoxSize?.[0]?.blockSize ?? entry.target.getBoundingClientRect().height;
          if (height > 0 && Math.abs((next.get(key) ?? 0) - height) > .5) {
            if (next === previous) next = new Map(previous);
            next.set(key, height);
          }
        });
        return next;
      });
    });
    observer.observe(element);
    return () => observer.unobserve(element);
  }, []);

  if (!offsets) return <div>{rows.map(row => <div key={row.key}>{row.render()}</div>)}</div>;
  const { start, end, total } = visibleWindow(offsets, viewport.top, viewport.height);
  return <div>
    <div aria-hidden="true" style={{ height: offsets[start] }} />
    {rows.slice(start, end).map(row => <WindowRow key={row.key} row={row} measure={measure} />)}
    <div aria-hidden="true" style={{ height: total - offsets[end] }} />
  </div>;
}

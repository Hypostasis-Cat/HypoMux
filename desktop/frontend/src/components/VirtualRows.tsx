import { memo, useCallback, useEffect, useMemo, useRef, useState, type ReactNode, type RefCallback, type RefObject } from "react";

export type VirtualRow = { key: string; render: () => ReactNode; estimate?: number };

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
    const keys = new Set(rows.map(row => row.key));
    setHeights(previous => {
      for (const key of previous.keys()) {
        if (!keys.has(key)) return new Map([...previous].filter(([key]) => keys.has(key)));
      }
      return previous;
    });
  }, [rows]);
  const offsets = useMemo(() => {
    const values = [0];
    rows.forEach(row => values.push(values[values.length - 1] + (heights.get(row.key) ?? row.estimate ?? 72)));
    return values;
  }, [rows, heights]);
  const total = offsets[offsets.length - 1];
  const top = Math.min(viewport.top, Math.max(0, total - viewport.height));
  let start = 0, end = rows.length;
  if (virtual) {
    while (start < rows.length && offsets[start + 1] < top - 300) start++;
    end = start;
    while (end < rows.length && offsets[end] < top + viewport.height + 300) end++;
  }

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

  if (!virtual) return <div>{rows.map(row => <div key={row.key}>{row.render()}</div>)}</div>;
  return <div>
    <div aria-hidden="true" style={{ height: offsets[start] }} />
    {rows.slice(start, end).map(row => <WindowRow key={row.key} row={row} measure={measure} />)}
    <div aria-hidden="true" style={{ height: total - offsets[end] }} />
  </div>;
}

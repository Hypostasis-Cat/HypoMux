import type { TrafficPoint } from "../../platform/contracts";

export type Reading = { at: number; down: number; up: number; x: number };
export type Series = "down" | "up";
export const chartWidth = 1000;
export const baseline = 180;
export const maxGapMs = 2500;

export type { RateSource } from "../../platform/contracts";

// TUN reports an overall rate only. Per-link series always come from the
// selected adapters here. Never split a TUN reading by link weight.
export function nicHistory(samples: TrafficPoint[], source: "nic" | "tun" = "nic"): TrafficPoint[] {
  return samples.map(({ at, nic, tun }) => {
    const rate = source === "tun" ? tun : nic?.total;
    return {
      at,
      download_bps: rate?.download_bps ?? NaN,
      upload_bps: rate?.upload_bps ?? NaN,
      links: Object.fromEntries(Object.entries(nic?.links ?? {}).map(([id, rate]) => [id, rate.download_bps])),
    };
  });
}

export function rateLabel(bytes: number) {
  if (!Number.isFinite(bytes) || bytes < 0) return "—";
  if (bytes < 1024) return Math.round(bytes) + " B/s";
  if (bytes < 1024 ** 2) return Math.round(bytes / 1024) + " KB/s";
  if (bytes < 1024 ** 3) return (bytes / 1024 ** 2).toFixed(1) + " MB/s";
  return (bytes / 1024 ** 3).toFixed(2) + " GB/s";
}

// readHistory retains the existing point objects when it slides the window.
// Share the parse across the main graph and NIC rows without pinning old samples.
const timestamps = new WeakMap<TrafficPoint, { source: string; value: number }>();
function sampleTime(point: TrafficPoint) {
  if (typeof point?.at !== "string") return NaN;
  const cached = timestamps.get(point);
  if (cached && cached.source === point.at) return cached.value;
  const value = Date.parse(point.at);
  timestamps.set(point, { source: point.at, value });
  return value;
}

/** Use time, not the sample index. Missing intervals must remain gaps, not
 * fabricated zeroes or a smooth line through a disconnected Agent. */
export function timeline(samples: TrafficPoint[], seconds: number, linkId?: string) {
  const data: Reading[] = [];
  const breaks = new Set<number>();
  let missing = false;
  let end = -Infinity;
  for (const sample of samples) {
    const at = sampleTime(sample);
    const down = linkId === undefined ? sample.download_bps : sample.links?.[linkId] ?? NaN;
    const up = linkId === undefined ? sample.upload_bps : 0;
    if (!Number.isFinite(at) || at <= end) continue;
    end = at;
    if (!Number.isFinite(down) || !Number.isFinite(up) || down < 0 || up < 0) {
      missing = true;
      continue;
    }
    if (missing) breaks.add(at);
    missing = false;
    data.push({ at, down, up, x: 0 });
  }
  const duration = Math.max(1, seconds) * 1000;
  const visible = data.filter(item => end - item.at <= duration);
  const groups: Reading[][] = [];
  let previous: Reading | undefined;
  let peak = 0;
  for (const item of visible) {
    item.x = chartWidth * (1 - (end - item.at) / duration);
    peak = Math.max(peak, item.down, item.up);
    if (!previous || breaks.has(item.at) || item.at - previous.at > maxGapMs) groups.push([]);
    groups[groups.length - 1].push(item);
    previous = item;
  }
  const divisor = peak >= 1024 ** 3 ? 1024 ** 3 : peak >= 1024 ** 2 ? 1024 ** 2 : peak >= 1024 ? 1024 : 1;
  const unit = divisor === 1 ? "B/s" : divisor === 1024 ? "KB/s" : divisor === 1024 ** 2 ? "MB/s" : "GB/s";
  // Use four equal intervals in the displayed unit, with a little headroom.
  const raw = Math.max(peak / divisor * 1.06 / 4, divisor === 1 ? 1 : .1);
  const step = 10 ** Math.floor(Math.log10(raw));
  const interval = Math.ceil(raw / step) * step;
  const limit = interval * 4 * divisor;
  const ticks = [4, 3, 2, 1, 0].map(i => Number((i * interval).toFixed(1)));
  const y = (value: number) => baseline * (1 - value / limit);
  return { groups, visible, peak, y, ticks, unit };
}

// Limit the slope at each observation so a spike cannot invent a higher
// peak, or pull the next segment below the zero baseline.
export function trace(points: Reading[], series: Series, y: (value: number) => number) {
  if (points.length < 2) return null;
  const slopes = points.slice(1).map((item, i) => (y(item[series]) - y(points[i][series])) / (item.x - points[i].x));
  const tangent = (i: number) => {
    if (i === 0) return slopes[0];
    if (i === points.length - 1) return slopes[i - 1];
    const left = slopes[i - 1], right = slopes[i];
    return left * right <= 0 ? 0 : 2 * left * right / (left + right);
  };
  const start = points[0], end = points[points.length - 1];
  const xy = (x: number, ordinate: number) => `${x.toFixed(2)} ${ordinate.toFixed(2)}`;
  let line = "M " + xy(start.x, y(start[series]));
  for (let i = 1; i < points.length; i++) {
    const a = points[i - 1], b = points[i];
    const width = (b.x - a.x) / 3;
    const c1 = xy(a.x + width, y(a[series]) + tangent(i - 1) * width);
    const c2 = xy(b.x - width, y(b[series]) - tangent(i) * width);
    line += ` C ${c1} ${c2} ${xy(b.x, y(b[series]))}`;
  }
  const fill = `${line} L ${xy(end.x, baseline)} L ${xy(start.x, baseline)} Z`;
  return { line, fill };
}

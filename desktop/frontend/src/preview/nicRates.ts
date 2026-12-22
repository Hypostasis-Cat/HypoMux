import type { NICRates } from "../platform/contracts";

// Preview only. Simulate an additional direct download on the first adapter.
export function previewNIC(links: Record<string, number>, upload: number, tick: number): NICRates {
  const download = Object.values(links).reduce((sum, rate) => sum + rate, 0);
  const direct = download ? (22 + 16 * Math.sin(tick / 5)) * 1024 ** 2 : 0;
  return {
    total: { download_bps: download + direct, upload_bps: upload + direct * .02 },
    links: Object.fromEntries(Object.entries(links).map(([id, rate], i) => [id, {
      download_bps: rate + (i ? 0 : direct),
      upload_bps: upload * rate / (download || 1) + (i ? 0 : direct * .02),
    }])),
  };
}

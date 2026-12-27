import { describe, it, expect, vi } from "vitest";
import { baseline, chartWidth, nicHistory, rateLabel, timeline, trace } from "./timeline";

const point = (secs: number, down = 5, up = 1) => ({
  at: new Date(secs * 1000).toISOString(), download_bps: down, upload_bps: up, links: {},
});

describe("traffic history", () => {
  it("parses each retained timestamp once across charts without sharing link values or filling gaps", () => {
    const samples = [1, 2, 3].map(i => {
      const links: Record<string, number> = i === 2 ? { lan: 1 } : { lan: 2, wifi: i };
      return { ...point(i), links };
    });
    const parse = vi.spyOn(Date, "parse");
    try {
      timeline(samples, 60);
      const wifi = timeline(samples, 30, "wifi");
      const lan = timeline(samples, 30, "lan");
      expect(parse).toHaveBeenCalledTimes(3);
      expect(wifi.groups.map(group => group.map(s => s.down))).toEqual([[1], [3]]);
      expect(lan.visible.map(s => s.down)).toEqual([2, 1, 2]);
      timeline([...samples.slice(1), point(4)], 60);
      expect(parse).toHaveBeenCalledTimes(4);
    } finally {
      parse.mockRestore();
    }
  });

  it("leaves a gap in TUN history on disconnect and never uses an adapter or Core total to fill it", () => {
    const rate = { download_bps: 8192, upload_bps: 10 };
    const history = [1, 2, 3].map(i => ({
      ...point(i), tun: i === 2 ? undefined : rate, nic: { total: rate, links: { wifi: rate } },
    }));
    const projected = nicHistory(history, "tun");
    expect(timeline(projected, 15).groups.map(g => g.length)).toEqual([1, 1]);
    expect(projected[1].download_bps).toBeNaN();
    expect(projected[1].links.wifi).toBe(8192);
    expect(history[1].download_bps).toBe(5);
  });

  it("leaves a gap for an incomplete NIC sample and preserves the other link's history", () => {
    const rate = { download_bps: 537, upload_bps: 72 };
    const history = [1, 2, 3].map(i => ({
      ...point(i), nic: { total: i === 2 ? undefined : rate, links: { wifi: rate } },
    }));
    const projected = nicHistory(history);
    expect(timeline(projected, 15).groups.map(g => g.length)).toEqual([1, 1]);
    expect(projected.map(p => p.links.wifi)).toEqual([537, 537, 537]);
    expect(timeline(projected.slice(0, 2), 15).visible[0].x).toBeLessThan(chartWidth);
    expect(timeline(history, 15).groups.map(g => g.length)).toEqual([3]);
  });

  it("retains actual peaks and never closes an area across missing samples", () => {
    const graph = timeline([point(0), point(1, 70), point(2), point(10), point(11)], 15);
    expect(graph.groups.map(g => g.length)).toEqual([3, 2]);
    expect(graph.y(0)).toBe(baseline);
    expect(graph.visible[4].x).toBe(chartWidth);
    const shape = trace(graph.groups[0], "down", graph.y)!;
    expect(shape.line).toContain(" C ");
    expect(shape.line).toContain(graph.y(70).toFixed(2));
    expect(shape.fill).toMatch(/ Z$/);
    expect(shape.fill).not.toContain("1000.00");
  });

  it("labels the axis in the peak unit without clipping bursts or dividing by zero", () => {
    const graph = timeline([point(0, 132 * 1024 ** 2)], 60);
    expect(graph.unit).toBe("MB/s");
    expect(graph.ticks).toEqual([160, 120, 80, 40, 0]);
    expect(graph.y(graph.peak)).toBeGreaterThan(0);
    expect(timeline([point(0, 0, 0)], 30).y(0)).toBe(baseline);
    expect(timeline([point(0, 1, 1024)], 15).unit).toBe("KB/s");
  });

  it("drops untrustworthy and out-of-order samples without manufacturing a curve", () => {
    const graph = timeline([point(0), point(1, -5), point(2, Infinity), point(8), point(7), point(8), point(40)], 30);
    expect(graph.visible.map(p => p.at)).toEqual([40000]);
    expect(trace(graph.visible, "up", graph.y)).toBeNull();
    expect(timeline([], 30).visible).toEqual([]);
    expect(rateLabel(NaN)).toBe("—");
    expect(rateLabel(1024)).toBe("1 KB/s");
  });
});

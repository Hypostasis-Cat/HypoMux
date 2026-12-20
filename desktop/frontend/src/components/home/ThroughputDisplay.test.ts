import { describe, it, expect } from "vitest";
import { baseline, chartWidth, rateLabel, timeline, trace } from "./timeline";

const point = (secs: number, down = 5, up = 1) => ({
  at: new Date(secs * 1000).toISOString(), download_bps: down, upload_bps: up, links: {},
});

describe("traffic history", () => {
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

  it("drops untrustworthy and out-of-order samples without manufacturing a curve", () => {
    const graph = timeline([point(0), point(1, -5), point(2, Infinity), point(8), point(7), point(8), point(40)], 30);
    expect(graph.visible.map(p => p.at)).toEqual([40000]);
    expect(trace(graph.visible, "up", graph.y)).toBeNull();
    expect(timeline([], 30).visible).toEqual([]);
    expect(rateLabel(NaN)).toBe("—");
    expect(rateLabel(1024)).toBe("1 KB/s");
  });
});

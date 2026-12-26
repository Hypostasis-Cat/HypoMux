// @vitest-environment jsdom
import { render, screen, fireEvent, cleanup } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { SteamRegionPanel } from "./SteamRegionPanel";
import type { SteamCDNStatus, SteamRegionReport } from "../platform/services";

const openURL = vi.hoisted(() => vi.fn());
vi.mock("../platform/desktop", () => ({ desktopPlatform: { openURL } }));
afterEach(() => { cleanup(); openURL.mockReset(); });

const status: SteamCDNStatus = {
  available: true, enabled: true, region_supported: true, region_target: 170, region_switches: 3,
  probing: 0, replacements: 4, fallbacks: 1, entries: [],
};
const source = { cell: 33, name: "cn_hongkong", seen: "2026-10-19T12:00:00Z", runs: 1, samples: 4, median_mbps: 114 };
const target = { ...source, cell: 170, name: "cn_zhengzhou", median_mbps: 300 };
const report: SteamRegionReport = {
  state: "ready", latest: 33, latest_at: source.seen, target: 170,
  regions: [target, source], history: [{ ...source, cell: 64, name: "us_la" }],
};

it("opens only the fixed Steam URL and confirms the target only after a new matching source list", () => {
  const panel = (r: SteamRegionReport) => <SteamRegionPanel report={r} status={status} en={false} />;
  const { rerender } = render(panel(report));
  expect(screen.getByText("推荐地区")).toBeTruthy();
  expect(screen.getByText(/已验证匹配节点 0 个/)).toBeTruthy();
  expect(openURL).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: /打开 Steam/ }));
  expect(openURL).toHaveBeenCalledWith("steam://settings/downloads");
  expect(screen.getByRole("status").textContent).toContain("选择郑州");
  rerender(panel({ ...report, latest: 170, latest_at: "2020-01-01T00:00:00Z" }));
  expect(screen.getByRole("status").textContent).not.toContain("已从新下载记录确认");
  rerender(panel({ ...report, latest: 170, latest_at: new Date(Date.now() + 5000).toISOString() }));
  expect(screen.getByRole("status").textContent).toContain("确认来源为郑州");
});

it("labels a single sample group and historical data without claiming a winner", () => {
  render(<SteamRegionPanel status={status} report={{ ...report, regions: [target], latest: 170 }} en />);
  expect(screen.getByText(/Only one region/)).toBeTruthy();
  const history = screen.getByRole("button", { name: "Region history and sample counts" });
  expect(history.getAttribute("aria-expanded")).toBe("false");
  fireEvent.click(history);
  expect(history.getAttribute("aria-expanded")).toBe("true");
  expect(screen.getByText(/reference only/)).toBeTruthy();
  expect(screen.queryByText("Suggested region")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "Try Los Angeles" }));
  expect(screen.getByRole("status").textContent).toContain("choose Los Angeles");
});

it("keeps CDN selection independent when no log is available", () => {
  render(<SteamRegionPanel status={status} report={{ ...report, regions: [], history: [], target: 0, state: "unavailable" }} en />);
  expect(screen.getByText(/CDN selection works independently/)).toBeTruthy();
  expect(screen.queryByText("30-day median")).toBeNull();
});

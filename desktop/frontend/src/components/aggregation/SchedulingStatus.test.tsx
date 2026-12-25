// @vitest-environment jsdom

import { cleanup, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AdapterRuntime, EngineSnapshot } from "../../platform/contracts";
import { SchedulingStatus } from "./SchedulingStatus";

const language = vi.hoisted(() => ({ locale: "zh" }));
vi.mock("../../i18n/i18n", () => ({ useI18n: () => language }));

afterEach(() => { cleanup(); language.locale = "zh"; });

function link(id: string, standby?: string): AdapterRuntime {
  return {
    id, download_bps: 0, upload_bps: 0, connections: 0, bytes_down: 0, bytes_up: 0, health_state: "healthy",
    scheduling: { sample_age_ms: 1000, allocation_share: .5, active_downloads: 4,
      activity: { downloading: 2, pending: 1, standby } },
  };
}

function panel(links: AdapterRuntime[], stale = false) {
  const snapshot = { scheduling_state: "warming-up", adapters: links, stale } as EngineSnapshot;
  return <SchedulingStatus snapshot={snapshot} adapters={[]} />;
}

describe("TCP scheduling status", () => {
  it("separates downloads from dials and hides shares while a helper is waiting", () => {
    const cell = link("手机", "busy");
    const { rerender } = render(panel([link("有线"), cell]));
    expect(screen.getByText("当前仅一条线路接收常规新连接。")).toBeTruthy();
    expect(screen.getAllByText("2 条下载中 · 1 条连接中")).toHaveLength(2);
    expect(screen.getByText(/按需待命/)).toBeTruthy();
    expect(screen.queryByText(/^目标份额 \d+%$/)).toBeNull();
    rerender(panel([link("有线"), link("手机")]));
    expect(screen.queryByText(/按需待命/)).toBeNull();
    expect(screen.getAllByText("目标份额 50%")).toHaveLength(2);
  });

  it("shows a destination-specific restriction separately from standby and quota", () => {
    language.locale = "en";
    const main = link("LAN");
    main.scheduling!.activity!.no_reply = true;
    const capped = link("Mobile", "busy");
    capped.quota = "month";
    render(panel([main, capped, link("Backup", "backup"), link("Wi-Fi", "unavailable")]));
    expect(within(screen.getByText("LAN").parentElement!).getByText(/unresponsive destinations/)).toBeTruthy();
    expect(screen.getByText("Usage limit reached")).toBeTruthy();
    expect(screen.queryByText(/until parallel downloads/)).toBeNull();
    expect(screen.getByText("On standby for failover")).toBeTruthy();
    expect(screen.getByText(/Temporarily unavailable/)).toBeTruthy();
  });

  it("keeps the combined count from older engines and hides stale telemetry", () => {
    const old = link("WAN");
    delete old.scheduling!.activity;
    const { rerender } = render(panel([old]));
    expect(screen.getByText("4 条下载或待连接")).toBeTruthy();
    rerender(panel([old], true));
    expect(screen.queryByText("TCP 调度")).toBeNull();
  });
});

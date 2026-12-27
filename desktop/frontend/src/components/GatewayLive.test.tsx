// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { Profiler } from "react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { GatewayLive } from "./GatewayLive";

const api = vi.hoisted(() => ({ snapshot: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: { engine: api } }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
const inventory = [
  { if_index: 2, name: "Wired", source_ipv4: "192.168.1.11" },
  { if_index: 3, name: "Wi-Fi", source_ipv4: "192.168.2.10" },
];
const path = (if_index: number) => ({
  if_index, exit_id: "remote_gw_live", state: "active", tcp: 2, udp: 1,
  down_bps: 12100000, up_bps: 256000, rtt_ms: 31, sampled_at: new Date().toISOString(),
});
const session = { phase: "running", mode: "tun", started_at: "session" };
const live = () => render(<GatewayLive exit="remote_gw_live" inventory={inventory} />);
const tick = async (ms = 0) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
beforeEach(() => {
  vi.useFakeTimers();
  api.snapshot.mockReset();
});
afterEach(() => { cleanup(); vi.useRealTimers(); });

it("separates two servers on the same adapter under a single logical exit", async () => {
  api.snapshot.mockImplementation(async () => ({ ...session, gateway_paths: [
    { ...path(2), server_id: "gw_a", rtt_ms: 30 }, { ...path(2), server_id: "gw_b", rtt_ms: 120 },
  ] }));
  const { container } = live();
  await tick();
  await tick(1000);
  expect(screen.getByText("gw_a")).toBeTruthy();
  expect(screen.getByText("gw_b")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "Latency" }));
  const lines = Array.from(container.querySelectorAll("[data-metric=rtt_ms]"), p => p.getAttribute("d"));
  expect(lines).toHaveLength(2);
  expect(lines[0]).not.toEqual(lines[1]);
  expect(lines.every(line => line?.includes("L"))).toBe(true);
});

it("groups samples by exit, formats live bit rates and suppresses stale metrics", async () => {
  api.snapshot.mockResolvedValue({ ...session, gateway_paths: [
    path(2), { ...path(3), state: "degraded", down_bps: 500000, rtt_ms: 0 }, { ...path(7), exit_id: "remote_other" },
  ] });
  const { container } = live();
  await tick();
  expect(screen.getByText("12.60 Mbps")).toBeTruthy();
  expect(screen.getByText("512.0 Kbps")).toBeTruthy();
  expect(screen.getByText("Degraded")).toBeTruthy();
  expect(container.querySelectorAll(".gw-live-row")).toHaveLength(2);
  expect(container.querySelectorAll(".gw-last-sample")).toHaveLength(4);
  const first = within(screen.getByText("Wired").parentElement!.parentElement!);
  expect(first.getByText("31 ms")).toBeTruthy();
  expect(first.getByText("2 / 1")).toBeTruthy();
  api.snapshot.mockReturnValue(new Promise(() => {}));
  await tick(4100);
  expect(screen.getAllByText("Stale")).toHaveLength(2);
  expect(screen.getByText("No current path data")).toBeTruthy();
  expect(container.querySelectorAll(".gw-last-sample")).toHaveLength(0);
  expect(screen.queryByText("31 ms")).toBeNull();
  expect(screen.queryByText("12.60 Mbps")).toBeNull();
});

it("does not duplicate snapshots, switches trends and suspends updates on pause or unmount", async () => {
  const original = { ...session, gateway_paths: [path(2)] };
  api.snapshot.mockResolvedValueOnce(original).mockResolvedValueOnce(original)
    .mockImplementation(async () => ({ ...session, gateway_paths: [path(2)] }));
  const { container, unmount } = live();
  await tick(1050);
  const plot = (field: string) => container.querySelector('[data-metric='+field+']')?.getAttribute("d");
  expect(plot("down_bps")).not.toContain("L");
  await tick(1000);
  expect(plot("down_bps")).toContain("L");
  fireEvent.click(screen.getByRole("radio", { name: "Latency" }));
  expect(plot("rtt_ms")).toContain("L");
  fireEvent.click(screen.getByRole("button", { name: "Pause updates" }));
  await tick(6000);
  expect(api.snapshot).toHaveBeenCalledTimes(3);
  expect(screen.getByText("Updates paused")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Resume updates" }));
  await tick();
  expect(api.snapshot).toHaveBeenCalledTimes(4);
  unmount();
  await tick(5000);
  expect(api.snapshot).toHaveBeenCalledTimes(4);
});

it("polls every second without repainting duplicate rows and applies corrections at the original timestamp", async () => {
  let sample = path(2);
  api.snapshot.mockImplementation(async () => ({ ...session, gateway_paths: [{ ...sample }] }));
  const commits = vi.fn();
  const { container } = render(<Profiler id="live" onRender={commits}>
    <GatewayLive exit="remote_gw_live" inventory={inventory} />
  </Profiler>);
  await tick();
  await tick(1000);
  commits.mockClear();
  await tick(1000);
  expect(api.snapshot).toHaveBeenCalledTimes(3);
  expect(commits).not.toHaveBeenCalled();
  sample = { ...sample, down_bps: 12300000 };
  await tick(1000);
  expect(screen.getAllByText("12.30 Mbps")).toHaveLength(2);
  expect(container.querySelector("[data-metric=down_bps]")?.getAttribute("d")).not.toContain("L");
  await tick(1100);
  expect(screen.getByText("Stale")).toBeTruthy();
});

it("keeps polling stopped sessions without committing the same idle state each second", async () => {
  api.snapshot.mockImplementation(async () => ({ mode: "tun", phase: "stopped" }));
  const commits = vi.fn();
  render(<Profiler id="idle" onRender={commits}><GatewayLive inventory={inventory} /></Profiler>);
  await tick();
  await tick(1000);
  commits.mockClear();
  await tick(3000);
  expect(api.snapshot).toHaveBeenCalledTimes(5);
  expect(commits).not.toHaveBeenCalled();
});

it("distinguishes stopped, inactive, idle, offline and failed states without retaining old traffic", async () => {
  api.snapshot.mockResolvedValueOnce({ mode: "tun", phase: "stopped" })
    .mockResolvedValueOnce(session)
    .mockResolvedValueOnce({ ...session, phase: "degraded", gateway_paths: [
      { ...path(2), state: "idle", tcp: 0, udp: 0 }, { ...path(3), state: "offline" },
    ] })
    .mockRejectedValueOnce(new Error("private diagnostics"));
  live();
  await tick();
  expect(screen.getByText(/start TUN/)).toBeTruthy();
  await tick(1000);
  expect(screen.getByText(/inactive/)).toBeTruthy();
  await tick(1000);
  expect(screen.getByText("Offline")).toBeTruthy();
  expect(screen.getByText("Idle")).toBeTruthy();
  expect(screen.getAllByText("12.10 Mbps")).toHaveLength(2);
  await tick(1000);
  expect(screen.getByText(/Retrying/)).toBeTruthy();
  expect(screen.queryByText("12.10 Mbps")).toBeNull();
  expect(screen.queryByText(/private diagnostics/)).toBeNull();
});

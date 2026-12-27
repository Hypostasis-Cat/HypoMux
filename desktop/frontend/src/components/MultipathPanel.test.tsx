// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, renderHook, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { GatewayPage } from "../pages/GatewayPage";
import { useGatewaySession } from "../state/useGatewaySession";
import { PageActivity } from "./shell/PageActivity";

const api = vi.hoisted(() => ({ status: vi.fn(), start: vi.fn(), stop: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: {
  engine: { snapshot: async () => ({ phase: "stopped", mode: "tun" }) },
  gateway: { setup: async () => ({ state: "ok", revision: "empty" }) }, multipath: api, routing: { snapshot: async () => ({ outbounds: [], rules: [] }) },
} }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../preview/enabled", () => ({ designPreviewEnabled: () => false }));

const idle = { state: "idle", plan_path: "config/multipath/plan.json" };
const running = { state: "running", mode: "independent", scheduler: "adaptive" };
const listening = { state: "listening", mode: "proxy", scheduler: "balanced", exit_id: "remote_lab",
  target: "1.1.1.1:443", expires_at: "2099-01-01T00:00:00Z",
  proxy: { address: "127.0.0.1:56123", user: "temporary", password: "temporary-test-secret" } };
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const visible = (active: boolean) => <PageActivity.Provider value={active}><GatewayPage /></PageActivity.Provider>;
const open = (name: "Temporary proxy" | "Performance") => fireEvent.click(screen.getByRole("tab", { name }));
const ready = () => waitFor(() => expect(button("Run test")).toHaveProperty("disabled", false));
beforeEach(() => {
  vi.resetAllMocks();
  api.status.mockResolvedValue(idle);
  api.stop.mockResolvedValue(idle);
});
afterEach(cleanup);

it("runs only on demand and displays delivered shares separately from adaptive estimates", async () => {
  api.start.mockResolvedValue(running);
  api.status.mockResolvedValueOnce(idle).mockResolvedValue({ ...running, state: "completed", result: {
    direction: "download", mbps: 1.9, bytes: 1572864, max_gap_ms: 28,
    paths: [{ bytes: 1179732, rtt_ms: 16 }, { bytes: 393244, rtt_ms: 22 }],
    adaptive: { state: "independent", strategy: "multi", single_mbps: 1.28, joint_mbps: 2.54, rounds: 2, primary: 0 },
  } });
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  await screen.findByText(idle.plan_path);
  expect(api.start).not.toHaveBeenCalled();
  expect(button("Node pairing and TUN routing").getAttribute("aria-expanded")).toBe("false");
  fireEvent.click(button("Node pairing and TUN routing"));
  expect(await screen.findByText(/remote_exits.*if_index and source_ipv4/)).toBeTruthy();
  expect(screen.getByText(/start or restart TUN.*Dual-stack gateways bond TCP and UDP to public IPv4 and IPv6 destinations/)).toBeTruthy();
  expect(screen.getByText(/Temporary proxies still require one IPv4 TCP destination/)).toBeTruthy();
  open("Performance");
  await ready();
  expect(screen.getByRole("region", { name: "Multipath test" })).toBeTruthy();
  expect(screen.getByText("Simulated download · 1.5 MiB")).toBeTruthy();
  expect(api.start).not.toHaveBeenCalled();
  fireEvent.click(button("Run test"));
  await screen.findByText("Content verified");
  expect(api.start.mock.calls).toEqual([[{ mode: "independent", scheduler: "adaptive" }]]);
  expect(screen.getByText("Gain at tested rates")).toBeTruthy();
  for (const metric of ["1.90", "1.28", "2.54", "75.0%", "25.0%"]) expect(screen.getByText(metric)).toBeTruthy();
  expect(screen.getAllByRole("meter").map(m => m.getAttribute("aria-valuetext"))).toEqual(["75.0%", "25.0%"]);
  expect(screen.getByRole("meter", { name: /Path 1.*unique delivery/ })).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "Paired exit" }));
  expect(screen.queryByRole("meter")).toBeNull();
  expect(screen.getByText("Upload to node · 1 MiB")).toBeTruthy();
  expect(api.start).toHaveBeenCalledOnce();
});

it("reports a verified short upload without inferring a bottleneck from one sample", async () => {
  api.status.mockResolvedValue({ ...running, mode: "paired", state: "completed", exit_id: "remote_ab", result: {
    direction: "upload", mbps: 1.9, bytes: 1048576, max_gap_ms: 42,
    paths: [{ bytes: 524340, rtt_ms: 40 }, { bytes: 524288, rtt_ms: 52 }],
    adaptive: { state: "unknown", strategy: "multi", single_mbps: 1.27, joint_mbps: 1.3, rounds: 1, primary: 0 },
  } });
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  open("Performance");
  await screen.findByText("Insufficient samples");
  expect(screen.getByText("Content verified")).toBeTruthy();
  expect(screen.queryByText("Likely shared bottleneck")).toBeNull();
});

it("resumes a shared test and cancels without restarting", async () => {
  api.status.mockResolvedValue({ ...running, mode: "shared" });
  const view = render(visible(false));
  fireEvent.click(button("Advanced tools"));
  expect(api.status).not.toHaveBeenCalled();
  view.rerender(visible(true));
  open("Performance");
  await screen.findByText(/sharing a 1.12 Mbps/);
  fireEvent.click(button("Cancel test"));
  await ready();
  expect(api.stop.mock.calls).toEqual([[]]);
  fireEvent.click(screen.getByRole("radio", { name: "Paired exit" }));
  fireEvent.click(screen.getByRole("radio", { name: "Local" }));
  expect(screen.getByText(/sharing a 1.12 Mbps/)).toBeTruthy();
  expect(api.start).not.toHaveBeenCalled();
});

it("keeps a failed trial scoped to its settings while switching modes", async () => {
  api.status.mockResolvedValue({ ...running, state: "error", mode: "paired", exit_id: "remote_lab", error: "plan" });
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  open("Performance");
  await screen.findByText(/Check the pairing plan/);
  fireEvent.click(screen.getByRole("radio", { name: "Local" }));
  expect(screen.queryByRole("alert")).toBeNull();
  fireEvent.click(screen.getByRole("radio", { name: "Paired exit" }));
  expect(screen.getByText(/Check the pairing plan/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "remote_other" } });
  expect(screen.queryByRole("alert")).toBeNull();
  expect(api.start).not.toHaveBeenCalled();
});

it("validates paired IDs and never sends the local plan or a stale target", async () => {
  api.start.mockResolvedValue({ state: "error", error: "plan" });
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  await screen.findByText(idle.plan_path);
  open("Temporary proxy");
  expect(screen.getByText(/Up to 10 minutes/)).toBeTruthy();
  expect(screen.getByText(/stays active after leaving this page/)).toBeTruthy();
  fireEvent.change(screen.getByLabelText("Fixed target"), { target: { value: "example.test:443" } });
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "remote_lab" } });
  expect(button("Start proxy")).toHaveProperty("disabled", true);
  fireEvent.change(screen.getByLabelText("Fixed target"), { target: { value: "1.1.1.1:443" } });
  expect(button("Start proxy")).toHaveProperty("disabled", false);
  open("Performance");
  fireEvent.click(screen.getByRole("radio", { name: "Paired exit" }));
  expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("value", "");
  expect(screen.queryByLabelText("Fixed target")).toBeNull();
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "../plan" } });
  expect(button("Run test")).toHaveProperty("disabled", true);
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "remote_node" } });
  fireEvent.click(button("View pairing"));
  expect(screen.getByText(idle.plan_path)).toBeTruthy();
  open("Temporary proxy");
  expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("value", "remote_lab");
  expect(screen.getByLabelText("Fixed target")).toHaveProperty("value", "1.1.1.1:443");
  open("Performance");
  expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("value", "remote_node");
  fireEvent.click(button("Run test"));
  await screen.findByText(/Check the pairing plan/);
  expect(api.start.mock.calls).toEqual([[{ mode: "paired", scheduler: "adaptive", exit_id: "remote_node" }]]);
});

it("reuses unchanged proxy replies, accepts credential rotation and stops polling off-page", async () => {
  vi.useFakeTimers();
  try {
    let password = listening.proxy.password;
    api.status.mockImplementation(async () => ({ ...listening, proxy: { ...listening.proxy, password } }));
    const { result, rerender } = renderHook(active => useGatewaySession(active), { initialProps: true });
    const advance = (ms: number) => act(async () => { await vi.advanceTimersByTimeAsync(ms); });
    await advance(0);
    const original = result.current;
    expect(api.status).toHaveBeenCalledTimes(1);
    expect(original.status?.proxy?.password).toBe(password);
    await advance(2000);
    expect(api.status).toHaveBeenCalledTimes(3);
    expect(result.current.status).toBe(original.status);
    expect(result.current.drafts).toBe(original.drafts);
    password = "rotated-test-secret";
    await advance(1000);
    expect(result.current.status?.proxy?.password).toBe(password);
    rerender(false);
    expect(result.current.status).toBeUndefined();
    api.status.mockClear();
    await advance(3000);
    expect(api.status).not.toHaveBeenCalled();
    rerender(true);
    await advance(0);
    expect(result.current.status?.proxy?.password).toBe(password);
  } finally { vi.useRealTimers(); }
});

it("keeps the live proxy password hidden until requested and drops it on navigation or stop", async () => {
  api.status.mockResolvedValue(listening);
  const view = render(visible(true));
  fireEvent.click(button("Advanced tools"));
  open("Temporary proxy");
  await screen.findByText(listening.proxy.address);
  expect(screen.queryByText(listening.proxy.password)).toBeNull();
  fireEvent.click(button("Show password"));
  expect(screen.getByText(listening.proxy.password)).toBeTruthy();
  view.rerender(visible(false));
  expect(screen.queryByText(listening.proxy.password)).toBeNull();
  expect(api.stop).not.toHaveBeenCalled();
  view.rerender(visible(true));
  await screen.findByText(listening.proxy.address);
  expect(screen.queryByText(listening.proxy.password)).toBeNull();
  fireEvent.click(button("Stop proxy"));
  await waitFor(() => expect(button("Start proxy")).toHaveProperty("disabled", false));
  expect(screen.queryByText(listening.proxy.address)).toBeNull();
  expect(api.stop.mock.calls).toEqual([[]]);
});

it("hides the proxy password across tabs and only offers stop controls for the active task", async () => {
  api.status.mockResolvedValue(listening);
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  open("Temporary proxy");
  fireEvent.click(await screen.findByRole("button", { name: "Show password" }));
  expect(screen.getByText(listening.proxy.password)).toBeTruthy();
  open("Performance");
  expect(screen.queryByText(listening.proxy.password)).toBeNull();
  expect(screen.queryByRole("button", { name: /Stop proxy|Cancel test/ })).toBeNull();
  expect(button("Run test")).toHaveProperty("disabled", true);
  fireEvent.click(button("Run test"));
  fireEvent.click(button("View proxy"));
  expect(screen.getByText(listening.proxy.address)).toBeTruthy();
  expect(screen.queryByText(listening.proxy.password)).toBeNull();
  expect(api.start).not.toHaveBeenCalled();
  expect(api.stop).not.toHaveBeenCalled();

  api.status.mockResolvedValue(idle);
  fireEvent.click(button("Stop proxy"));
  await waitFor(() => expect(button("Start proxy")).toHaveProperty("disabled", false));
  api.start.mockResolvedValue(running);
  api.status.mockResolvedValue(running);
  open("Performance");
  fireEvent.click(button("Run test"));
  await screen.findByRole("button", { name: "Cancel test" });
  open("Temporary proxy");
  expect(screen.queryByRole("button", { name: /Stop proxy|Cancel test/ })).toBeNull();
  expect(button("Start proxy")).toHaveProperty("disabled", true);
  fireEvent.click(button("Start proxy"));
  fireEvent.click(button("View test"));
  expect(button("Cancel test")).toBeTruthy();
  expect(api.start).toHaveBeenCalledOnce();
  expect(api.stop).toHaveBeenCalledOnce();
});

it("starts only a fixed public target and rechecks the Agent after an uncertain stop", async () => {
  api.status.mockResolvedValueOnce(idle).mockResolvedValue(listening);
  api.start.mockResolvedValue(listening);
  api.stop.mockRejectedValue(new Error("transport failure"));
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  await screen.findByText(idle.plan_path);
  open("Temporary proxy");
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "remote_lab" } });
  const target = screen.getByLabelText("Fixed target");
  for (const value of ["localhost:443", "127.0.0.1:443", "192.168.1.1:443", "192.0.2.1:443", "100.64.1.1:443", "1.1.1.1:22", "256.1.2.3:443"]) {
    fireEvent.change(target, { target: { value } });
    expect(button("Start proxy")).toHaveProperty("disabled", true);
  }
  fireEvent.change(target, { target: { value: listening.target } });
  fireEvent.click(button("Start proxy"));
  await screen.findByText(listening.proxy.address);
  expect(api.start.mock.calls).toEqual([[{ mode: "proxy", scheduler: "adaptive", exit_id: "remote_lab", target: listening.target }]]);
  api.status.mockResolvedValue(idle);
  fireEvent.click(button("Stop proxy"));
  await screen.findByText(/Could not confirm/);
  await waitFor(() => expect(button("Start proxy")).toHaveProperty("disabled", false));
  expect(screen.queryByText(listening.proxy.address)).toBeNull();
  expect(api.stop).toHaveBeenCalledOnce();
});

it("can recover after a failed read and never retries an uncertain start", async () => {
  api.status.mockRejectedValueOnce(new Error("raw status failure"));
  api.start.mockRejectedValue(new Error("raw start failure"));
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
  open("Performance");
  await ready();
  fireEvent.click(button("Run test"));
  await screen.findByText(/Could not confirm/);
  await ready();
  expect(api.start).toHaveBeenCalledOnce();
  expect(api.status).toHaveBeenCalledTimes(3);
  expect(screen.queryByText(/raw .* failure/)).toBeNull();
});

it("does not restore stale credentials after the page was hidden", async () => {
  let resolve!: (value: typeof listening) => void;
  api.status.mockReturnValueOnce(new Promise(done => { resolve = done; }));
  const view = render(visible(true));
  fireEvent.click(button("Advanced tools"));
  open("Temporary proxy");
  view.rerender(visible(false));
  view.rerender(visible(true));
  await waitFor(() => expect(screen.getByLabelText("Fixed target")).toHaveProperty("disabled", false));
  await act(async () => resolve(listening));
  expect(screen.queryByText(listening.proxy.address)).toBeNull();
  expect(screen.queryByRole("button", { name: "Show password" })).toBeNull();
});

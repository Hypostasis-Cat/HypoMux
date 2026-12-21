// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import App from "./App";

const core = vi.hoisted(() => ({ snapshot: vi.fn(), start: vi.fn() }));
vi.mock("./platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("./platform/desktop", () => ({
  desktopPlatform: {
    showStartup: async () => {},
    setWindowAppearance: async () => ({ applied: true, fallback: false }),
  },
}));
vi.mock("./platform/services", () => ({
  withServiceTimeout: <T,>(request: Promise<T>) => request,
  appServices: {
    settings: { get: async () => ({ language: "en", weighted: false }), migrationStatus: async () => ({}) },
    adapters: { list: async () => [{
      id: "a", name: "Ethernet", description: "Wired", address: "192.0.2.1",
      selected: true, operational: true, weight: 1, kind: "ethernet",
    }] },
    diagnostics: { latest: async () => ({ results: [] }) },
    appearance: { load: async () => null, save: async () => {} },
    routing: { listProcesses: async () => [] },
    engine: {
      ...core,
      view: async () => ({ sequence: 1, snapshot: await core.snapshot() }),
      connections: async () => ({ phase: "running", mode: "proxy", connections: [{
        id: 1, adapter: "Ethernet", process: "test.exe", protocol: "tcp",
        domain: "test.example", target: "test.example:443", remote_ip: "192.0.2.2",
        remote_port: "443", outbound: "aggregation", outbound_detail: "Ethernet",
        started_at: new Date().toISOString(), bytes_up: 0, bytes_down: 0,
      }] }),
    },
  },
}));
vi.mock("./components/shell/TitleBar", () => ({ TitleBar: ({ children }: React.PropsWithChildren) => children }));
vi.mock("./components/shell/LaunchOverlay", () => ({ LaunchOverlay: () => null }));
vi.mock("./pages/ToolsPage", () => ({ ToolsPage: () => <div>Tools workspace</div> }));
// Keep background ticks out of the navigation scenario.
vi.mock("./platform/serialPoll", () => ({ startSerialPoll: () => () => {} }));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  localStorage.clear();
});

it("finishes a start across navigation and shares one telemetry sample with connections", async () => {
  vi.stubGlobal("ResizeObserver", class { observe() {} disconnect() {} unobserve() {} });
  vi.stubGlobal("matchMedia", () => ({
    matches: false, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {},
  }));
  localStorage.setItem("hypomux.language", "en");
  const stopped = { phase: "stopped", mode: "proxy", weighted: false, download_bps: 0, upload_bps: 0, connections: 0 };
  // Agent telemetry uses the inventory ID. Core connection rows still carry
  // the interface name, which must resolve to that same adapter on the UI.
  const running = { ...stopped, phase: "running", connections: 1,
    adapters: [{ id: "a", download_bps: 400, upload_bps: 100, connections: 1 }] };
  core.snapshot.mockResolvedValue(stopped);
  let finish!: (value: typeof running) => void;
  core.start.mockReturnValue(new Promise<typeof running>(resolve => { finish = resolve; }));

  render(<App />);
  const button = (name: string) => screen.getByRole("button", { name });
  const link = "View active connections for Ethernet";
  await screen.findByRole("button", { name: link });
  await act(async () => { fireEvent.click(button("Start network service")); });
  expect(core.start).toHaveBeenCalledTimes(1);
  fireEvent.click(button("Tools"));
  expect(await screen.findByText("Tools workspace")).toBeTruthy();
  expect(screen.queryByRole("button", { name: link })).toBeNull();

  core.snapshot.mockResolvedValue(running);
  await act(async () => finish(running));
  const samples = core.snapshot.mock.calls.length;
  fireEvent.click(button("Aggregate"));
  expect(button("Stop network service")).toBeTruthy();
  fireEvent.click(button(link));
  expect(await screen.findByText("test.example", {}, { timeout: 5000 })).toBeTruthy();
  const list = within(screen.getByRole("region", { name: "Active connections list" }));
  expect(list.getByText("400 B/s")).toBeTruthy();
  expect(list.getByText("100 B/s")).toBeTruthy();
  expect(core.snapshot).toHaveBeenCalledTimes(samples);
}, 15000);

// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppNotificationProvider } from "../components/notifications/AppNotifications";
import type { HomeAdapter } from "../state/useEngineState";
import { HomePage } from "./HomePage";
import { dismissStartupWarningsToday, startupWarningsDismissedToday } from "../state/startupWarningReminder";

const mocks = vi.hoisted(() => ({
  useEngineState: vi.fn(),
}));

vi.mock("../state/useEngineState", () => ({
  useEngineState: mocks.useEngineState,
}));

vi.mock("../i18n/i18n", () => ({
  useI18n: () => ({
    locale: "en",
    t: (key: string) => ({
      home_bw_column: "Weight",
      home_bw_column_hint: "Adjust adapter weight",
      home_refresh_tip: "Refresh",
      home_select_all: "Select all",
      home_deselect_all: "Deselect all",
    })[key] ?? key,
  }),
}));

const NotificationTestProvider = ({ children }: PropsWithChildren) => (
  <AppNotificationProvider>{children}</AppNotificationProvider>
);

const renderPage = (ui: ReactElement) => render(ui, { wrapper: NotificationTestProvider });

const adapter: HomeAdapter = {
  id: "Ethernet",
  name: "Ethernet",
  description: "Realtek PCIe",
  address: "192.0.2.10",
  prefix_length: 24,
  if_index: 7,
  dns_servers: ["192.0.2.1"],
  metric: 25,
  automatic_metric: true,
  selected: true,
  weight: 3,
  kind: "ethernet",
  operational: true,
  downloadBPS: 1024,
  uploadBPS: 512,
  connections: 2,
  bytesDown: 4096,
  bytesUp: 2048,
  health: "healthy",
};

const engineState = () => ({
  phase: "stopped",
  mode: "proxy",
  weighted: false,
  systemProxyTakeover: true,
  adapters: [adapter],
  visibleAdapters: [adapter],
  hiddenAdapterCount: 0,
  hiddenSelectedCount: 0,
  selected: [adapter],
  totalWeight: adapter.weight,
  history: Array.from({ length: 18 }, () => 0),
  loading: false,
  refreshing: false,
  preview: false,
  transitioning: false,
  coreConnected: true,
  coreVersion: "test",
  coreElevated: false,
  ports: { socks: 10800, http: 10801 },
  totalDownload: adapter.downloadBPS,
  totalUpload: adapter.uploadBPS,
  totalConnections: adapter.connections,
  sessionBytes: adapter.bytesDown + adapter.bytesUp,
  setMode: vi.fn(),
  setWeighted: vi.fn(),
  toggleEngine: vi.fn(),
  toggleAdapter: vi.fn(),
  updateWeight: vi.fn(),
  selectAll: vi.fn(),
  refreshAdapters: vi.fn(),
});

describe("HomePage adapter interactions", () => {
  it("shows the missing link even after it leaves the list and only reports verified recovery", () => {
    const state = (phase: string) => ({ ...engineState(), phase: "running", snapshot: { link_recoveries: [{ name: "USB LAN", phase }] } });
    mocks.useEngineState.mockReturnValue(state("waiting"));
    const { rerender } = renderPage(<HomePage />);
    expect(screen.getByText("USB LAN").parentElement?.textContent).toContain("Disconnected");
    expect(screen.getByText("USB LAN").closest(".alert--warning")).toBeTruthy();
    mocks.useEngineState.mockReturnValue(state("recovering"));
    rerender(<HomePage />);
    expect(screen.getByText(/Rejoining/)).toBeTruthy();
    expect(screen.queryByText("Aggregation restored")).toBeNull();
    mocks.useEngineState.mockReturnValue(state("restored"));
    rerender(<HomePage />);
    expect(screen.getByText("Aggregation restored")).toBeTruthy();
    expect(screen.getByText("Aggregation restored").closest(".alert--success")).toBeTruthy();
    mocks.useEngineState.mockReturnValue({ ...state("restored"), phase: "stopped" });
    rerender(<HomePage />);
    expect(screen.queryByText("Aggregation restored")).toBeNull();
  });

  it("keeps the connections shortcut when idle and shows zeroes only for an actual session", () => {
    const empty = { ...engineState(), totalConnections: 0, sessionBytes: 0 };
    const onNavigate = vi.fn();
    mocks.useEngineState.mockReturnValue(empty);
    const { rerender } = renderPage(<HomePage onNavigate={onNavigate} />);
    expect(screen.queryByText("Session traffic")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Active connections" }));
    expect(onNavigate).toHaveBeenCalledWith("connections");

    mocks.useEngineState.mockReturnValue({ ...empty, phase: "running" });
    rerender(<HomePage onNavigate={onNavigate} />);
    expect(screen.getByText("Session traffic").parentElement?.textContent).toContain("0 B");
    expect(screen.getByRole("button", { name: "Active connections 0" })).toBeTruthy();
    mocks.useEngineState.mockReturnValue({ ...empty, telemetryError: "Timed out" });
    rerender(<HomePage onNavigate={onNavigate} />);
    expect(screen.getByRole("button", { name: "Active connections —" })).toBeTruthy();
  });

  it("keeps a zero Core reading until a manual change and never replaces missing TUN readings", () => {
    const tun = { download_bps: 8 * 1024 ** 2, upload_bps: 3072 };
    const total = { download_bps: 12 * 1024 ** 2, upload_bps: 4096 };
    const nic = { total, links: { Ethernet: total } };
    const state = {
      ...engineState(), mode: "tun", phase: "running", totalDownload: 0, totalUpload: 0, tun, nic,
      history: [1, 2].map(i => ({
        at: new Date(i * 1000).toISOString(), download_bps: 0, upload_bps: 0, links: { Ethernet: 0 }, tun, nic,
      })),
    };
    mocks.useEngineState.mockReturnValue(state);
    const { container, rerender } = renderPage(<HomePage />);
    const down = () => container.querySelector(".is-down .reading-value")?.textContent;
    const graph = () => screen.getByRole("slider", { name: "Traffic history" }).getAttribute("aria-valuetext");
    expect(screen.queryByRole("button", { name: "Auto" })).toBeNull();
    expect(screen.getByRole("radio", { name: "Aggregation", checked: true })).toBeTruthy();
    expect(down()).toBe("0.0MB/s");
    const quietHistory = Array.from({ length: 60 }, (_, i) => ({
      ...state.history[0], at: new Date((i + 1) * 1000).toISOString(),
    }));
    mocks.useEngineState.mockReturnValue({ ...state, history: quietHistory });
    rerender(<HomePage />);
    expect(down()).toBe("0.0MB/s");
    expect(graph()).toContain("Download 0 B/s");
    fireEvent.click(screen.getByRole("radio", { name: "TUN" }));
    expect(screen.getByRole("radio", { name: "TUN", checked: true })).toBeTruthy();
    expect(down()).toBe("8.0MB/s");
    expect(graph()).toContain("Download 8.0 MB/s · Upload 3 KB/s");
    expect(container.querySelector(".link-speed.is-down")?.textContent).toBe("12.0 MB/s");
    expect(container.querySelector(".session-volume strong")?.textContent).toBe("6 KB");
    mocks.useEngineState.mockReturnValue({ ...state, totalDownload: 4 * 1024 ** 2, totalUpload: 32768 });
    rerender(<HomePage />);
    expect(down()).toBe("8.0MB/s");
    mocks.useEngineState.mockReturnValue({ ...state, tun: undefined });
    rerender(<HomePage />);
    expect(screen.getByText("Waiting for TUN traffic data")).toBeTruthy();
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("—");
    expect(screen.getByRole("radio", { name: "TUN", checked: true })).toBeTruthy();
    mocks.useEngineState.mockReturnValue(state);
    rerender(<HomePage />);
    expect(down()).toBe("8.0MB/s");
    fireEvent.click(screen.getByRole("radio", { name: "Adapters" }));
    expect(screen.getByRole("radio", { name: "Adapters", checked: true })).toBeTruthy();
    expect(down()).toBe("12.0MB/s");
    expect(graph()).toContain("12.0 MB/s");
    fireEvent.click(screen.getByRole("radio", { name: "Aggregation" }));
    expect(down()).toBe("0.0MB/s");
    expect(graph()).toContain("Download 0 B/s");
    expect(state.toggleEngine).not.toHaveBeenCalled();
    expect(state.setMode).not.toHaveBeenCalled();
  });

  it("can read TUN without Windows counters and rejects outdated NIC totals or TUN data in proxy mode", () => {
    const rate = { download_bps: 6 * 1024 ** 2, upload_bps: 0 };
    const state = { ...engineState(), mode: "tun", phase: "degraded", totalDownload: 0, totalUpload: 0, history: [] };
    mocks.useEngineState.mockReturnValue({ ...state, tun: rate });
    const { container, rerender } = renderPage(<HomePage />);
    const down = () => container.querySelector(".is-down .reading-value")?.textContent;
    fireEvent.click(screen.getByRole("radio", { name: "TUN" }));
    expect(down()).toBe("6.0MB/s");
    expect(container.querySelector(".link-speed.is-down")?.textContent).toBe("—");
    mocks.useEngineState.mockReturnValue({ ...state, mode: "proxy", tun: rate, nic: { total: rate, links: { Ethernet: rate } } });
    rerender(<HomePage />);
    expect(screen.queryByRole("radio", { name: "TUN" })).toBeNull();
    expect(down()).toBe("0.0MB/s");
    fireEvent.click(screen.getByRole("radio", { name: "Adapters" }));
    expect(down()).toBe("6.0MB/s");
    mocks.useEngineState.mockReturnValue({ ...state, mode: "proxy", nic: { total: rate, links: { retired: rate } } });
    rerender(<HomePage />);
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("—");
    mocks.useEngineState.mockReturnValue({ ...state, tun: rate, telemetryError: "timeout" });
    rerender(<HomePage />);
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("—");
  });

  it("remembers manual selections independently across modes and page reloads", () => {
    const state = { ...engineState(), phase: "running", history: [] };
    localStorage.setItem("hypomux.home.rateSource.proxy", "tun");
    localStorage.setItem("hypomux.home.rateSource.tun", "auto");
    mocks.useEngineState.mockReturnValue(state);
    const page = renderPage(<HomePage />);
    expect(screen.getByRole("radio", { name: "Aggregation", checked: true })).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "Adapters" }));
    mocks.useEngineState.mockReturnValue({ ...state, mode: "tun" });
    page.rerender(<HomePage />);
    expect(screen.getByRole("radio", { name: "Aggregation", checked: true })).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "TUN" }));
    page.unmount();
    const reopened = renderPage(<HomePage />);
    expect(screen.getByRole("radio", { name: "TUN", checked: true })).toBeTruthy();
    mocks.useEngineState.mockReturnValue(state);
    reopened.rerender(<HomePage />);
    expect(screen.getByRole("radio", { name: "Adapters", checked: true })).toBeTruthy();
  });

  it("switches readings, graph and link speeds together without changing the active session", () => {
    const total = { download_bps: 48 * 1024 ** 2, upload_bps: 4 * 1024 ** 2 };
    const nic = { total, links: { Ethernet: total } };
    const history = [1, 2].map(i => ({
      at: new Date(i * 1000).toISOString(), download_bps: 1024, upload_bps: 512,
      links: { Ethernet: 1024 }, nic,
    }));
    const state = { ...engineState(), phase: "running", nic, history };
    mocks.useEngineState.mockReturnValue(state);
    const { container } = renderPage(<HomePage />);
    const down = () => container.querySelector(".is-down .reading-value")?.textContent;
    const up = () => container.querySelector(".is-up .reading-value")?.textContent;
    const link = () => container.querySelector(".link-speed.is-down")?.textContent;
    const graph = () => screen.getByRole("slider", { name: "Traffic history" }).getAttribute("aria-valuetext");
    const session = () => container.querySelector(".session-volume strong")?.textContent;
    const volume = session();
    expect(screen.getByRole("radio", { name: "Aggregation", checked: true })).toBeTruthy();
    expect(down()).toBe("1KB/s");
    expect(link()).toBe("1 KB/s");
    expect(graph()).toContain("1 KB/s");
    fireEvent.click(screen.getByRole("tab", { name: "15s" }));
    fireEvent.click(screen.getByRole("radio", { name: "Adapters" }));
    expect(down()).toBe("48.0MB/s");
    expect(up()).toBe("4.0MB/s");
    expect(link()).toBe("48.0 MB/s");
    expect(graph()).toContain("48.0 MB/s");
    expect(session()).toBe(volume);
    expect(screen.getByRole("button", { name: /Active connections 2/ })).toBeTruthy();
    expect(screen.getByRole("tab", { name: "15s", selected: true })).toBeTruthy();
    fireEvent.click(screen.getByRole("radio", { name: "Aggregation" }));
    expect(down()).toBe("1KB/s");
    expect(graph()).toContain("1 KB/s");
    expect(state.toggleEngine).not.toHaveBeenCalled();
    expect(state.toggleAdapter).not.toHaveBeenCalled();
    expect(state.setMode).not.toHaveBeenCalled();
  });

  it("does not substitute aggregate speeds or zero for unavailable adapter readings", () => {
    const state = { ...engineState(), phase: "degraded", history: [] };
    mocks.useEngineState.mockReturnValue(state);
    const { container, rerender } = renderPage(<HomePage />);
    fireEvent.click(screen.getByRole("radio", { name: "Adapters" }));
    expect(screen.getByText("Waiting for readings from all selected adapters")).toBeTruthy();
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("—");
    expect(container.querySelector(".link-speed.is-down")?.textContent).toBe("—");
    const idle = { download_bps: 0, upload_bps: 0 };
    mocks.useEngineState.mockReturnValue({ ...state, nic: { total: idle, links: { Ethernet: idle } } });
    rerender(<HomePage />);
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("0.0");
    expect(container.querySelector(".link-speed.is-down")?.textContent).toBe("0 B/s");
    mocks.useEngineState.mockReturnValue({ ...state, nic: { total: idle, links: { "old-id": idle } } });
    rerender(<HomePage />);
    expect(container.querySelector(".is-down .reading-value strong")?.textContent).toBe("—");
    expect(container.querySelector(".link-speed.is-down")?.textContent).toBe("—");
    expect(screen.getByRole("button", { name: "Stop network service" })).toBeTruthy();
  });

  it("keeps small, nonzero scheduling shares visible and announces an applied rescan", () => {
    const links = Array.from({ length: 12 }, (_, i) => ({
      ...adapter, id: String(i), name: "Adapter " + i, weight: i === 0 ? 1 : 100,
    }));
    mocks.useEngineState.mockReturnValue({
      ...engineState(), weighted: true, adapters: links, visibleAdapters: links, selected: links, totalWeight: 1101,
      refreshed: true,
    });
    renderPage(<HomePage />);
    expect(screen.getByText("Weight · <0.1%")).toBeTruthy();
    expect(screen.getAllByText("Weight · 9.1%")).toHaveLength(11);
    expect(screen.getByText("Rescan complete. 12 adapters shown.")).toBeTruthy();
    const status = screen.getByRole("button", { name: "Refresh" }).getAttribute("aria-describedby")!;
    expect(document.getElementById(status)?.textContent).toContain("12 adapters");
  });

  it("keeps feedback inside the card without inserting a banner or membership row", () => {
    const state = { ...engineState(), phase: "running", totalDownload: 0 };
    const changes = [{ id: adapter.id, name: adapter.name, selected: true }];
    mocks.useEngineState.mockReturnValue({ ...state, adapterFeedback: { status: "pending", changes } });
    const { rerender } = renderPage(<HomePage />);
    expect(screen.getByRole("article").getAttribute("aria-busy")).toBe("true");
    expect(screen.getByRole("article").classList.contains("has-pending")).toBe(true);
    expect(screen.queryByText(/Changes while running apply to new connections/)).toBeNull();
    const control = screen.getByRole("switch", { name: "Disable Ethernet" });
    control.focus();
    fireEvent.click(control);
    expect(state.toggleAdapter).not.toHaveBeenCalled();
    expect(document.activeElement).toBe(control);
    mocks.useEngineState.mockReturnValue({ ...state, adapterFeedback: { status: "success", changes } });
    rerender(<HomePage />);
    expect(screen.getByRole("article").classList.contains("has-success")).toBe(true);
    expect(document.activeElement).toBe(control);
    expect(screen.getByRole("article").getAttribute("aria-busy")).toBe("false");
    expect(screen.queryByText("Aggregation adapters updated")).toBeNull();
    expect(screen.queryByText("Added to aggregation")).toBeNull();
    expect(screen.queryByText(/Changes while running apply to new connections/)).toBeNull();
    expect((screen.getByRole("switch", { name: "Disable Ethernet" }) as HTMLInputElement).disabled).toBe(false);
  });

  beforeEach(() => {
    localStorage.clear();
    mocks.useEngineState.mockReturnValue(engineState());
  });

  afterEach(() => {
    cleanup();
    vi.clearAllMocks();
  });

  it("leaves the other nine switches active while one of ten links is being saved", () => {
    const adapters = Array.from({ length: 10 }, (_, i) => ({
      ...adapter, id: String(i), name: "Ethernet " + i, selected: i < 3,
    }));
    const state = { ...engineState(), phase: "running", adapters, visibleAdapters: adapters, selected: adapters.slice(0, 3) };
    const changes = [{ id: "2", name: "Ethernet 2", selected: true }];
    mocks.useEngineState.mockReturnValue({ ...state, adapterFeedback: { status: "pending", changes } });
    renderPage(<HomePage />);
    const switches = screen.getAllByRole("switch") as HTMLInputElement[];
    expect(switches).toHaveLength(10);
    expect(switches.every(control => !control.disabled)).toBe(true);
    fireEvent.click(switches[2]);
    expect(state.toggleAdapter).not.toHaveBeenCalled();
    fireEvent.click(switches[9]);
    expect(state.toggleAdapter).toHaveBeenCalledWith("9", true);
    expect(screen.getByRole("button", { name: "Select all" }).hasAttribute("disabled")).toBe(true);
  });

  it("opens a single link or all links without changing membership or leaving the page", () => {
    const state = engineState();
    const next = { ...adapter, id: "wifi", name: "Wi-Fi", description: "Wireless adapter" };
    const navigate = vi.fn();
    mocks.useEngineState.mockReturnValue({ ...state, visibleAdapters: [adapter, next] });
    renderPage(<HomePage onNavigate={navigate} />);
    const toggle = screen.getByRole("button", { name: "Show details for Wi-Fi" });
    fireEvent.click(toggle);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(document.getElementById(toggle.getAttribute("aria-controls")!)?.textContent).toContain(next.description);
    expect(screen.queryByRole("button", { name: "Collapse details for Ethernet" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Expand all" }));
    expect(screen.getAllByRole("button", { name: /Collapse details for/ })).toHaveLength(2);
    fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
    expect(screen.getAllByRole("button", { name: /Show details for/ })).toHaveLength(2);
    expect(state.toggleAdapter).not.toHaveBeenCalled();
    expect(navigate).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: /Active connections 2/ }));
    expect(navigate).toHaveBeenCalledWith("connections");
  });

  it("prevents emptying the live pool, but still permits a hidden link to carry traffic", () => {
    const state = { ...engineState(), phase: "running" };
    mocks.useEngineState.mockReturnValue(state);
    const { rerender } = renderPage(<HomePage />);
    const deselect = screen.getByRole("button", { name: "Deselect all" }) as HTMLButtonElement;
    expect(deselect.disabled).toBe(true);
    mocks.useEngineState.mockReturnValue({ ...state, hiddenAdapterCount: 1, hiddenSelectedCount: 1 });
    rerender(<HomePage />);
    expect(deselect.disabled).toBe(false);
    fireEvent.click(deselect);
    expect(state.selectAll).toHaveBeenCalledWith(false);
  });

  it("switches strategies and only exposes weights for weighted scheduling", async () => {
    const state = engineState();
    mocks.useEngineState.mockReturnValue(state);
    const { rerender } = renderPage(<HomePage />);
    const selector = screen.getByRole("button", { name: /Scheduling strategy$/ });
    expect(selector.textContent).toContain("Maximum speed first");
    expect(screen.queryByRole("textbox", { name: "Ethernet Weight" })).toBeNull();
    fireEvent.click(selector);
    fireEvent.click(screen.getByRole("option", { name: "Schedule by weight", description: "Split new connections by weight" }));
    expect(state.setWeighted).toHaveBeenLastCalledWith(true);
    mocks.useEngineState.mockReturnValue({ ...state, weighted: true });
    rerender(<HomePage />);
    expect((await screen.findByRole<HTMLInputElement>("textbox", { name: "Ethernet Weight" })).value).toBe("3");
    fireEvent.click(screen.getByRole("button", { name: "Increase Ethernet Weight" }));
    expect(state.updateWeight).toHaveBeenCalledWith("Ethernet", 4);
    fireEvent.click(selector);
    fireEvent.click(screen.getByRole("option", { name: "Maximum speed first" }));
    expect(state.setWeighted).toHaveBeenLastCalledWith(false);
  });

  it("selects the explicit experimental strategy without enabling manual weights", () => {
    const setStrategy = vi.fn();
    const state = { ...engineState(), strategy: "round-robin", setStrategy };
    mocks.useEngineState.mockReturnValue(state);
    const { rerender } = renderPage(<HomePage />);
    fireEvent.click(screen.getByRole("button", { name: /Scheduling strategy$/ }));
    fireEvent.click(screen.getByRole("option", { name: "Adaptive speed" }));
    expect(setStrategy).toHaveBeenCalledWith("adaptive-throughput");
    expect(state.setWeighted).not.toHaveBeenCalled();
    mocks.useEngineState.mockReturnValue({ ...state, strategy: "adaptive-throughput" });
    rerender(<HomePage />);
    expect(screen.getByRole("button", { name: /Scheduling strategy$/ }).textContent).toContain("Adaptive speed");
    expect(screen.queryByRole("textbox", { name: "Ethernet Weight" })).toBeNull();
  });

  it("selects low latency and explains the local failover limit", () => {
    const setStrategy = vi.fn();
    const state = { ...engineState(), strategy: "round-robin", setStrategy };
    mocks.useEngineState.mockReturnValue(state);
    const { rerender } = renderPage(<HomePage />);
    fireEvent.click(screen.getByRole("button", { name: /Scheduling strategy$/ }));
    fireEvent.click(screen.getByRole("option", { name: "Low latency first" }));
    expect(setStrategy).toHaveBeenCalledWith("latency-first");
    mocks.useEngineState.mockReturnValue({ ...state, strategy: "latency-first", phase: "running" });
    rerender(<HomePage />);
    expect(screen.getByRole("button", { name: /Scheduling strategy$/ }).textContent).toContain("Low latency first");
    expect(screen.getByText(/Game sessions may reconnect/, { selector: "p" })).toBeTruthy();
    expect(screen.queryByText(/Changes apply to new connections/)).toBeNull();
  });

  it.each(["starting", "stopping"])("locks the strategy while %s", (phase) => {
    mocks.useEngineState.mockReturnValue({ ...engineState(), phase, transitioning: phase === "starting" || phase === "stopping" });
    renderPage(<HomePage />);
    expect((screen.getByRole("button", { name: /Scheduling strategy$/ }) as HTMLSelectElement).disabled).toBe(true);
  });

  it.each(["running", "degraded"])("allows live scheduling edits while %s", async (phase) => {
    const state = { ...engineState(), phase, weighted: true };
    mocks.useEngineState.mockReturnValue(state);
    renderPage(<HomePage />);
    const selector = screen.getByRole("button", { name: /Scheduling strategy$/ }) as HTMLButtonElement;
    expect(selector.disabled).toBe(false);
    fireEvent.click(selector);
    fireEvent.click(screen.getByRole("option", { name: "Maximum speed first" }));
    expect(state.setWeighted).toHaveBeenCalledWith(false);
    fireEvent.click(await screen.findByRole("button", { name: "Increase Ethernet Weight" }));
    expect(state.updateWeight).toHaveBeenCalledWith("Ethernet", 4);
    fireEvent.click(screen.getByRole("switch", { name: "Disable Ethernet" }));
    expect(state.toggleAdapter).toHaveBeenCalledWith("Ethernet", false);
    expect(state.toggleEngine).not.toHaveBeenCalled();
  });

  it("explains hidden adapters and keeps the shared runtime list complete", () => {
    const virtual = { ...adapter, id: "vmware", name: "VMware", is_virtual: true };
    mocks.useEngineState.mockReturnValue({ ...engineState(), adapters: [virtual], selected: [virtual], visibleAdapters: [], hiddenAdapterCount: 1, hiddenSelectedCount: 1 });
    const onAdapterRuntimeChange = vi.fn();
    renderPage(<HomePage onAdapterRuntimeChange={onAdapterRuntimeChange} />);
    expect(screen.getByText("All active adapters are hidden")).toBeTruthy();
    expect(screen.getByRole("button", { name: "1 virtual hidden · 1 selected" })).toBeTruthy();
    expect(screen.queryByRole("article")).toBeNull();
    expect((screen.getByRole("button", { name: "Select all" }) as HTMLButtonElement).disabled).toBe(true);
    expect(onAdapterRuntimeChange).toHaveBeenCalledWith([virtual]);
  });

  it("opens active connections for the clicked adapter", () => {
    const onNavigate = vi.fn();
    renderPage(<HomePage onNavigate={onNavigate} />);

    fireEvent.click(screen.getByRole("button", { name: "View active connections for Ethernet" }));

    expect(onNavigate).toHaveBeenCalledOnce();
    expect(onNavigate).toHaveBeenCalledWith("connections", "Ethernet");
  });

  it("keeps connection navigation available and uses the card to select an inactive adapter", () => {
    const inactiveAdapter = { ...adapter, selected: false };
    const inactiveEngine = {
      ...engineState(),
      adapters: [inactiveAdapter],
      visibleAdapters: [inactiveAdapter],
      selected: [],
      totalWeight: 0,
    };
    mocks.useEngineState.mockReturnValue(inactiveEngine);
    const onNavigate = vi.fn();
    renderPage(<HomePage onNavigate={onNavigate} />);

    fireEvent.click(screen.getByRole("button", { name: "View active connections for Ethernet" }));
    fireEvent.click(screen.getByRole("article"));

    expect(onNavigate).toHaveBeenCalledWith("connections", "Ethernet");
    expect(inactiveEngine.toggleAdapter).toHaveBeenCalledWith("Ethernet", true);
  });

  it("keeps weight and membership editable during a weight-only save", async () => {
    const state = { ...engineState(), weighted: true };
    const changes = [{ id: adapter.id, name: adapter.name, weight: 3 }];
    mocks.useEngineState.mockReturnValue({ ...state, adapterFeedback: { status: "pending", changes } });
    renderPage(<HomePage />);
    expect(screen.getByRole("article").getAttribute("aria-busy")).toBe("true");
    const input = await screen.findByRole("textbox", { name: "Ethernet Weight" });
    input.focus();
    fireEvent.keyDown(input, { key: "ArrowUp" });
    expect(state.updateWeight).toHaveBeenCalledWith(adapter.id, 4);
    expect(document.activeElement).toBe(input);
    fireEvent.click(screen.getByRole("switch", { name: "Disable Ethernet" }));
    expect(state.toggleAdapter).toHaveBeenCalledWith(adapter.id, false);
  });

  it("keeps adapter controls from triggering connection navigation", async () => {
    mocks.useEngineState.mockReturnValue({ ...engineState(), weighted: true });
    const onNavigate = vi.fn();
    renderPage(<HomePage onNavigate={onNavigate} />);

    fireEvent.click(screen.getByRole("switch", { name: "Disable Ethernet" }));
    fireEvent.click(await screen.findByRole("button", { name: "Increase Ethernet Weight" }));

    expect(onNavigate).not.toHaveBeenCalled();
  });

  it("makes local-port-only proxy mode explicit", () => {
    mocks.useEngineState.mockReturnValue({ ...engineState(), systemProxyTakeover: false });
    renderPage(<HomePage />);

    expect(screen.getByText(/Local proxy ports only; Windows system proxy is unchanged/)).not.toBeNull();
  });

  it("offers cancellation of login startup even before a selected adapter is online", () => {
    const state = { ...engineState(), phase: "waiting_network", transitioning: true, selected: [], visibleAdapters: [] };
    mocks.useEngineState.mockReturnValue(state);
    renderPage(<HomePage />);
    expect(screen.getByText("Waiting for network")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Start network service" })).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Cancel wait" }));
    expect(state.toggleEngine).toHaveBeenCalledOnce();
  });

  it("clears the session alert on recovery without changing details that are being read", () => {
    const state = engineState();
    mocks.useEngineState.mockReturnValue({ ...state, phase: "failed", snapshot: { reason: "Failed to connect: timeout" } });
    const { rerender } = renderPage(<HomePage />);
    expect(screen.getByRole("alert").textContent).toContain("HM-E1001");
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    mocks.useEngineState.mockReturnValue({ ...state, phase: "running" });
    rerender(<HomePage />);
    expect(screen.getByRole("dialog").textContent).toContain("Failed to connect: timeout");
    fireEvent.click(screen.getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("shows unavailable telemetry and retries instead of presenting zero traffic", () => {
    const refreshTelemetry = vi.fn();
    const state = { ...engineState(), phase: "running", telemetryError: "Core read timed out", refreshTelemetry };
    mocks.useEngineState.mockReturnValue(state);
    const onEngineStatusChange = vi.fn();
    const { container, rerender } = renderPage(<HomePage onEngineStatusChange={onEngineStatusChange} />);
    expect(onEngineStatusChange).toHaveBeenLastCalledWith({ phase: "running", telemetryUnavailable: true });
    expect(screen.getByRole("alert").textContent).toContain("Live telemetry unavailable");
    expect(screen.getByRole("alert").textContent).toContain("Core read timed out");
    expect(screen.getByRole("article").textContent).not.toContain("1 KB/s");
    expect(container.querySelector(".throughput-display")?.textContent).toContain("—");
    fireEvent.click(screen.getByRole("button", { name: "Retry telemetry" }));
    expect(refreshTelemetry).toHaveBeenCalledOnce();
    mocks.useEngineState.mockReturnValue({ ...state, telemetryError: "" });
    rerender(<HomePage onEngineStatusChange={onEngineStatusChange} />);
    expect(onEngineStatusChange).toHaveBeenLastCalledWith({ phase: "running", telemetryUnavailable: false });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("article").textContent).toContain("1 KB/s");
  });

  it("publishes adapter readiness and engine phase to the shared runtime feed", () => {
    const onAdapterRuntimeChange = vi.fn();
    const onEngineStatusChange = vi.fn();
    mocks.useEngineState.mockReturnValue({ ...engineState(), loading: true, phase: "starting" });
    const { rerender } = renderPage(
      <HomePage
        onAdapterRuntimeChange={onAdapterRuntimeChange}
        onEngineStatusChange={onEngineStatusChange}
      />,
    );

    expect(onAdapterRuntimeChange).toHaveBeenLastCalledWith(undefined);
    expect(onEngineStatusChange).toHaveBeenLastCalledWith({ phase: "starting", telemetryUnavailable: false });

    mocks.useEngineState.mockReturnValue({ ...engineState(), adapters: [], selected: [], totalWeight: 0 });
    rerender(
      <HomePage
        onAdapterRuntimeChange={onAdapterRuntimeChange}
        onEngineStatusChange={onEngineStatusChange}
      />,
    );

    expect(onAdapterRuntimeChange).toHaveBeenLastCalledWith([]);
    expect(onEngineStatusChange).toHaveBeenLastCalledWith({ phase: "stopped", telemetryUnavailable: false });
  });

  const warningSnapshot = {
    ready: true,
    issues: [{ code: "foreign_network_risk", level: "warning", title: "Third-party network risk", detail: "Test risk" }],
  };
  const preflight = () => mocks.useEngineState.mock.calls[mocks.useEngineState.mock.calls.length - 1][1];

  it("explains a blocked start in English and keeps the original evidence available", async () => {
    renderPage(<HomePage />);
    let result: Promise<boolean>;
    act(() => {
      result = preflight()({ ready: false, issues: [
        { code: "engine_missing", level: "blocker", title: "聚合核心不可用", detail: "未找到 hypomux-engine.exe" },
      ] });
    });
    expect(screen.getByText("HypoMux Core is unavailable")).toBeTruthy();
    expect(screen.getByText(/Run the official HypoMux installer/)).toBeTruthy();
    expect(screen.queryByText(/未找到/)).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "View details" }));
    fireEvent.click(screen.getByRole("button", { name: /Show original.*engine_missing/ }));
    expect(screen.getByText(/未找到 hypomux-engine.exe/)).toBeTruthy();
    expect(screen.getByRole("button", { name: "Continue" }).hasAttribute("disabled")).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Go back" }));
    await expect(result!).resolves.toBe(false);
  });

  it("remembers the checkbox only after Continue and suppresses warnings after remount", async () => {
    const page = renderPage(<HomePage />);
    let result: Promise<boolean>;
    act(() => { result = preflight()(warningSnapshot); });
    expect(screen.getByText("Startup risks detected")).toBeTruthy();
    fireEvent.click(screen.getByRole("checkbox", { name: "Don't remind me again today" }));
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await expect(result!).resolves.toBe(true);
    expect(startupWarningsDismissedToday()).toBe(true);
    page.unmount();
    renderPage(<HomePage />);
    await act(async () => {
      expect(await preflight()(warningSnapshot)).toBe(true);
    });
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not remember the checkbox when the user goes back", async () => {
    renderPage(<HomePage />);
    let result: Promise<boolean>;
    act(() => { result = preflight()(warningSnapshot); });
    fireEvent.click(screen.getByRole("checkbox", { name: "Don't remind me again today" }));
    fireEvent.click(screen.getByRole("button", { name: "Go back" }));
    await expect(result!).resolves.toBe(false);
    expect(startupWarningsDismissedToday()).toBe(false);
    act(() => { result = preflight()(warningSnapshot); });
    expect(screen.getByRole<HTMLInputElement>("checkbox", { name: "Don't remind me again today" }).checked).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: "Continue" }));
    await expect(result!).resolves.toBe(true);
    expect(startupWarningsDismissedToday()).toBe(false);
  });

  it("still shows blockers and disables Continue even when today's warnings are muted", async () => {
    dismissStartupWarningsToday();
    renderPage(<HomePage />);
    let result: Promise<boolean>;
    act(() => {
      result = preflight()({ ready: false, issues: [{ code: "missing_core", level: "blocker", title: "Missing core", detail: "Test" }] });
    });
    expect(screen.getByText("Virtual NIC cannot start yet")).toBeTruthy();
    expect(screen.queryByRole("checkbox", { name: "Don't remind me again today" })).toBeNull();
    expect(screen.getByRole("button", { name: "Continue" }).hasAttribute("disabled")).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Go back" }));
    await expect(result!).resolves.toBe(false);
  });
});

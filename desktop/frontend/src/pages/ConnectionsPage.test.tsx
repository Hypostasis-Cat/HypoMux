import { PageActivity } from "../components/shell/PageActivity";
// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import type { PropsWithChildren, ReactElement } from "react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AppNotificationCenter, AppNotificationProvider } from "../components/notifications/AppNotifications";
import type { ConnectionListSnapshot, ConnectionView } from "../platform/services";
import type { HomeAdapter } from "../state/useEngineState";
import { createAdapterRuntime } from "../state/adapterRuntime";
import {
  connectionRuleCandidates,
  ConnectionsPage,
  preferredConnectionRuleOutbound,
} from "./ConnectionsPage";

const mocks = vi.hoisted(() => ({
  locale: "en",
  connections: vi.fn(),
  routingSnapshot: vi.fn(),
  previewBatch: vi.fn(),
  saveRules: vi.fn(),
}));

vi.mock("../platform/services", () => ({
  appServices: {
    engine: { connections: mocks.connections },
    routing: {
      snapshot: mocks.routingSnapshot,
      previewBatch: mocks.previewBatch,
      save: mocks.saveRules,
    },
  },
  withServiceTimeout: <T,>(request: Promise<T>) => request,
}));

vi.mock("../i18n/i18n", () => ({
  useI18n: () => ({ locale: mocks.locale }),
}));

const NotificationTestProvider = ({ children }: PropsWithChildren) => (
  <AppNotificationProvider>
    {children}
    <AppNotificationCenter />
  </AppNotificationProvider>
);

const renderPage = (ui: ReactElement) => render(ui, { wrapper: NotificationTestProvider });

const readyDialogAction = (dialog: HTMLElement, name: string) => waitFor(() => {
  // Opening a menu item also closes its popup. Wait for the dialog to own
  // focus, not just for the asynchronous rule preview to enable its button.
  expect(dialog.contains(document.activeElement)).toBe(true);
  expect(dialog.getAttribute("aria-hidden")).not.toBe("true");
  const button = within(dialog).getByRole("button", { name });
  expect(button.hasAttribute("disabled")).toBe(false);
  return button;
});

const expectNotificationDetail = async (message: RegExp) => {
  fireEvent.click(await screen.findByRole("button", { name: "Details" }));
  expect(await screen.findByText(message)).not.toBeNull();
};

const connection = (overrides: Partial<ConnectionView>): ConnectionView => ({
  id: 1,
  process: "Zulu.exe",
  protocol: "tcp",
  client: "127.0.0.1:51001",
  target: "ethernet.example:443",
  domain: "ethernet.example",
  remote_ip: "203.0.113.10",
  remote_port: "443",
  adapter: "Ethernet",
  outbound: "aggregation",
  outbound_detail: "Ethernet",
  started_at: "2026-08-24T01:00:00Z",
  bytes_up: 100,
  bytes_down: 300,
  ...overrides,
});

const connections: ConnectionView[] = [
  connection({}),
  connection({
    id: 2,
    process: "Alpha.exe",
    target: "wifi.example:443",
    domain: "wifi.example",
    remote_ip: "203.0.113.20",
    adapter: "Wi-Fi",
    outbound_detail: "Wi-Fi",
    started_at: "2026-08-24T01:02:00Z",
    bytes_up: 50,
    bytes_down: 150,
  }),
];

const snapshot: ConnectionListSnapshot = {
  phase: "running",
  mode: "tun",
  sampled_at: "2026-08-24T01:03:00Z",
  connections,
};

const runtimeAdapter = (
  name: string,
  ifIndex: number,
  downloadBPS: number,
  uploadBPS: number,
): HomeAdapter => ({
  id: name,
  name,
  description: `${name} test adapter`,
  address: `192.0.2.${ifIndex}`,
  prefix_length: 24,
  if_index: ifIndex,
  dns_servers: ["192.0.2.1"],
  metric: 25,
  automatic_metric: true,
  selected: true,
  weight: 1,
  kind: name === "Wi-Fi" ? "wifi" : "ethernet",
  operational: true,
  downloadBPS,
  uploadBPS,
  connections: 1,
  bytesDown: 0,
  bytesUp: 0,
  health: "healthy",
});

const adapterRuntime = createAdapterRuntime();
adapterRuntime.publish([
  runtimeAdapter("Ethernet", 7, 400, 100),
  runtimeAdapter("Wi-Fi", 8, 200, 50),
]);

describe("ConnectionsPage interactions", () => {
  beforeEach(() => {
    mocks.locale = "en";
    vi.stubGlobal("ResizeObserver", class {
      observe() {}
      unobserve() {}
      disconnect() {}
    });
    // Simulate a visible viewport for dialog focus tests in jsdom.
    // Hidden and detached controls should still have no offset parent.
    vi.spyOn(document.body, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 1280, 800));
    vi.spyOn(HTMLElement.prototype, "offsetParent", "get").mockImplementation(function (this: HTMLElement) {
      if (!this.isConnected || this === document.body || getComputedStyle(this).position === "fixed") return null;
      for (let element: HTMLElement | null = this; element; element = element.parentElement) {
        if (element.hidden || getComputedStyle(element).display === "none") return null;
      }
      return this.parentElement;
    });
    mocks.connections.mockResolvedValue(snapshot);
    mocks.routingSnapshot.mockResolvedValue({
      match_order: ["ip", "domain", "process"],
      revision: "saved-revision",
      rules: [{ match_type: "process", value: "Existing.exe", outbound: "direct" }],
      outbounds: [
        { id: "aggregation", label: "Aggregated" },
        { id: "direct", label: "Direct / bypass" },
        { id: "nic_Ethernet", label: "Ethernet" },
      ],
    });
    mocks.previewBatch.mockResolvedValue({
      items: [{
        input: "ethernet.example",
        status: "add",
        rule: { match_type: "domain", value: "ethernet.example", outbound: "aggregation" },
      }],
      add_count: 1,
      duplicate_count: 0,
      conflict_count: 0,
      invalid_count: 0,
    });
    mocks.saveRules.mockResolvedValue({ rules: [], outbounds: [], restart_required: false, published: true });
  });

  afterEach(() => {
    cleanup();
    vi.unstubAllGlobals();
    vi.restoreAllMocks();
    vi.clearAllMocks();
  });

  it("pauses telemetry while cached and resumes on return", async () => {
    vi.useFakeTimers();
    try {
      const view = renderPage(<PageActivity.Provider value={true}><ConnectionsPage /></PageActivity.Provider>);
      await act(async () => {});
      expect(mocks.connections).toHaveBeenCalledTimes(1);
      view.rerender(<PageActivity.Provider value={false}><ConnectionsPage /></PageActivity.Provider>);
      await act(async () => { await vi.advanceTimersByTimeAsync(5000); });
      expect(mocks.connections).toHaveBeenCalledTimes(1);
      view.rerender(<PageActivity.Provider value={true}><ConnectionsPage /></PageActivity.Provider>);
      await act(async () => {});
      expect(mocks.connections).toHaveBeenCalledTimes(2);
      view.unmount();
    } finally { vi.useRealTimers(); }
  });

  it("shows unknown status on an initial failure and recovers on refresh", async () => {
    mocks.connections.mockRejectedValueOnce(new Error("offline"));
    renderPage(<ConnectionsPage />);
    expect(await screen.findByText("Active connections unavailable")).not.toBeNull();
    expect(screen.getByText("HM-E1501").closest(".alert")).not.toBeNull();
    expect(document.querySelector("[data-slot=toast]")).toBeNull();
    expect(screen.getByText("Engine status unknown")).not.toBeNull();
    expect(screen.queryByText("Engine stopped")).toBeNull();
    expect(screen.queryByText("The aggregation engine is not running")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText("ethernet.example")).not.toBeNull();
    expect(screen.getByText("Engine running")).not.toBeNull();
    expect(screen.queryByText(/Unable to load connections or confirm/)).toBeNull();
  });

  it("retains the last sample with a stale warning until a successful refresh", async () => {
    renderPage(<ConnectionsPage />);
    await screen.findByText("ethernet.example");
    mocks.connections.mockRejectedValueOnce(new Error("offline"));
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    expect(await screen.findByText(/showing the last successful sample/)).not.toBeNull();
    expect(screen.getByText("ethernet.example")).not.toBeNull();
    expect(document.querySelector("[data-slot=toast]")).toBeNull();
    mocks.connections.mockResolvedValue({ ...snapshot, phase: "stopped", connections: [] });
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("The aggregation engine is not running")).not.toBeNull();
    expect(screen.queryByText(/showing the last successful sample/)).toBeNull();
    expect(screen.queryByText("ethernet.example")).toBeNull();
  });

  it("opens quick rules from the process icon and restores focus on Escape", async () => {
    renderPage(<ConnectionsPage />);
    const action = await screen.findByRole("button", { name: "Add routing rule for Zulu.exe" });
    expect(action.getAttribute("aria-haspopup")).toBe("menu");
    fireEvent.click(action);
    const menu = await screen.findByRole("menu", { name: "Quick add routing rule" });
    expect(within(menu).getByRole("menuitem", { name: /Add by process/ })).toBeTruthy();
    expect(action.getAttribute("aria-expanded")).toBe("true");
    // A pointer opening can focus the menu container before the first item.
    // Escape must reach the actual focus owner, after the trigger loses focus.
    await waitFor(() => expect(menu.contains(document.activeElement)).toBe(true));
    fireEvent.keyDown(document.activeElement!, { key: "Escape" });
    await waitFor(() => {
      expect(screen.queryByRole("menu")).toBeNull();
      expect(action.getAttribute("aria-expanded")).toBe("false");
      expect(document.activeElement).toBe(action);
    });
  });

  it("restores focus to the connection after dismissing its keyboard menu", async () => {
    renderPage(<ConnectionsPage />);
    const row = await screen.findByRole("article", { name: "Connection Zulu.exe" });
    act(() => row.focus());
    fireEvent.keyDown(row, { key: "F10", shiftKey: true });
    const item = await screen.findByRole("menuitem", { name: /Add by process/ });
    await waitFor(() => expect(document.activeElement).toBe(item));
    fireEvent.keyDown(item, { key: "Escape" });
    await waitFor(() => expect(document.activeElement).toBe(row));
    expect(screen.queryByRole("menu")).toBeNull();
  });

  it("collapses same-name processes, keeps expansion on refresh, and filters individual flows", async () => {
    mocks.connections.mockResolvedValue({ ...snapshot, connections: [
      connection({}), connection({ id: 3, domain: "second.example", bytes_down: 700 }),
    ] });
    renderPage(<ConnectionsPage />);
    const toggle = await screen.findByRole("button", { name: "Expand Zulu.exe, 2 connections" });
    expect(screen.queryByText("second.example")).toBeNull();
    fireEvent.click(toggle);
    expect(await screen.findByText("second.example")).not.toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Refresh" }));
    await waitFor(() => expect(mocks.connections).toHaveBeenCalledTimes(2));
    expect(screen.getByRole("button", { name: "Collapse Zulu.exe, 2 connections" }).getAttribute("aria-expanded")).toBe("true");
    fireEvent.click(screen.getByRole("button", { name: "Collapse all" }));
    expect(screen.queryByText("second.example")).toBeNull();
    const search = screen.getByRole("searchbox", { name: "Search active connections" });
    expect(search.getAttribute("aria-description")).toContain("Search process, domain, IP, adapter, or proxy name");
    fireEvent.change(search, { target: { value: "second.example" } });
    expect(await screen.findByText("second.example")).not.toBeNull();
    expect(screen.queryByText("ethernet.example")).toBeNull();
  });

  it("can show a flat list and group inside adapter filters", async () => {
    mocks.connections.mockResolvedValue({ ...snapshot, connections: [connection({}), connection({ id: 3 })] });
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={adapterRuntime} />);
    fireEvent.click(await screen.findByRole("button", { name: "Expand Zulu.exe, 2 connections" }));
    expect(screen.getAllByRole("article")).toHaveLength(2);
    fireEvent.click(screen.getByRole("switch", { name: "Group by process" }));
    expect(screen.queryByRole("button", { name: "Collapse Zulu.exe, 2 connections" })).toBeNull();
    expect(screen.getAllByRole("article")).toHaveLength(2);
  });

  it("defers display-only group details outside the virtual window", async () => {
    const readTarget = vi.fn(() => "last.example");
    const many = Array.from({ length: 100 }, (_, i) => {
      const process = `browser-${i}.exe`;
      return [connection({ id: 2 * i, process }), connection({ id: 2 * i + 1, process, domain: "second.example" })];
    }).flat();
    // Grouping copies only the first flow as its summary. Reading the second
    // destination is required for the target count, only once the row is drawn.
    Object.defineProperty(many[many.length - 1], "domain", { get: readTarget });
    mocks.connections.mockResolvedValue({ ...snapshot, connections: many });
    renderPage(<ConnectionsPage />);
    const first = await screen.findByRole("button", { name: "Expand browser-0.exe, 2 connections" });
    expect(within(first).getByText("2 targets")).toBeTruthy();
    expect(screen.queryByText("browser-99.exe")).toBeNull();
    expect(readTarget).not.toHaveBeenCalled();
  });

  it("shows only the selected adapter with its shared live throughput", async () => {
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={adapterRuntime} />);

    expect(await screen.findByText("ethernet.example")).not.toBeNull();
    expect(screen.queryByText("wifi.example")).toBeNull();
    expect(screen.getByText("1 connection")).not.toBeNull();
    expect(screen.getByText("400 B/s")).not.toBeNull();
    expect(screen.getByText("100 B/s")).not.toBeNull();

    // Windows CI can exceed 5s under parallel jsdom load; keep all assertions.
  }, 15000);

  it("subscribes to throughput only while an adapter filter is displayed", async () => {
    const ethernet = connection({});
    const readTarget = vi.fn(() => "ethernet.example");
    Object.defineProperty(ethernet, "domain", { get: readTarget });
    mocks.connections.mockResolvedValue({ ...snapshot, connections: [ethernet] });
    const runtime = createAdapterRuntime();
    const stop = vi.fn();
    const subscribe = vi.fn((listener: () => void) => {
      const unsubscribe = runtime.subscribe(listener);
      return () => { unsubscribe(); stop(); };
    });
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={{ ...runtime, subscribe }} />);
    await screen.findByText("ethernet.example");
    expect(subscribe).toHaveBeenCalledOnce();
    readTarget.mockClear();
    act(() => runtime.publish([runtimeAdapter("Ethernet", 7, 895, 100)]));
    expect(screen.getByText("895 B/s")).toBeTruthy();
    expect(readTarget).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Clear adapter filter Ethernet" }));
    expect(stop).toHaveBeenCalledOnce();
    expect(screen.queryByText("895 B/s")).toBeNull();
    expect(subscribe).toHaveBeenCalledOnce();
  });

  it("shows proxy names alongside the original app and filters on the proxy", async () => {
    mocks.connections.mockResolvedValue({ ...snapshot, connections: [
      connection({ outbound: "adapter", proxy_name: "Office SOCKS" }), connections[1],
    ] });
    renderPage(<ConnectionsPage />);
    await screen.findByText("Ethernet → Office SOCKS");
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "office" } });
    expect(screen.getByText("Zulu.exe")).toBeTruthy();
    expect(screen.queryByText("wifi.example")).toBeNull();
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "" } });
    fireEvent.click(screen.getByRole("button", { name: /Filter by egress policy$/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Via proxy" }));
    expect(screen.queryByText("wifi.example")).toBeNull();
    expect(screen.getByText("ethernet.example")).toBeTruthy();
  });

  it("distinguishes proxy-only process groups from pending connections without a known adapter", async () => {
    const proxied = { adapter: "", outbound_detail: "", proxy_name: "Office SOCKS" };
    mocks.connections.mockResolvedValue({ ...snapshot, connections: [
      connection(proxied), connection({ ...proxied, id: 2, domain: "second.example" }),
      connection({ ...proxied, id: 3, process: "Mixed.exe" }),
      connection({ id: 4, process: "Mixed.exe", adapter: "", outbound_detail: "" }),
    ] });
    renderPage(<ConnectionsPage />);
    const group = await screen.findByRole("button", { name: "Expand Zulu.exe, 2 connections" });
    expect(within(group).getByText("Via proxy")).toBeTruthy();
    const mixed = screen.getByRole("button", { name: "Expand Mixed.exe, 2 connections" });
    expect(within(mixed).getByText("Egress pending")).toBeTruthy();
    fireEvent.click(group);
    const rows = screen.getAllByRole("article");
    expect(rows).toHaveLength(2);
    for (const row of rows) expect(within(row).getByText("Via proxy")).toBeTruthy();
  });

  it("shows and clears the adapter filter without clearing search", async () => {
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");

    const adapterFilter = screen.getByRole("group", { name: "Adapter filter" });
    expect(within(adapterFilter).getByText("Ethernet").dataset.slot).toBe("tooltip-trigger");
    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "wifi" } });
    expect(screen.queryByText("wifi.example")).toBeNull();

    fireEvent.click(within(adapterFilter).getByRole("button", { name: "Clear adapter filter Ethernet" }));

    expect(await screen.findByText("wifi.example")).not.toBeNull();
    expect((screen.getByRole("searchbox") as HTMLInputElement).value).toBe("wifi");
    expect(screen.queryByRole("group", { name: "Adapter filter" })).toBeNull();
    expect(screen.queryByText("1 connection")).toBeNull();
  });

  it("preserves the egress policy when the adapter filter is cleared", async () => {
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");

    const egressFilter = screen.getByRole("button", { name: /Filter by egress policy$/ }) as HTMLButtonElement;
    fireEvent.click(egressFilter);
    fireEvent.click(await screen.findByRole("option", { name: "Aggregated" }));
    expect(egressFilter.textContent).toBe("Aggregated");

    const adapterFilter = screen.getByRole("group", { name: "Adapter filter" });
    fireEvent.click(within(adapterFilter).getByRole("button", { name: "Clear adapter filter Ethernet" }));

    expect(egressFilter.textContent).toBe("Aggregated");
    expect(await screen.findByText("wifi.example")).not.toBeNull();
  });

  it("clears the search query when adapter navigation advances", async () => {
    const view = renderPage(
      <ConnectionsPage initialAdapter="" adapterRevision={1} adapterRuntime={adapterRuntime} />,
    );
    await screen.findByText("ethernet.example");

    fireEvent.change(screen.getByRole("searchbox"), { target: { value: "wifi" } });
    expect(screen.queryByText("ethernet.example")).toBeNull();
    expect(screen.getByText("wifi.example")).not.toBeNull();

    view.rerender(
      <ConnectionsPage initialAdapter="" adapterRevision={2} adapterRuntime={adapterRuntime} />,
    );

    await waitFor(() => {
      expect(screen.getByText("ethernet.example")).not.toBeNull();
      expect(screen.getByText("wifi.example")).not.toBeNull();
    });
  });

  it("reorders visible rows when a sortable column is clicked", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");

    fireEvent.click(screen.getByRole("button", { name: "Sort by Process" }));

    const rows = screen.getAllByRole("article");
    expect(within(rows[0]).getByText("Alpha.exe")).not.toBeNull();
    expect(within(rows[1]).getByText("Zulu.exe")).not.toBeNull();
  });

  it("uses natural defaults and exposes the active sort state", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");

    const trafficSort = screen.getByRole("button", { name: "Sort by Traffic" });
    fireEvent.click(trafficSort);

    const sortGroup = screen.getByRole("group", { name: "Sort connections" });
    expect(within(sortGroup).getAllByRole("button")).toHaveLength(5);
    expect(trafficSort.getAttribute("aria-pressed")).toBe("true");
    expect(screen.getByRole("button", { name: "Sort by Process" }).getAttribute("aria-pressed")).toBe("false");
    expect(trafficSort.getAttribute("aria-describedby")).toBe(screen.getByRole("status").id);
    expect(screen.queryByRole("columnheader")).toBeNull();
    expect(sortGroup.querySelector('[role="row"], [aria-sort]')).toBeNull();
    expect(screen.getByRole("status").textContent).toContain("Traffic · Descending");

    fireEvent.click(trafficSort);

    const rows = screen.getAllByRole("article");
    expect(within(rows[0]).getByText("Alpha.exe")).not.toBeNull();
    expect(within(rows[1]).getByText("Zulu.exe")).not.toBeNull();
    expect(screen.getByRole("status").textContent).toContain("Traffic · Ascending");
  });

  it.each([
    { locale: "en", search: "Search active connections", clear: "Clear search" },
    { locale: "zh", search: "搜索活动连接", clear: "清空搜索" },
  ])("names the search clear action in $locale and restores all results", async ({ locale, search, clear }) => {
    mocks.locale = locale;
    renderPage(<ConnectionsPage />);
    await screen.findByText("ethernet.example");
    const input = screen.getByRole("searchbox", { name: search });
    fireEvent.change(input, { target: { value: "ethernet.example" } });
    expect(screen.queryByText("wifi.example")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: clear }));
    expect(input).toHaveProperty("value", "");
    expect(screen.getByText("wifi.example")).not.toBeNull();
  });

  it("can clear the search and adapter filter together without losing keyboard focus", async () => {
    renderPage(<ConnectionsPage initialAdapter="Ethernet" adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");
    const search = screen.getByRole("searchbox", { name: "Search active connections" });
    fireEvent.change(search, { target: { value: "notfound" } });
    fireEvent.click(screen.getByRole("button", { name: "Clear all filters" }));
    expect(search).toHaveProperty("value", "");
    expect(document.activeElement).toBe(search);
    expect(screen.queryByRole("group", { name: "Adapter filter" })).toBeNull();
    expect(screen.getByText("wifi.example")).not.toBeNull();
  });

  it("only offers single-NIC routing when such connections exist", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    await screen.findByText("ethernet.example");

    fireEvent.click(screen.getByRole("button", { name: /Filter by egress policy$/ }));
    expect(screen.queryByRole("option", { name: "Single-NIC routing" })).toBeNull();

    cleanup();
    mocks.connections.mockResolvedValue({
      ...snapshot,
      connections: [
        ...connections,
        connection({
          id: 3,
          process: "Pinned.exe",
          outbound: "adapter",
          outbound_detail: "Ethernet",
        }),
      ],
    });
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    await screen.findByText("Pinned.exe");

    fireEvent.click(screen.getByRole("button", { name: /Filter by egress policy$/ }));
    expect(await screen.findByRole("option", { name: "Single-NIC routing" })).not.toBeNull();
  });

  it("quick-adds a domain rule from a connection context menu without dropping existing rules", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article");
    expect(row).not.toBeNull();

    fireEvent.contextMenu(row!);
    expect(await screen.findByRole("menuitem", { name: /Add by process/ })).not.toBeNull();
    expect(screen.getByRole("menuitem", { name: /Add by domain/ })).not.toBeNull();
    expect(screen.getByRole("menuitem", { name: /Add by ip/i })).not.toBeNull();
    expect(screen.queryByRole("menuitem", { name: "Quick add routing rule" })).toBeNull();
    expect(screen.getByText("Quick add routing rule")).not.toBeNull();

    fireEvent.click(screen.getByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    expect(within(dialog).getByText("ethernet.example")).not.toBeNull();
    fireEvent.click(await readyDialogAction(dialog, "Add rule"));

    await waitFor(() => expect(mocks.saveRules).toHaveBeenCalledWith([
      { match_type: "process", value: "Existing.exe", outbound: "direct" },
      { match_type: "domain", value: "ethernet.example", outbound: "aggregation" },
    ], ["ip", "domain", "process"], "saved-revision"));
    await expectNotificationDetail(/rule files published.*once TUN loads/i);
  });

  it("explains that a quick-added rule is inactive for current system-proxy traffic", async () => {
    mocks.connections.mockResolvedValue({ ...snapshot, mode: "proxy" });
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;

    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await readyDialogAction(dialog, "Add rule"));

    await expectNotificationDetail(/current system-proxy traffic will not switch egress/i);
  });

  it("asks for a restart when a quick-added domain rule needs FakeIP", async () => {
    mocks.saveRules.mockResolvedValue({
      rules: [],
      outbounds: [],
      restart_required: true,
      restart_reason: "enable_fakeip",
    });
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;

    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await readyDialogAction(dialog, "Add rule"));

    await expectNotificationDetail(/restart aggregation to enable the DNS configuration required for domain routing/i);
  });

  const server = { id: "abcdef0123456789abcdef01", name: "Office SOCKS", address: "127.0.0.1", port: 1080, protocol: "socks5" };
  it.each([
    { outbound: "direct", proxies: [], label: "Direct" },
    { outbound: `proxy_${server.id}_direct`, proxies: [server], label: "System interface → Office SOCKS" },
    { outbound: `proxy_${server.id}_nic_eth`, proxies: [server], label: "Ethernet → Office SOCKS" },
    { outbound: `proxy_${server.id}_aggregation`, proxies: undefined, label: "Aggregation → Proxy unavailable" },
    { outbound: `proxy_${server.id}_direct`, proxies: [{ ...server, name: "" }], label: "System interface → Proxy unavailable" },
  ])("shows $label before updating only the selected conflicting rule", async ({ outbound, proxies, label }) => {
    const existingRules = [
      { match_type: "process", value: "Existing.exe", outbound: "direct" },
      { match_type: "domain", value: "ethernet.example", outbound },
      { match_type: "domain", value: "other.example", outbound: "direct" },
    ];
    mocks.routingSnapshot.mockResolvedValue({
      match_order: ["ip", "domain", "process"],
      revision: "saved-revision",
      rules: existingRules,
      proxies,
      outbounds: [
        { id: "aggregation", label: "Aggregated" },
        { id: "direct", label: "Direct / bypass" },
        { id: "nic_eth", label: "Ethernet" },
      ],
    });
    mocks.previewBatch.mockResolvedValue({
      items: [{
        input: "ethernet.example",
        status: "conflict",
        rule: { match_type: "domain", value: "ethernet.example", outbound: "aggregation" },
        existing_outbound: outbound,
      }],
      add_count: 0,
      duplicate_count: 0,
      conflict_count: 1,
      invalid_count: 0,
    });

    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article");
    fireEvent.contextMenu(row!);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));

    const dialog = await screen.findByRole("dialog");
    const updateButton = await readyDialogAction(dialog, "Update rule");
    expect(dialog.textContent).toContain(`currently uses ${label};`);
    expect(dialog.textContent).not.toContain(server.id);
    fireEvent.click(updateButton);

    await waitFor(() => expect(mocks.saveRules).toHaveBeenCalledWith([
      existingRules[0],
      existingRules[2],
      { match_type: "domain", value: "ethernet.example", outbound: "aggregation" },
    ], ["ip", "domain", "process"], "saved-revision"));
  });

  it("keeps the proposed rule if the latest read has no edit version", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    const button = await readyDialogAction(dialog, "Add rule");
    mocks.routingSnapshot.mockResolvedValueOnce({ rules: [], outbounds: [] });
    fireEvent.click(button);
    expect(await within(dialog).findByText(/Unable to read the rule version/)).not.toBeNull();
    expect(within(dialog).getByText("ethernet.example")).not.toBeNull();
    expect(mocks.saveRules).not.toHaveBeenCalled();
  });

  it("keeps the draft open when a concurrent writer changes the revision", async () => {
    mocks.saveRules.mockRejectedValueOnce(new Error("Rules changed; refresh and retry"));
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    fireEvent.click(await readyDialogAction(dialog, "Add rule"));
    expect(await within(dialog).findByText(/Rules changed; refresh and retry/)).not.toBeNull();
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(within(dialog).getByText("ethernet.example")).not.toBeNull();
    expect(mocks.saveRules).toHaveBeenCalledTimes(1);
    expect(mocks.saveRules.mock.calls[0].slice(1)).toEqual([["ip", "domain", "process"], "saved-revision"]);
  });

  it("retries a failed quick rule check in the dialog before allowing a save", async () => {
    mocks.previewBatch.mockRejectedValueOnce(new Error("Agent offline"));
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    expect((await within(dialog).findByRole("alert")).textContent).toContain("Agent offline");
    expect(within(dialog).queryByRole("button", { name: "Add rule" })).toBeNull();
    fireEvent.click(await readyDialogAction(dialog, "Retry check"));
    await readyDialogAction(dialog, "Add rule");
    expect(within(dialog).queryByRole("alert")).toBeNull();
    expect(mocks.previewBatch).toHaveBeenCalledTimes(2);
    expect(mocks.saveRules).not.toHaveBeenCalled();
  });

  it("requires reviewing a newly discovered conflict before replacing it", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;
    fireEvent.contextMenu(row);
    fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
    const dialog = await screen.findByRole("dialog");
    const button = await readyDialogAction(dialog, "Add rule");
    mocks.routingSnapshot.mockResolvedValue({
      revision: "new-revision",
      rules: [{ match_type: "domain", value: "ethernet.example", outbound: "direct" }],
      outbounds: [
        { id: "aggregation", label: "Aggregation" },
        { id: "direct", label: "Direct" },
        { id: "remote_gw_abc", label: "Cloud Gateway", target: "dual" },
      ],
    });
    mocks.previewBatch.mockResolvedValue({
      items: [{ input: "ethernet.example", status: "conflict", existing_outbound: "direct",
        rule: { match_type: "domain", value: "ethernet.example", outbound: "aggregation" } }],
      add_count: 0, duplicate_count: 0, conflict_count: 1, invalid_count: 0,
    });
    fireEvent.click(button);
    expect(await screen.findByText("Existing rule changed")).not.toBeNull();
    expect(mocks.saveRules).not.toHaveBeenCalled();
    fireEvent.click(within(dialog).getByRole("button", { name: /Egress policy/ }));
    const list = await screen.findByRole("listbox");
    expect(within(list).queryByText("Cloud Gateway")).toBeNull();
    fireEvent.keyDown(list, { key: "Escape" });
    fireEvent.click(await readyDialogAction(dialog, "Update rule"));
    await waitFor(() => expect(mocks.saveRules).toHaveBeenCalledTimes(1));
  });

  it("derives only usable identities and preserves the current single-NIC egress", () => {
    expect(connectionRuleCandidates(connection({ process: "", domain: "", remote_ip: "2001:db8::8" }))).toEqual([
      { matchType: "ip", value: "2001:db8::8" },
    ]);
    expect(preferredConnectionRuleOutbound(
      connection({ outbound: "adapter", outbound_detail: "Ethernet" }),
      [
        { id: "aggregation", label: "Aggregated" },
        { id: "nic_Ethernet", label: "Ethernet" },
      ],
    )).toBe("nic_Ethernet");
    expect(preferredConnectionRuleOutbound(connection({ outbound: "remote_ab" }), [
      { id: "remote_ab", label: "Paired", target: "1.1.1.1:443" },
      { id: "aggregation", label: "Aggregated" },
    ])).toBe("aggregation");
  });

  it("keeps quick-rule dialogs accessible after repeated context-menu transitions", async () => {
    renderPage(<ConnectionsPage adapterRuntime={adapterRuntime} />);
    const row = (await screen.findByText("Zulu.exe")).closest("article")!;
    for (let attempt = 0; attempt < 3; attempt += 1) {
      fireEvent.contextMenu(row);
      fireEvent.click(await screen.findByRole("menuitem", { name: /Add by domain/ }));
      const dialog = await screen.findByRole("dialog");
      await readyDialogAction(dialog, "Add rule");
      fireEvent.click(await readyDialogAction(dialog, "Cancel"));
      // The exiting surface must keep its contents and dimensions until unmount.
      expect(within(dialog).getByText("ethernet.example")).not.toBeNull();
      await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
    }
    expect(mocks.saveRules).not.toHaveBeenCalled();
  });
});

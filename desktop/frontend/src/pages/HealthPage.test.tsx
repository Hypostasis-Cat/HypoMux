// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { HealthPage } from "./HealthPage";
import { PageActivity } from "../components/shell/PageActivity";
import type { AdapterView } from "../platform/services";

const mock = vi.hoisted(() => ({ latest: vi.fn(), cancel: vi.fn(), saveSelected: vi.fn(), save: vi.fn(), notify: vi.fn(), results: [] as any[] }));
const transfers = vi.hoisted(() => ({ status: vi.fn(async () => ({state: ""})), start: vi.fn(), action: vi.fn() }));
vi.mock("../platform/services", () => ({
  appServices: {
    transfers,
    adapters: { saveSelected: mock.saveSelected, save: mock.save },
    diagnostics: {
      latest: async () => mock.latest() ?? ({ state: "completed", results: mock.results, total: mock.results.length, completed: mock.results.length }),
      cancel: mock.cancel,
    },
  },
  withServiceTimeout: (promise: Promise<unknown>) => promise,
}));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("../components/notifications/AppNotifications", () => ({ useAppNotifications: () => ({ notify: mock.notify }) }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("./MTUDetectionPage", () => ({ MTUDetectionPage: () => null }));
vi.mock("./NATDetectionPage", () => ({ NATDetectionPage: () => null }));
afterEach(() => { cleanup(); mock.results = []; vi.resetAllMocks(); vi.useRealTimers(); });

it("keeps diagnostic read errors inline with details and clears them after retry", async () => {
  mock.latest.mockRejectedValueOnce(new Error("Core read timeout"));
  render(<HealthPage adapterRuntime={[]} enginePhase="stopped" />);
  expect((await screen.findByRole("alert")).textContent).toContain("Unable to load network diagnostics");
  expect(screen.getByText("HM-E1001")).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Details" }));
  expect(screen.getByRole("dialog").textContent).toContain("Core read timeout");
  fireEvent.click(screen.getByRole("button", { name: "Close" }));
  fireEvent.click(await screen.findByRole("button", { name: "Retry" }));
  await waitFor(() => expect(screen.queryByRole("alert")).toBeNull());
  expect(mock.latest).toHaveBeenCalledTimes(2);
  expect(mock.notify).not.toHaveBeenCalled();
});

it("opens each toolbox request at the top and restores focus even on a repeated destination", async () => {
  const onBack = vi.fn();
  const show = (view: "link" | "transfer") =>
    <HealthPage adapterRuntime={[]} enginePhase="stopped" navigation={{view}} onBack={onBack} />;
  const {rerender} = render(show("transfer"));
  const page = screen.getByRole("main");
  const heading = screen.getByRole("heading", {level: 1, name: "Diagnostics"});
  expect(await screen.findByText(/No adapters available/)).toBeTruthy();
  expect(document.activeElement).toBe(heading);
  expect(screen.getAllByRole("tab").map(tab => tab.textContent)).toEqual(["Link check", "NAT type", "Path MTU", "Speed & download"]);
  for (const view of ["transfer", "link"] as const) {
    screen.getByRole("textbox").focus();
    page.scrollTop = 100;
    rerender(show(view));
    expect(page.scrollTop).toBe(0);
    expect(document.activeElement).toBe(heading);
  }
  expect(screen.getByRole("tab", {name: "Link check", selected: true})).toBeTruthy();
  fireEvent.click(screen.getByRole("button", {name: "Back to toolbox"}));
  expect(onBack).toHaveBeenCalledTimes(1);
});

it("keeps one inactive transfer draft while choosing adapters without starting a job", async () => {
  const adapters = [{id: "lan", name: "LAN", selected: true, operational: true}] as AdapterView[];
  render(<HealthPage adapterRuntime={adapters} enginePhase="stopped" />);
  const tab = screen.getByRole("tab", {name: "Speed & download"});
  expect(transfers.status).not.toHaveBeenCalled();
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(tab);
  const field = await screen.findByRole("textbox", {name: "File URL"});
  fireEvent.change(field, {target: {value: "https://example.org/file.zip"}});
  fireEvent.click(await screen.findByRole("checkbox", {name: "LAN"}));
  fireEvent.click(screen.getByRole("button", {name: "Select adapters"}));
  expect(screen.getByRole("tab", {name: "Link check", selected: true})).toBeTruthy();
  expect(screen.queryByRole("textbox")).toBeNull();
  fireEvent.click(tab);
  expect(screen.getByRole("textbox", {name: "File URL"})).toBe(field);
  expect(screen.getByDisplayValue("https://example.org/file.zip")).toBe(field);
  expect(screen.getByRole("checkbox", {name: "LAN", checked: true})).toBeTruthy();
  expect(transfers.start).not.toHaveBeenCalled();
  expect(transfers.action).not.toHaveBeenCalled();
});

it("pauses transfer polling when switching tabs or leaving Diagnostics", async () => {
  vi.useFakeTimers();
  transfers.status.mockResolvedValue({state: "running"});
  const request = {view: "transfer"} as const;
  const show = (active: boolean) => <PageActivity.Provider value={active}>
    <HealthPage navigation={request} adapterRuntime={[]} enginePhase="stopped" />
  </PageActivity.Provider>;
  const {rerender} = render(show(true));
  await act(() => vi.advanceTimersByTimeAsync(850));
  expect(transfers.status).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByRole("tab", {name: "Link check"}));
  await act(() => vi.advanceTimersByTimeAsync(2000));
  expect(transfers.status).toHaveBeenCalledTimes(2);
  fireEvent.click(screen.getByRole("tab", {name: "Speed & download"}));
  expect(transfers.status).toHaveBeenCalledTimes(3);
  rerender(show(false));
  await act(() => vi.advanceTimersByTimeAsync(2000));
  expect(transfers.status).toHaveBeenCalledTimes(3);
  expect(transfers.start).not.toHaveBeenCalled();
});

it("reattaches to a running Agent diagnostic and forwards its final evidence", async () => {
  const report = { state: "running", run_id: "existing", total: 10, completed: 7, results: [] };
  mock.latest.mockResolvedValueOnce(report).mockResolvedValue({ ...report, state: "completed", completed: 10 });
  const update = vi.fn();
  render(<HealthPage adapterRuntime={[]} enginePhase="stopped" onHealthUpdate={update} />);
  expect(await screen.findByText("Checking 8 / 10")).toBeTruthy();
  await waitFor(() => expect(update).toHaveBeenCalledWith({ kind: "diagnostics", results: [] }), { timeout: 2000 });
  expect(screen.queryByRole("button", { name: "Cancel" })).toBeNull();
  expect(mock.latest).toHaveBeenCalledTimes(2);
});

it("uses the Agent's final state when cancelling a run restored after reopening", async () => {
  const report = { state: "running", run_id: "existing", total: 10, completed: 10, results: [] };
  mock.latest.mockResolvedValue(report);
  mock.cancel.mockResolvedValue({ ...report, state: "cancelled" });
  render(<HealthPage adapterRuntime={[]} enginePhase="stopped" />);
  const cancel = await screen.findByRole("button", { name: "Cancel" });
  expect(screen.queryByText("Checking 11 / 10")).toBeNull();
  fireEvent.click(cancel);
  expect(await screen.findByText("Diagnostics cancelled")).toBeTruthy();
  expect(mock.cancel).toHaveBeenCalledTimes(1);
});

it.each([
  ["limited", "Partial connectivity"],
  ["unverified", "Unverified"],
  ["available", "Probe passed"],
])("shows evidence-based status %s without claiming total outage", async (status, label) => {
  mock.results = [{ adapter_id: "nic", name: "nic", address: "192.0.2.1", status, sent: 10, received: 0, loss_rate: 100, checks: [] }];
  render(<HealthPage adapterRuntime={[{ id: "nic", name: "nic", address: "192.0.2.1", operational: true, selected: true } as any]} enginePhase="stopped" />);
  await waitFor(() => expect(screen.getAllByText(label).length).toBeGreaterThan(0));
  expect(screen.getByText("ICMP non-response")).toBeTruthy();
  expect(screen.queryByText("Unavailable")).toBeNull();
});

it("submits only selected IDs after returning to a preserved diagnostics page", async () => {
  mock.saveSelected.mockResolvedValue([]);
  const adapters: any[] = [{ id: "nic", name: "nic", address: "192.168.1.2", operational: true, selected: true, weight: 1 }];
  const show = (active: boolean) => <PageActivity.Provider value={active}><HealthPage adapterRuntime={adapters} enginePhase="stopped" /></PageActivity.Provider>;
  const view = render(show(true));
  await waitFor(() => expect(screen.getAllByRole("button", { name: "Start diagnostics" })[0].hasAttribute("disabled")).toBe(false));
  view.rerender(show(false));
  // The desktop or CLI can change mode/strategy while this component stays mounted.
  view.rerender(show(true));
  fireEvent.click(screen.getByRole("button", { name: "Clear selection" }));
  await waitFor(() => expect(mock.saveSelected).toHaveBeenCalledWith([]));
  expect(mock.save).not.toHaveBeenCalled();
});

it("shows independent TLS verdicts even when the adapter passed overall", async () => {
  const adapter = { id: "nic", name: "nic", address: "192.0.2.1", source_ipv6: "2001:db8::2", operational: true, selected: true };
  mock.results = [{
    ...adapter, adapter_id: adapter.id, status: "available", completed_at: new Date().toISOString(),
    bound_tcp_detail: "long raw diagnostic", checks: [
      { key: "ipv4_connectivity", level: "pass", detail: "verified" },
      { key: "ipv6_connectivity", level: "warn", reason: "local_ipv6_denied", detail: "connectex" },
    ],
  }];
  render(<HealthPage adapterRuntime={[adapter as any]} enginePhase="stopped" />);
  await waitFor(() => expect(screen.getAllByText("Mixed results")).toHaveLength(2));
  expect(screen.getByRole("article", { name: "nic" }).textContent).toContain("Mixed results");
  expect(screen.queryByText("Probe passed")).toBeNull();
  expect(screen.getByText("TLS verified").textContent).toContain("IPv4");
  expect(screen.getByText("Local loopback also denied (10013)").textContent).toContain("IPv6");
  expect(screen.queryByText("long raw diagnostic")).toBeNull();
});

it("gives invalidated probes precedence over earlier TLS results", async () => {
  mock.results = [{
    adapter_id: "nic", name: "nic", address: "192.0.2.1", status: "unverified", checks: [
      { key: "ipv6_connectivity", level: "pass", detail: "earlier" },
      { key: "environment", level: "warn", detail: "changed" },
    ],
  }];
  render(<HealthPage adapterRuntime={[]} enginePhase="stopped" />);
  expect(await screen.findByText("Retest")).toBeTruthy();
  expect(screen.getByText(/Adapter details changed/)).toBeTruthy();
  expect(screen.queryByText("TLS verified")).toBeNull();
});

it("distinguishes missing sources from failed verification", async () => {
  mock.results = [{
    adapter_id: "nic", name: "nic", address: "192.0.2.1", source_ipv6: "", status: "limited",
    checks: [{ key: "ipv4_connectivity", level: "warn", reason: "tls_timeout", detail: "timeout" }],
  }];
  render(<HealthPage adapterRuntime={[]} enginePhase="stopped" />);
  expect((await screen.findByText("TLS handshake timed out")).textContent).toContain("IPv4");
  expect(screen.getByText("No source address. Not tested.").textContent).toContain("IPv6");
  expect(screen.queryByText("Mixed results")).toBeNull();
});

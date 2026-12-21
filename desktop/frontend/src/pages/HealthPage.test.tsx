// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { HealthPage } from "./HealthPage";
import { PageActivity } from "../components/shell/PageActivity";

const mock = vi.hoisted(() => ({ latest: vi.fn(), cancel: vi.fn(), saveSelected: vi.fn(), save: vi.fn(), notify: vi.fn(), results: [] as any[] }));
vi.mock("../platform/services", () => ({
  appServices: {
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
afterEach(() => { cleanup(); mock.results = []; vi.resetAllMocks(); });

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

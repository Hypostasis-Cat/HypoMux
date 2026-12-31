import { PageActivity } from "../components/shell/PageActivity";
// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { RoutingPage, reconcileSavedDrafts } from "./RoutingPage";

const mocks = vi.hoisted(() => ({ engine: vi.fn(async () => ({ phase: "stopped", mode: "tun" })), snapshot: vi.fn(), save: vi.fn(), saveProxy: vi.fn(), probeProxy: vi.fn(), checkProxyPort: vi.fn(), validate: vi.fn(), listProcesses: vi.fn(), importRules: vi.fn(), previewBatch: vi.fn(), notify: vi.fn(), translate: (key: string) => key }));
const subscriptions = vi.hoisted(() => ({ list: vi.fn(), save: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: {
  ruleSets: subscriptions,
  routing: { snapshot: mocks.snapshot, saveProxy: mocks.saveProxy, probeProxy: mocks.probeProxy, checkProxyPort: mocks.checkProxyPort, save: mocks.save, validate: mocks.validate, listProcessChoices: mocks.listProcesses, importRules: mocks.importRules, previewBatch: mocks.previewBatch },
  engine: { snapshot: mocks.engine },
} }));
vi.mock("../components/notifications/AppNotifications", () => ({ useAppNotifications: () => ({ notify: mocks.notify }) }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en", t: mocks.translate }) }));

const outbounds = [{ id: "direct", label: "Direct" }, { id: "aggregation", label: "Aggregation" }, { id: "reject", label: "Reject connection" }];
const renderPage = () => render(<RoutingPage />);
const compose = () => fireEvent.click(screen.getByRole("button", { name: "New rule" }));
const chooseAction = (name: RegExp) => {
  fireEvent.click(screen.getByRole("button", { name: "More rule actions" }));
  fireEvent.click(screen.getByRole("menuitem", { name }));
};
beforeEach(() => {
  vi.clearAllMocks();
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [
    { match_type: "process", value: "old.exe", outbound: "nic_old", priority: 70 },
    { match_type: "process", value: "browser.exe", outbound: "direct" },
    { match_type: "domain", value: "example.com", outbound: "nic_old" },
  ], outbounds, restart_required: false });
  mocks.validate.mockImplementation(async (rule) => ({ valid: true, rule, duplicate: false }));
  mocks.save.mockImplementation(async (rules) => ({ revision: "r2", rules, outbounds, restart_required: false }));
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const office = { id: "a".repeat(24), protocol: "http", name: "Office", address: "192.168.0.10", port: 8118 };
const proxied = `proxy_${office.id}_nic_lan`;
const exits = [...outbounds, { id: "nic_lan", label: "Ethernet" }];

it.each([
  ["running", "Restart TUN to apply the changes."],
  ["stopped", "The changes apply next time TUN starts."],
])("explains when a saved subscription exit takes effect with TUN %s", async (phase, hint) => {
  mocks.engine.mockResolvedValueOnce({ phase, mode: "tun" });
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [], outbounds, restart_required: true, restart_reason: "external_ruleset_changed" });
  renderPage();
  expect(await screen.findByText("Rule set subscriptions saved. " + hint)).toBeTruthy();
});

it("refreshes TUN and restart status on window focus without replacing manual drafts", async () => {
  const pending = { revision: "r1", rules: [], outbounds, restart_required: true, restart_reason: "external_ruleset_changed" };
  mocks.snapshot.mockResolvedValue(pending);
  mocks.engine.mockResolvedValueOnce({ phase: "running", mode: "tun" });
  renderPage();
  await screen.findByText(/Restart TUN to apply the changes/);
  compose();
  const field = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(field, { target: { value: "unfinished.exe" } });
  fireEvent.focus(window);
  await screen.findByText(/next time TUN starts/);
  mocks.snapshot.mockResolvedValue({ ...pending, restart_required: false });
  mocks.engine.mockResolvedValueOnce({ phase: "running", mode: "tun" });
  fireEvent.focus(window);
  await screen.findByText(/TUN watches the rule files/);
  expect(field).toHaveProperty("value", "unfinished.exe");
  expect(mocks.save).not.toHaveBeenCalled();
});

it("does not restore a stale restart banner after switching a subscription back", async () => {
  vi.stubGlobal("chrome", { webview: { postMessage: vi.fn() } });
  const row = { id: "steam", name: "Steam", url: "https://example.test/steam", outbound: "direct", entry_count: 8 };
  const current = { revision: "r1", rules: [], outbounds, restart_required: false };
  mocks.engine.mockResolvedValueOnce({ phase: "running", mode: "tun" });
  mocks.snapshot.mockResolvedValue(current);
  subscriptions.list.mockResolvedValue({ revision: "s1", sets: [row] });
  subscriptions.save.mockResolvedValueOnce({ revision: "s2", sets: [{ ...row, outbound: "aggregation" }],
    pending_restart: [row.id], pinned_outbounds: { [row.id]: "direct" } })
    .mockResolvedValueOnce({ revision: "s3", sets: [row] });
  renderPage();
  await screen.findByText(/TUN watches the rule files/);
  fireEvent.click(screen.getByRole("tab", { name: "Rule set subscriptions" }));
  const picker = await screen.findByRole("button", { name: /Exit for Steam$/ });
  let finish!: () => void;
  mocks.snapshot.mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ ...current, restart_required: true, restart_reason: "external_ruleset_changed" });
  }));
  fireEvent.click(picker);
  fireEvent.click(await screen.findByRole("option", { name: "routing_outbound_aggregation" }));
  await screen.findByText(/TUN is bound to/);
  fireEvent.click(picker);
  fireEvent.click(await screen.findByRole("option", { name: "routing_outbound_direct" }));
  await screen.findByText("Exit saved.");
  await act(async () => finish());
  expect(screen.queryByText(/Restart TUN to apply the changes|TUN is bound to/)).toBeNull();
  expect(screen.getByText(/TUN watches the rule files/)).toBeTruthy();
});

it.each(["Edit", "Delete"])("blocks a stale proxy %s after the Agent refreshes the configuration", async action => {
  const state = { revision: "p1", rules: [], proxies: [office], outbounds: exits };
  mocks.snapshot.mockResolvedValue(state);
  renderPage();
  await screen.findByText(/Saved /);
  fireEvent.click(screen.getByRole("tab", { name: "Proxy servers" }));
  fireEvent.click(screen.getByRole("button", { name: action + " Office" }));
  const dialog = within(await screen.findByRole(action === "Edit" ? "dialog" : "alertdialog"));
  if (action === "Edit") fireEvent.change(dialog.getByLabelText("Name"), { target: { value: "Draft" } });
  mocks.snapshot.mockResolvedValue({ ...state, revision: "p2", proxies: [{ ...office, name: "Updated" }] });
  await act(async () => { window.dispatchEvent(new Event("hypomux:config-changed")); });

  expect((await dialog.findByRole("alert")).textContent).toContain("Routing settings changed");
  if (action === "Edit") expect(dialog.getByLabelText("Name")).toHaveProperty("value", "Draft");
  const confirm = dialog.getByRole("button", { name: action === "Edit" ? "Save proxy" : "Delete" });
  expect(confirm).toHaveProperty("disabled", true);
  fireEvent.click(confirm);
  expect(mocks.saveProxy).not.toHaveBeenCalled();

  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  fireEvent.click(await screen.findByRole("button", { name: "Edit Updated" }));
  const fresh = within(await screen.findByRole("dialog"));
  expect(fresh.getByLabelText("Name")).toHaveProperty("value", "Updated");
  expect(fresh.getByRole("button", { name: "Save proxy" })).toHaveProperty("disabled", false);
});

it("keeps the adapter when adding and removing a proxy on an existing rule", async () => {
  const rule = { match_type: "process", value: "client.exe", outbound: "nic_lan" };
  mocks.snapshot.mockResolvedValue({ revision: "p1", rules: [rule], proxies: [office], outbounds: exits });
  mocks.save.mockImplementation(async rules => ({ revision: "p2", rules, proxies: [office], outbounds: exits, restart_required: true, restart_reason: "proxy_changed" }));
  renderPage();
  const proxy = await screen.findByRole("button", { name: /Proxy server: client.exe/ });
  fireEvent.click(proxy);
  fireEvent.click(screen.getByRole("option", { name: /Office/ }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([{ ...rule, outbound: proxied }], expect.any(Array), "p1"), { timeout: 3000 });
  expect(await screen.findByText(/Proxy settings changed/)).toBeTruthy();
  expect(screen.getByRole("button", { name: /Egress: client.exe/ }).textContent).toContain("Ethernet");
  fireEvent.click(screen.getByRole("button", { name: /Proxy server: client.exe/ }));
  fireEvent.click(screen.getByRole("option", { name: /No proxy/ }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([rule], expect.any(Array), "p2"), { timeout: 3000 });
});

it("allows disabling UDP per SOCKS5 server and never offers it for HTTP CONNECT", async () => {
  const socks = { ...office, id: "b".repeat(24), name: "Game", protocol: "socks5" };
  const state = { revision: "p1", rules: [], proxies: [office, socks], outbounds: exits };
  mocks.snapshot.mockResolvedValue(state);
  mocks.saveProxy.mockResolvedValue({ ...state, revision: "p2", proxies: [office, { ...socks, tcp_only: true }] });
  renderPage();
  await screen.findByText(/Saved /);
  fireEvent.click(screen.getByRole("tab", { name: "Proxy servers" }));
  expect(screen.getByText(/SOCKS5 · TCP \/ UDP/)).toBeTruthy();
  fireEvent.click(screen.getByRole("button", { name: "Edit Game" }));
  const modal = within(await screen.findByRole("dialog"));
  fireEvent.click(modal.getByRole("checkbox", { name: /Forward UDP/ }));
  fireEvent.click(modal.getByRole("button", { name: "Save proxy" }));
  await waitFor(() => expect(mocks.saveProxy).toHaveBeenCalledWith(expect.objectContaining({ id: socks.id, tcp_only: true }), "p1"));
  await screen.findByText(/SOCKS5 · TCP ·/);
  fireEvent.click(screen.getByRole("button", { name: "Edit Office" }));
  const http = within(await screen.findByRole("dialog"));
  expect(http.queryByRole("checkbox", { name: /Forward UDP/ })).toBeNull();
});

it("tests saved credentials and drafts separately without saving or keeping a stale result", async () => {
  const socks = { ...office, name: "Office", protocol: "socks5", username: "user", has_password: true };
  mocks.snapshot.mockResolvedValue({ revision: "p1", rules: [], proxies: [socks], outbounds: exits });
  mocks.probeProxy.mockResolvedValue({ port: { status: "ok", ms: 2 }, tcp: { status: "ok", ms: 92 }, udp: { status: "no_reply", ms: 4000 } });
  renderPage();
  await screen.findByText(/Saved /);
  fireEvent.click(screen.getByRole("tab", { name: "Proxy servers" }));
  fireEvent.click(screen.getByRole("button", { name: "Test proxy Office" }));
  expect(await screen.findByText(/HTTPS OK · 92 ms/)).toBeTruthy();
  expect(screen.getByText("UDP No reply")).toBeTruthy();
  expect(mocks.probeProxy.mock.calls[0][0]).not.toHaveProperty("password");
  fireEvent.click(screen.getByRole("button", { name: "Edit Office" }));
  const modal = within(await screen.findByRole("dialog"));
  const test = modal.getByRole("button", { name: "Test proxy" }) as HTMLButtonElement;
  fireEvent.change(modal.getByLabelText("Port"), { target: { value: "9090" } });
  expect(test.disabled).toBe(true);
  expect(modal.getByText(/Enter the password again/)).toBeTruthy();
  fireEvent.change(modal.getByLabelText("Password"), { target: { value: "fixture" } });
  expect(modal.queryByText(/Enter the password again/)).toBeNull();
  fireEvent.click(test);
  expect(await modal.findByText("UDP No reply")).toBeTruthy();
  expect(mocks.probeProxy).toHaveBeenLastCalledWith(expect.objectContaining({ id: socks.id, port: 9090, password: "fixture" }));
  fireEvent.click(modal.getByRole("checkbox", { name: /Forward UDP/ }));
  expect(modal.queryByText("UDP No reply")).toBeNull();
  expect(mocks.saveProxy).not.toHaveBeenCalled();
});

it("explains invalid ports and clears failed proxy feedback after correcting credentials", async () => {
  const server = { ...office, username: "user", has_password: true };
  mocks.snapshot.mockResolvedValue({ revision: "p1", rules: [], proxies: [server], outbounds: exits });
  mocks.saveProxy.mockRejectedValueOnce(new Error("Credential error"));
  renderPage();
  await screen.findByText(/Saved /);
  fireEvent.click(screen.getByRole("tab", { name: "Proxy servers" }));
  fireEvent.click(screen.getByRole("button", { name: "Edit Office" }));
  const modal = within(await screen.findByRole("dialog"));
  const port = modal.getByLabelText("Port");
  const save = modal.getByRole("button", { name: "Save proxy" });
  fireEvent.change(port, { target: { value: "65536" } });
  expect(port.getAttribute("aria-invalid")).toBe("true");
  expect(modal.getByText(/1 to 65535/)).toBeTruthy();
  expect(save).toHaveProperty("disabled", true);
  expect(modal.getByRole("button", { name: "Test port" })).toHaveProperty("disabled", true);
  fireEvent.change(port, { target: { value: String(server.port) } });
  expect(modal.queryByText(/1 to 65535/)).toBeNull();
  fireEvent.click(save);
  expect((await modal.findByRole("alert")).textContent).toContain("Credential error");
  fireEvent.change(modal.getByLabelText("Password"), { target: { value: "corrected" } });
  expect(modal.queryByRole("alert")).toBeNull();
});

it("adds a local server, tests its port and uses the new revision for proxy rules", async () => {
  const local = { ...office, name: "Local", address: "127.0.0.1", port: 7890, protocol: "socks5" };
  mocks.snapshot.mockResolvedValue({ revision: "p1", rules: [], proxies: [], outbounds: exits });
  mocks.saveProxy.mockResolvedValue({ revision: "p2", rules: [], proxies: [local], outbounds: exits });
  mocks.checkProxyPort.mockResolvedValue(3);
  renderPage();
  await screen.findByText(/Saved /);
  fireEvent.click(screen.getByRole("tab", { name: "Proxy servers" }));
  fireEvent.click(screen.getByRole("button", { name: "Add proxy" }));
  const modal = within(await screen.findByRole("dialog"));
  fireEvent.change(modal.getByLabelText("Name"), { target: { value: "Local" } });
  expect((modal.getByRole("checkbox", { name: /Forward UDP/ }) as HTMLInputElement).checked).toBe(true);
  fireEvent.click(modal.getByRole("button", { name: "Test port" }));
  expect(await modal.findByText(/Port reachable/)).toBeTruthy();
  expect(mocks.checkProxyPort).toHaveBeenCalledWith("127.0.0.1", 7890);
  fireEvent.click(modal.getByRole("button", { name: "Save proxy" }));
  await screen.findByText("Local");
  expect(mocks.saveProxy).toHaveBeenCalledWith(expect.objectContaining({ name: "Local", address: "127.0.0.1", port: 7890, protocol: "socks5", tcp_only: false }), "p1");
  fireEvent.click(screen.getByRole("tab", { name: "Manual rules" }));
  compose();
  fireEvent.click(screen.getByRole("button", { name: /New rule proxy server/ }));
  fireEvent.click(screen.getByRole("option", { name: /Local/ }));
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "worker.exe" } });
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([
    { match_type: "process", value: "worker.exe", outbound: `proxy_${local.id}_aggregation` },
  ], expect.any(Array), "p2"), { timeout: 3000 });
});

const paired = [...outbounds,
  { id: "remote_ab", label: "remote_ab", target: "1.1.1.1:443" },
  { id: "remote_empty", label: "remote_empty" },
  { id: "remote_private", label: "remote_private", target: "192.168.1.1:443" },
];
const openNewEgress = () => fireEvent.click(screen.getByRole("button", { name: /New rule egress$/ }));
const selectIP = () => fireEvent.click(screen.getByRole("tab", { name: /routing_tab_ip/ }));
const dismissOptions = () => fireEvent.keyDown(screen.getByRole("listbox"), { key: "Escape" });

it("opens the paired public gateway without locking CIDR entry or upgrading a legacy rule", async () => {
  const exit = { id: "remote_gw_abc", target: "public" };
  const prior = { match_type: "ip", value: "1.1.1.1/32", outbound: exit.id, remote_target: "1.1.1.1:443" };
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [prior], outbounds: [...outbounds, exit] });
  render(<RoutingPage gatewayExit={exit} onBack={vi.fn()} />);
  await screen.findByText(/Saved \d/);
  selectIP();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  expect(input).toHaveProperty("readOnly", false);
  expect(screen.getByText(/TCP 1.1.1.1:443 → Public IPv4/)).toBeTruthy();
  fireEvent.change(input, { target: { value: "9.9.9.0/24" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(mocks.validate).toHaveBeenCalledWith(
    { match_type: "ip", value: "9.9.9.0/24", outbound: exit.id, remote_target: "public" }, [prior]);
});

it("accepts an IPv6 CIDR on the dual gateway without re-authorizing an IPv4 rule", async () => {
  const exit = { id: "remote_gw_abc", target: "dual", label: "Singapore · 8.8.8.8:7443" };
  const prior = { match_type: "ip", value: "1.1.1.1/32", outbound: exit.id, remote_target: "public" };
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [prior], outbounds: [...outbounds, exit] });
  render(<RoutingPage gatewayExit={exit} onBack={vi.fn()} />);
  await screen.findByText(/Saved \d/);
  selectIP();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  expect(input).toHaveProperty("readOnly", false);
  expect(screen.getByText(/Public IPv4 · TCP \/ UDP → IPv4 \+ IPv6/)).toBeTruthy();
  expect(screen.getByRole("button", { name: /New rule egress$/ }).textContent).toBe("Cloud Gateway · Singapore");
  openNewEgress();
  expect(screen.getByRole("option", { name: /Singapore/ }).textContent).toContain("8.8.8.8:7443 · IPv4 + IPv6");
  dismissOptions();
  fireEvent.change(input, { target: { value: "2606:4700::/32" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(mocks.validate).toHaveBeenCalledWith(
    { match_type: "ip", value: "2606:4700::/32", outbound: exit.id, remote_target: "dual" }, [prior]);
});

it("keeps an unfinished rule and its egress on return through Configure routing", async () => {
  const exit = { id: "remote_gw_abc", target: "public" };
  const page = (active: boolean, fromGateway = false) => <PageActivity.Provider value={active}>
    <RoutingPage gatewayExit={fromGateway ? exit : undefined} onBack={fromGateway ? vi.fn() : undefined} />
  </PageActivity.Provider>;
  const view = render(page(true));
  await screen.findByText(/Saved \d/);
  selectIP();
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "9.9.9.0/24" } });
  view.rerender(page(false));
  mocks.snapshot.mockResolvedValueOnce({ revision: "r1", rules: [], outbounds: [...outbounds, exit] });
  view.rerender(page(true, true));
  await screen.findByText(/Choose Cloud Gateway · Public/);
  expect(input).toHaveProperty("value", "9.9.9.0/24");
  fireEvent.keyDown(input, { key: "Enter" });
  expect(mocks.validate).toHaveBeenCalledWith(
    { match_type: "ip", value: "9.9.9.0/24", outbound: "aggregation" }, []);
});

it("pins the paired IP, explains blocked traffic and requires a TUN restart after autosave", async () => {
  const onOpenGateway = vi.fn();
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [], outbounds: paired, restart_required: false });
  mocks.save.mockImplementation(async rules => ({
    revision: "r2", rules, outbounds: paired, restart_required: true, restart_reason: "remote_exit",
  }));
  render(<RoutingPage onOpenGateway={onOpenGateway} />);
  await screen.findByText(/Saved \d/);
  selectIP();
  const gateway = screen.getByRole("button", { name: "Cloud Gateway" });
  fireEvent.click(gateway);
  expect(onOpenGateway).toHaveBeenCalledWith(gateway);
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "10.0.0.0/8" } });
  openNewEgress();
  expect(screen.getAllByRole("option", { name: /remote_/ })).toHaveLength(1);
  fireEvent.click(screen.getByRole("option", { name: /remote_ab/ }));
  expect(input).toHaveProperty("value", "1.1.1.1");
  expect(input).toHaveProperty("readOnly", true);
  expect(screen.getByText(/TCP port 443 on 1.1.1.1.*UDP.*blocked/)).toBeTruthy();
  fireEvent.keyDown(input, { key: "Enter" });
  const row = await screen.findByRole("textbox", { name: "Match value: 1.1.1.1" });
  expect(row).toHaveProperty("readOnly", true);
  expect(screen.getByText("TCP 443")).toBeTruthy();
  expect(row.closest("tr")!.querySelector(".routing-rule-detail")).toBeNull();
  expect(input).toHaveProperty("value", "10.0.0.0/8");
  expect(input).toHaveProperty("readOnly", false);
  await screen.findByText(/Gateway rules saved. Restart TUN/, {}, { timeout: 3500 });
  expect(mocks.save).toHaveBeenCalledWith(
    [{ match_type: "ip", value: "1.1.1.1", outbound: "remote_ab", remote_target: "1.1.1.1:443" }], expect.any(Array), "r1",
  );
});

it("clears paired selections across match types and excludes them from subscriptions and batches", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [], outbounds: paired, restart_required: false });
  renderPage();
  await screen.findByText(/Saved \d/);
  compose();
  openNewEgress();
  expect(screen.getByRole("option", { name: /remote_ab/ })).toBeTruthy();
  dismissOptions();
  selectIP();
  openNewEgress();
  fireEvent.click(screen.getByRole("option", { name: /remote_ab/ }));
  fireEvent.click(screen.getByRole("tab", { name: /routing_tab_domain/ }));
  expect(screen.getByRole("textbox", { name: "New rule match value" })).toHaveProperty("value", "");
  expect(screen.getByRole("button", { name: /New rule egress$/ }).textContent).toContain("routing_outbound_aggregation");
  openNewEgress();
  expect(screen.getByRole("option", { name: /remote_ab/ })).toBeTruthy();
  dismissOptions();
  fireEvent.click(screen.getByRole("tab", { name: "Rule set subscriptions" }));
  fireEvent.click(screen.getByRole("button", { name: /rulesets_col_outbound/ }));
  expect(screen.queryByRole("option", { name: /remote_/ })).toBeNull();
  dismissOptions();
  fireEvent.click(screen.getByRole("tab", { name: "Manual rules" }));
  selectIP();
  openNewEgress();
  fireEvent.click(screen.getByRole("option", { name: /remote_ab/ }));
  chooseAction(/Batch add/);
  const batch = within(await screen.findByRole("dialog")).getByRole("button", { name: /Egress policy$/ });
  expect(batch.textContent).toContain("routing_outbound_aggregation");
  fireEvent.click(batch);
  expect(screen.queryByRole("option", { name: /remote_/ })).toBeNull();
  expect(mocks.validate).not.toHaveBeenCalled();
});

const binding = { outbound: "remote_ab", remote_target: "1.1.1.1:443" };
const selectDomain = () => fireEvent.click(screen.getByRole("tab", { name: /routing_tab_domain/ }));
const choosePaired = () => fireEvent.click(screen.getByRole("option", { name: /remote_ab/ }));
const editEgress = (value: string) => fireEvent.click(within(screen.getByDisplayValue(value).closest("tr")!)
  .getByRole("button", { name: /Egress: / }));

it("binds multiple editable process and domain rules to the same endpoint and describes their scope", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [], outbounds: paired, restart_required: false });
  mocks.save.mockImplementation(async rules => ({ revision: "r2", rules, outbounds: paired, restart_required: true, restart_reason: "remote_exit" }));
  renderPage();
  await screen.findByText(/Saved \d/);
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "app.exe" } });
  openNewEgress();
  choosePaired();
  expect(input).toHaveProperty("value", "app.exe");
  expect(input).toHaveProperty("readOnly", false);
  expect(screen.getByText(/TCP 443 on 1.1.1.1.*Other IPs follow normal rules/)).toBeTruthy();
  fireEvent.keyDown(input, { key: "Enter" });
  expect(await screen.findByDisplayValue("app.exe")).toHaveProperty("readOnly", false);
  selectDomain();
  openNewEgress();
  choosePaired();
  expect(screen.getByText(/subdomains.*TCP 443 on 1.1.1.1.*without rewriting.*UDP/)).toBeTruthy();
  fireEvent.change(input, { target: { value: "test.example" } });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(await screen.findByDisplayValue("test.example")).toHaveProperty("readOnly", false);
  const first = { match_type: "process", value: "app.exe", ...binding };
  const second = { match_type: "domain", value: "test.example", ...binding };
  expect(mocks.validate).toHaveBeenLastCalledWith(second, [first]);
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(mocks.save).toHaveBeenLastCalledWith([first, second], expect.any(Array), expect.any(String)));
});

it("writes the selected endpoint on row changes and strips it when returning to a local exit", async () => {
  const rule = { match_type: "process", value: "app.exe", outbound: "direct" };
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [rule], outbounds: paired, restart_required: false });
  renderPage();
  await screen.findByDisplayValue(rule.value);
  editEgress(rule.value);
  choosePaired();
  await waitFor(() => expect(mocks.validate).toHaveBeenCalledWith({ ...rule, ...binding }, []));
  editEgress(rule.value);
  fireEvent.click(screen.getByRole("option", { name: "routing_outbound_direct" }));
  await waitFor(() => expect(mocks.validate).toHaveBeenLastCalledWith(rule, []));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([rule], expect.any(Array), "r1"), { timeout: 3500 });
  expect(mocks.save.mock.calls[0][0][0]).not.toHaveProperty("remote_target");
});

it.each([
  ["process", "app.exe", "1.1.1.1:8443", "app.exe"],
  ["domain", "lab.example", "8.8.8.8:443", "lab.example"],
  ["ip", "8.8.8.8/32", "8.8.8.8:443", "1.1.1.1"],
])("requires an explicit rebind after the paired target changes for %s", async (match_type, value, remote_target, next) => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", outbounds: paired, restart_required: false,
    rules: [{ match_type, value, outbound: "remote_ab", remote_target }] });
  renderPage();
  await screen.findByText(/Saved \d/);
  if (match_type === "domain") selectDomain();
  if (match_type === "ip") selectIP();
  const status = screen.getByText("Changed");
  const detail = screen.getByText(`TCP ${remote_target} → 1.1.1.1:443`).parentElement!;
  expect(status.getAttribute("aria-describedby")).toBe(detail.id);
  expect(status.contains(detail)).toBe(false);
  expect(within(detail).getByText(/Reselect the exit or disable this rule/)).toBeTruthy();
  expect(screen.getByDisplayValue(value).getAttribute("aria-invalid")).not.toBe("true");
  expect(mocks.save).not.toHaveBeenCalled();
  editEgress(value);
  choosePaired();
  await waitFor(() => expect(mocks.validate).toHaveBeenCalledWith({ match_type, value: next, ...binding }, []));
  expect(screen.queryByText("Changed")).toBeNull();
});

it("rejects implicit retargeting of saved rules and the open composer on a pairing refresh", async () => {
  const rule = { match_type: "process", value: "old.exe", ...binding };
  mocks.snapshot.mockResolvedValue({ revision: "r1", outbounds: paired, restart_required: false, rules: [rule] });
  renderPage();
  await screen.findByDisplayValue("old.exe");
  compose();
  openNewEgress();
  choosePaired();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "new.exe" } });
  mocks.snapshot.mockResolvedValue({ revision: "r1", outbounds: [...outbounds,
    { id: "remote_ab", label: "remote_ab", target: "1.1.1.1:8443" }], rules: [rule], restart_required: false });
  fireEvent.focus(window);
  await screen.findByText("Changed");
  expect(screen.getByText(/The paired target changed/)).toBeTruthy();
  expect(screen.getByRole("button", { name: "routing_add" })).toHaveProperty("disabled", true);
  fireEvent.keyDown(input, { key: "Enter" });
  expect(mocks.validate).not.toHaveBeenCalled();
  expect(mocks.save).not.toHaveBeenCalled();
  openNewEgress();
  choosePaired();
  expect(input).toHaveProperty("value", "new.exe");
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByDisplayValue("new.exe");
  expect(mocks.validate).toHaveBeenCalledWith({ ...rule, value: "new.exe", remote_target: "1.1.1.1:8443" }, [rule]);
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  expect(mocks.save).not.toHaveBeenCalled();
});

it("lets a stale rule be disabled without accepting the changed endpoint", async () => {
  const rule = { match_type: "domain", value: "old.example", outbound: "remote_ab", remote_target: "1.1.1.1:8443" };
  mocks.snapshot.mockResolvedValue({ revision: "r1", outbounds: paired, restart_required: false, rules: [rule] });
  renderPage();
  await screen.findByText(/Saved \d/);
  selectDomain();
  fireEvent.click(screen.getByRole("switch", { name: "Enable rule old.example" }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([{ ...rule, disabled: true }], expect.any(Array), "r1"), { timeout: 3500 });
  expect(screen.getByRole("switch", { name: "Enable rule old.example" })).toHaveProperty("disabled", true);
});

it("shows the next-start notice without a running TUN manifest", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", outbounds: paired, restart_required: false,
    rules: [{ match_type: "ip", value: "1.1.1.1/32", outbound: "remote_ab" }] });
  renderPage();
  expect(await screen.findByText(/Gateway rules saved.*next time TUN starts/)).toBeTruthy();
  selectIP();
  expect(screen.getByDisplayValue("1.1.1.1/32")).toHaveProperty("readOnly", true);
});

it("allows only matching individual IPv4 rows to switch to a paired exit", async () => {
  const rules = ["1.1.1.1/32", "1.1.1.0/24", "1.1.1.2"].map(value => ({ value, match_type: "ip", outbound: "direct" }));
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules, outbounds: paired, restart_required: false });
  renderPage();
  await screen.findByText(/Saved \d/);
  selectIP();
  for (const rule of rules) {
    const row = within(screen.getByDisplayValue(rule.value).closest("tr")!);
    fireEvent.click(row.getByRole("button", { name: /Egress: / }));
    expect(!!screen.queryByRole("option", { name: /remote_ab/ })).toBe(rule.value === "1.1.1.1/32");
    dismissOptions();
  }
});

it("keeps a chosen process local until confirmed and never submits a filtered-out selection", async () => {
  mocks.listProcesses.mockResolvedValue([{ name: "app.exe" }, { name: "other.exe" }]);
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  compose();
  const original = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(original, { target: { value: "draft.exe" } });
  const open = screen.getByRole("button", { name: "routing_select_process" });
  fireEvent.click(open);
  const picker = within(await screen.findByRole("dialog"));
  const add = picker.getByRole("button", { name: "Add process rule" });
  expect(add).toHaveProperty("disabled", true);
  fireEvent.click(await picker.findByRole("option", { name: "app.exe" }));
  await waitFor(() => expect(add).toHaveProperty("disabled", false));
  fireEvent.change(picker.getByRole("searchbox"), { target: { value: "other" } });
  expect(add).toHaveProperty("disabled", true);
  fireEvent.click(picker.getByRole("button", { name: "routing_dialog_cancel" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(original).toHaveProperty("value", "draft.exe");
  expect(mocks.validate).not.toHaveBeenCalled();

  fireEvent.click(open);
  const again = within(await screen.findByRole("dialog"));
  fireEvent.click(await again.findByRole("option", { name: "other.exe" }));
  fireEvent.click(again.getByRole("button", { name: "Add process rule" }));
  await screen.findByDisplayValue("other.exe");
  expect(mocks.validate).toHaveBeenCalledTimes(1);
  expect(mocks.validate).toHaveBeenCalledWith(expect.objectContaining({ value: "other.exe", match_type: "process" }), expect.anything());
});

it("shows an inline limit before sending an oversized batch for preview", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  chooseAction(/Batch add/);
  const dialog = within(await screen.findByRole("dialog"));
  const input = dialog.getByRole("textbox", { name: "Match values" });
  fireEvent.change(input, { target: { value: "test.exe\n".repeat(2001) } });
  expect(input.getAttribute("aria-invalid")).toBe("true");
  expect(dialog.getByText(/Split the list/)).toBeTruthy();
  fireEvent.click(dialog.getByRole("button", { name: "Preview 2001" }));
  expect(mocks.previewBatch).not.toHaveBeenCalled();
  fireEvent.change(input, { target: { value: "test.exe" } });
  expect(dialog.queryByText(/Split the list/)).toBeNull();
});

it("keeps a process selected through both clicks of a double-click and adds it once", async () => {
  mocks.listProcesses.mockResolvedValue([{ name: "app.exe" }]);
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  compose();
  fireEvent.click(screen.getByRole("button", { name: "routing_select_process" }));
  const option = await screen.findByRole("option", { name: "app.exe" });
  fireEvent.click(option);
  fireEvent.click(option);
  expect(option.getAttribute("aria-selected")).toBe("true");
  expect(mocks.validate).not.toHaveBeenCalled();
  fireEvent.doubleClick(option);
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  expect(mocks.validate).toHaveBeenCalledTimes(1);
  expect(screen.getByRole("textbox", { name: "Match value: app.exe" })).toHaveProperty("value", "app.exe");
});

it.each([
  { isComposing: true, keyCode: 13 },
  { isComposing: false, keyCode: 229 },
])("keeps IME candidate confirmation separate from rule submission (%j)", async (compositionKey) => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.compositionStart(input);
  fireEvent.change(input, { target: { value: "中文.exe" } });
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", ...compositionKey });
  expect(mocks.validate).not.toHaveBeenCalled();
  expect(input).toHaveProperty("value", "中文.exe");
  expect(screen.queryByRole("switch", { name: "Enable rule 中文.exe" })).toBeNull();

  fireEvent.compositionEnd(input, { data: "中文" });
  fireEvent.keyDown(input, { key: "Enter", code: "Enter", isComposing: false, keyCode: 13 });
  await screen.findByRole("switch", { name: "Enable rule 中文.exe" });
  expect(mocks.validate).toHaveBeenCalledTimes(1);
  expect(input).toHaveProperty("value", "");
});

it("reports a failed add validation and allows retry", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "new.exe" } });
  mocks.validate.mockRejectedValueOnce(new Error("Service unavailable"));
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Unable to add rule" })));
  expect(screen.queryByRole("switch", { name: "Enable rule new.exe" })).toBeNull();
  fireEvent.keyDown(input, { key: "Enter" });
  await screen.findByRole("switch", { name: "Enable rule new.exe" });
});

it("prevents duplicate submissions while add validation is pending", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  let resolveValidation!: (result: unknown) => void;
  mocks.validate.mockImplementationOnce(() => new Promise(resolve => { resolveValidation = resolve; }));
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "new.exe" } });
  fireEvent.keyDown(input, { key: "Enter" });
  fireEvent.keyDown(input, { key: "Enter" });
  expect(mocks.validate).toHaveBeenCalledTimes(1);
  await act(async () => resolveValidation({ valid: true, rule: { match_type: "process", value: "new.exe", outbound: "direct" }, duplicate: false }));
  expect(screen.getAllByRole("switch", { name: "Enable rule new.exe" })).toHaveLength(1);
});

it("saves reject and restores the rule without marking its egress unavailable", async () => {
  let saved = [{ match_type: "process", value: "app.exe", outbound: "direct" }];
  mocks.snapshot.mockImplementation(async () => ({ revision: "r1", rules: saved, outbounds, restart_required: false }));
  mocks.save.mockImplementation(async (rules) => {
    saved = rules;
    return { revision: "r2", rules, outbounds, restart_required: false };
  });
  const view = renderPage();
  const input = await screen.findByDisplayValue("app.exe");
  const row = within(input.closest("tr") as HTMLElement);
  fireEvent.click(row.getByRole("button", { name: /Egress: / }));
  fireEvent.click(screen.getByRole("option", { name: "routing_outbound_reject" }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith(
    [expect.objectContaining({ outbound: "reject" })], expect.any(Array), "r1",
  ), { timeout: 4000 });
  view.unmount();
  renderPage();
  await screen.findByDisplayValue("app.exe");
  expect(screen.queryByText(/Outbound reject is disabled or unavailable/)).toBeNull();
  expect(screen.getByRole("switch", { name: "Enable rule app.exe" })).toHaveProperty("checked", true);
});

it("offers reject in browser preview for new, existing, and batch rules", async () => {
  mocks.snapshot.mockRejectedValueOnce(new Error("Browser preview has no desktop bridge"));
  renderPage();
  const input = await screen.findByDisplayValue("application-01.exe");
  compose();
  const newEgress = screen.getByRole("button", { name: /New rule egress$/ });
  fireEvent.click(newEgress);
  fireEvent.click(screen.getByRole("option", { name: "routing_outbound_reject" }));
  expect(newEgress.textContent).toContain("routing_outbound_reject");

  const row = within(input.closest("tr") as HTMLElement);
  const rowEgress = row.getByRole("button", { name: /Egress: / });
  fireEvent.click(rowEgress);
  expect(screen.getByRole("option", { name: "routing_outbound_reject" })).toBeTruthy();
  fireEvent.keyDown(screen.getByRole("listbox"), { key: "Escape" });

  chooseAction(/Batch add/);
  const dialog = within(await screen.findByRole("dialog"));
  const batchEgress = dialog.getByRole("button", { name: /Egress policy$/ });
  expect(batchEgress.textContent).toContain("routing_outbound_reject");
  fireEvent.click(batchEgress);
  expect(screen.getByRole("option", { name: "routing_outbound_reject" })).toBeTruthy();
});

it("preserves row identity when the backend normalizes priority and casing", () => {
  const submitted = [{ id: "selected-rule", match_type: "process", value: "App.exe", outbound: "direct", priority: 70, disabled: true }];
  const saved = reconcileSavedDrafts([{ match_type: "process", value: "app.exe", outbound: "direct", priority: 2, disabled: true }], submitted);
  expect(saved[0]).toMatchObject({ id: "selected-rule", priority: 2, disabled: true });
  expect(saved.filter((rule) => !new Set(["selected-rule"]).has(rule.id))).toEqual([]);
});

it("keeps selected rows deletable after normalized settings are saved", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [{ match_type: "process", value: "app.exe", outbound: "direct", priority: 70 }], outbounds, restart_required: false });
  mocks.save.mockImplementation(async (rules) => ({ revision: "r2", rules: rules.map((rule: any) => ({ ...rule, priority: 2 })), outbounds, restart_required: false }));
  renderPage();
  fireEvent.click(await screen.findByRole("switch", { name: "Enable rule app.exe" }));
  const selection = screen.getByRole("checkbox", { name: "Select app.exe" }) as HTMLInputElement;
  if (!selection.checked) fireEvent.click(selection);
  await waitFor(() => expect(mocks.save).toHaveBeenCalled(), { timeout: 4000 });
  await waitFor(() => expect(screen.getByRole("checkbox", { name: "Select app.exe" })).toHaveProperty("checked", true));
  fireEvent.click(screen.getByRole("button", { name: /Delete selected/ }));
  fireEvent.click(screen.getByRole("button", { name: "Delete" }));
  await waitFor(() => expect(mocks.save).toHaveBeenLastCalledWith([], expect.any(Array), "r2"), { timeout: 4000 });
});

it("disables unavailable rules across tabs and persists priority without deleting rules", async () => {
  renderPage();
  await screen.findByRole("switch", { name: "Enable rule old.exe" });
  chooseAction(/Disable unavailable rules/);
  await waitFor(() => expect(mocks.save).toHaveBeenCalled(), { timeout: 4000 });
  expect(mocks.save).toHaveBeenNthCalledWith(1, expect.any(Array), expect.any(Array), "r1");
  const saved = mocks.save.mock.calls[mocks.save.mock.calls.length - 1][0];
  expect(saved).toHaveLength(3);
  expect(saved[0]).toMatchObject({ disabled: true, priority: 70, outbound: "nic_old" });
  expect(saved[1].disabled).toBeUndefined();
  expect(saved[2].disabled).toBe(true);
  expect((screen.getByRole("switch", { name: "Enable rule old.exe" }) as HTMLInputElement).checked).toBe(false);
  expect(screen.queryByRole("spinbutton")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: /Match order$/ }));
  expect(screen.getAllByRole("option")).toHaveLength(6);
  fireEvent.click(screen.getByRole("option", { name: "IP → Domain → Process" }));
  await waitFor(() => expect(mocks.save).toHaveBeenLastCalledWith(expect.any(Array), ["ip", "domain", "process"], "r2"), { timeout: 4000 });
});

it("keeps rules unchanged when refreshing adapter availability fails", async () => {
  renderPage();
  await screen.findByRole("switch", { name: "Enable rule old.exe" });
  mocks.snapshot.mockRejectedValueOnce(new Error("Adapter enumeration failed"));
  chooseAction(/Disable unavailable rules/);
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Egress check failed" })));
  expect(mocks.save).not.toHaveBeenCalled();
  expect((screen.getByRole("switch", { name: "Enable rule old.exe" }) as HTMLInputElement).checked).toBe(true);
});


it("keeps existing rows and waits for a complete version before replacing the editor", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  mocks.snapshot.mockResolvedValueOnce({ rules: [], outbounds, revision: " " });
  fireEvent.click(screen.getByRole("button", { name: "Reload" }));
  await screen.findByText(/Missing rule version/);
  expect(screen.getByDisplayValue("browser.exe")).toBeTruthy();
  expect(mocks.save).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "Reload" }));
  await waitFor(() => expect(screen.queryByText(/Missing rule version/)).toBeNull());
  expect(screen.getByDisplayValue("browser.exe")).toBeTruthy();
});

it("preserves the edited order and pauses writes when the save receipt lacks a version", async () => {
  mocks.snapshot.mockResolvedValueOnce({ rules: [], outbounds, revision: "r1", restart_required: false });
  mocks.save.mockResolvedValueOnce({ rules: [], outbounds, restart_required: false });
  renderPage();
  await screen.findByText(/Saved [0-9]/);
  const order = screen.getByRole("button", { name: /Match order$/ });
  fireEvent.click(order);
  fireEvent.click(screen.getByRole("option", { name: "IP → Domain → Process" }));
  await screen.findByText(/Missing rule version/, {}, { timeout: 4000 });
  expect(order.textContent).toContain("IP → Domain → Process");
  expect(screen.getByText("Unsaved changes")).toBeTruthy();
  expect(screen.getByRole("button", { name: "Save changes" })).toHaveProperty("disabled", true);
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith([], ["ip", "domain", "process"], "r1");
});

it("does not silently submit a rejected order change twice and still permits an explicit retry", async () => {
  mocks.snapshot.mockResolvedValueOnce({ rules: [], outbounds, revision: "r1", restart_required: false });
  mocks.save.mockRejectedValueOnce(new Error("Write interrupted"));
  renderPage();
  await screen.findByText(/Saved [0-9]/);
  fireEvent.click(screen.getByRole("button", { name: /Match order$/ }));
  fireEvent.click(screen.getByRole("option", { name: "IP → Domain → Process" }));
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Save failed" })));
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 850)); });
  expect(mocks.save).toHaveBeenCalledExactlyOnceWith([], ["ip", "domain", "process"], "r1");
  fireEvent.click(screen.getByRole("button", { name: "Save changes" }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledTimes(2));
  await waitFor(() => expect(screen.queryByText("Unsaved changes")).toBeNull());
});

it("saves type order with an empty rule list", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [], outbounds, restart_required: false, match_order: ["domain", "ip", "process"] });
  renderPage();
  const order = await screen.findByRole("button", { name: /Match order$/ });
  await waitFor(() => expect(order.textContent).toContain("Domain → IP → Process"));
  fireEvent.click(order);
  fireEvent.click(screen.getByRole("option", { name: "IP → Process → Domain" }));
  await waitFor(() => expect(mocks.save).toHaveBeenLastCalledWith([], ["ip", "process", "domain"], "r1"), { timeout: 4000 });
});

it.each([{ rules: [] }, { rules: [{ match_type: "process", value: "app.exe", outbound: "direct" }] }])("persists match order when leaving immediately after selection (%j)", async ({ rules }) => {
  let saved = { revision: "r1", rules, outbounds, restart_required: false, match_order: ["process", "domain", "ip"] };
  mocks.snapshot.mockImplementation(async () => saved);
  let finishSave!: () => void;
  mocks.save.mockImplementation((nextRules, order) => new Promise(resolve => {
    finishSave = () => { saved = { ...saved, rules: nextRules, match_order: order }; resolve(saved); };
  }));
  const view = renderPage();
  const order = await screen.findByRole("button", { name: /Match order$/ });
  await waitFor(() => expect(order).toHaveProperty("disabled", false));
  fireEvent.click(order);
  fireEvent.click(screen.getByRole("option", { name: "IP → Domain → Process" }));
  expect(mocks.save).toHaveBeenCalledWith(expect.any(Array), ["ip", "domain", "process"], "r1");
  view.unmount();
  finishSave();
  renderPage();
  await waitFor(() => expect(screen.getByRole("button", { name: /Match order$/ }).textContent).toContain("IP → Domain → Process"));
  expect(mocks.save).toHaveBeenCalledTimes(1);
});

it("ignores a canceled file picker without offering to replace the rules", async () => {
  mocks.importRules.mockResolvedValueOnce(null);
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  chooseAction(/Import backup/);
  await waitFor(() => expect(mocks.importRules).toHaveBeenCalledOnce());
  expect(screen.queryByRole("dialog")).toBeNull();
  expect(screen.queryByRole("alertdialog")).toBeNull();
  expect(mocks.save).not.toHaveBeenCalled();
  expect(mocks.notify).not.toHaveBeenCalled();
});

it("keeps the original rules and revision after a failed import without another autosave", async () => {
  mocks.snapshot.mockResolvedValueOnce({ revision: "original", rules: [{ match_type: "process", value: "keep.exe", outbound: "direct" }], outbounds });
  mocks.importRules.mockResolvedValueOnce({ rules: [], match_order: ["ip", "domain", "process"] });
  mocks.save.mockRejectedValueOnce(new Error("write failed"));
  renderPage();
  await screen.findByDisplayValue("keep.exe");
  chooseAction(/Import backup/);
  const dialog = within(await screen.findByRole("alertdialog", { name: "Replace current routing rules?" }));
  fireEvent.click(dialog.getByRole("button", { name: "Import and replace" }));
  expect((await dialog.findByRole("alert")).textContent).toContain("write failed");
  expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({ title: "Import failed" }));
  expect(mocks.save).toHaveBeenCalledWith([], ["ip", "domain", "process"], "original");
  fireEvent.click(dialog.getByRole("button", { name: "routing_dialog_cancel" }));
  await screen.findByDisplayValue("keep.exe");
  await act(async () => { await new Promise(resolve => setTimeout(resolve, 800)); });
  expect(mocks.save).toHaveBeenCalledOnce();
});

it("does not apply a late batch preview to changed input or reuse conflict consent", async () => {
  let finish!: () => void;
  mocks.previewBatch.mockImplementationOnce(() => new Promise(resolve => {
    finish = () => resolve({ add_count: 3, conflict_count: 0, invalid_count: 0, items: [] });
  }));
  mocks.previewBatch.mockResolvedValue({ add_count: 0, conflict_count: 1, invalid_count: 0, items: [] });
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  chooseAction(/Batch add/);
  const dialog = within(await screen.findByRole("dialog"));
  const input = dialog.getByPlaceholderText(/browser\.exe/);
  const edit = (value: string) => fireEvent.change(input, { target: { value } });
  const check = () => fireEvent.click(dialog.getByRole("button", { name: "Preview 1" }));
  edit("first.exe");
  check();
  edit("second.exe");
  check();
  const conflict = { name: "Update conflicting rules to the selected egress" };
  fireEvent.click(await dialog.findByRole("checkbox", conflict));
  await act(async () => finish());
  expect(dialog.getByRole("button", { name: "Add 1 rule" })).toBeTruthy();
  edit("third.exe");
  check();
  expect(await dialog.findByRole("checkbox", conflict)).toHaveProperty("checked", false);
  expect(mocks.save).not.toHaveBeenCalled();
});

it("keeps a disabled conflict disabled when a batch replaces its egress", async () => {
  mocks.snapshot.mockResolvedValue({ revision: "r1", rules: [{ match_type: "process", value: "app.exe", outbound: "direct", disabled: true, priority: 2 }], outbounds, restart_required: false });
  // Even an older or stale preview missing the state must not re-enable it.
  let finishPreview!: () => void;
  mocks.previewBatch.mockImplementation(() => new Promise(resolve => {
    finishPreview = () => resolve({ add_count: 0, duplicate_count: 0, conflict_count: 1, invalid_count: 0, items: [{ status: "conflict", input: "app.exe", existing_outbound: "direct", rule: { match_type: "process", value: "app.exe", outbound: "aggregation" } }] });
  }));
  renderPage();
  await screen.findByRole("switch", { name: "Enable rule app.exe" });
  chooseAction(/Batch add/);
  const surface = await screen.findByRole("dialog");
  const dialog = within(surface);
  await waitFor(() => expect(surface.contains(document.activeElement)).toBe(true));
  fireEvent.change(await dialog.findByPlaceholderText(/browser\.exe/), { target: { value: "app.exe" } });
  const previewButton = dialog.getByRole("button", { name: "Preview 1" });
  // fireEvent.click does not perform the focus step of an actual mouse or
  // keyboard interaction. Exercise focus across the asynchronous update.
  act(() => previewButton.focus());
  fireEvent.click(previewButton);
  expect(previewButton.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(previewButton);
  fireEvent.click(previewButton);
  expect(mocks.previewBatch).toHaveBeenCalledTimes(1);
  await act(async () => { finishPreview(); });
  const blockedAdd = dialog.getByRole("button", { name: "Add 0 rules" });
  expect(blockedAdd).toBe(previewButton);
  expect(blockedAdd.getAttribute("aria-disabled")).toBe("true");
  expect(document.activeElement).toBe(blockedAdd);
  fireEvent.click(blockedAdd);
  expect(mocks.save).not.toHaveBeenCalled();
  const replaceConflict = await dialog.findByRole("checkbox", { name: "Update conflicting rules to the selected egress" });
  act(() => replaceConflict.focus());
  fireEvent.click(replaceConflict);
  await waitFor(() => expect(replaceConflict).toHaveProperty("checked", true));
  const addRules = await waitFor(() => {
    expect(surface.getAttribute("aria-hidden")).not.toBe("true");
    expect(surface.contains(document.activeElement)).toBe(true);
    const button = dialog.getByRole("button", { name: "Add 1 rule" });
    expect(button.getAttribute("aria-disabled")).not.toBe("true");
    expect(button).toHaveProperty("disabled", false);
    return button;
  }, { timeout: 4000 });
  fireEvent.click(addRules);
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith([expect.objectContaining({ value: "app.exe", outbound: "aggregation", disabled: true, priority: 2 })], expect.any(Array), "r1"));
  await waitFor(() => expect(screen.getByRole("switch", { name: "Enable rule app.exe" })).toHaveProperty("checked", false));
});


it("refreshes cached rules on return without clearing filters, selection, or the add draft", async () => {
  const page = (active: boolean) => <PageActivity.Provider value={active}><RoutingPage /></PageActivity.Provider>;
  const view = render(page(true));
  const rule = await screen.findByDisplayValue("browser.exe");
  fireEvent.click(screen.getByRole("checkbox", { name: "Select browser.exe" }));
  fireEvent.change(screen.getByRole("searchbox", { name: "Filter current rules" }), { target: { value: "browser" } });
  compose();
  fireEvent.change(screen.getByRole("textbox", { name: "New rule match value" }), { target: { value: "draft.exe" } });
  view.rerender(page(false));
  mocks.snapshot.mockResolvedValueOnce({ revision: "r1", rules: [{ match_type: "process", value: "browser.exe", outbound: "aggregation" }], outbounds, restart_required: false });
  view.rerender(page(true));
  await waitFor(() => expect(screen.getByRole("button", { name: /Egress: browser.exe$/ }).textContent).toBe("routing_outbound_aggregation"));
  expect(screen.getByDisplayValue("browser.exe")).toBe(rule);
  expect(screen.getByRole("checkbox", { name: "Select browser.exe" })).toHaveProperty("checked", true);
  expect(screen.getByRole("searchbox", { name: "Filter current rules" })).toHaveProperty("value", "browser");
  expect(screen.getByRole("textbox", { name: "New rule match value" })).toHaveProperty("value", "draft.exe");
});

it("discovers a newly paired exit on return without replacing an unsaved rule", async () => {
  const page = (active: boolean) => <PageActivity.Provider value={active}><RoutingPage /></PageActivity.Provider>;
  const view = render(page(true));
  const field = await screen.findByDisplayValue("browser.exe");
  fireEvent.change(field, { target: { value: "" } });
  expect(screen.getByText("Unsaved changes")).toBeTruthy();
  view.rerender(page(false));
  mocks.snapshot.mockResolvedValueOnce({ revision: "r1", rules: [], outbounds: paired, restart_required: false });
  view.rerender(page(true));
  await screen.findByText(/Gateway rules apply only/);
  expect(field.isConnected).toBe(true);
  expect(field).toHaveProperty("value", "");
  compose();
  openNewEgress();
  expect(screen.getByRole("option", { name: /Cloud Gateway · remote_ab/ })).toBeTruthy();
  expect(mocks.save).not.toHaveBeenCalled();
});

it("opens a focused editor, keeps drafts on Escape and supports quick filtering", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  const editor = { name: "New rule match value" };
  expect(screen.queryByRole("textbox", editor)).toBeNull();
  fireEvent.keyDown(window, { key: "n", ctrlKey: true });
  const input = screen.getByRole("textbox", editor);
  expect(document.activeElement).toBe(input);
  fireEvent.change(input, { target: { value: "draft.exe" } });
  fireEvent.keyDown(input, { key: "Escape", isComposing: true });
  expect(document.activeElement).toBe(input);
  fireEvent.keyDown(input, { key: "Escape" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "New rule" }));
  compose();
  expect(screen.getByRole("textbox", editor)).toHaveProperty("value", "draft.exe");
  fireEvent.keyDown(window, { key: "f", ctrlKey: true });
  expect(document.activeElement).toBe(screen.getByRole("searchbox", { name: "Filter current rules" }));
  expect(mocks.save).not.toHaveBeenCalled();
});

it("submits per-rule DNS server and query type", async () => {
  renderPage();
  await screen.findByDisplayValue("browser.exe");
  compose();
  const input = screen.getByRole("textbox", { name: "New rule match value" });
  fireEvent.change(input, { target: { value: "dns.example" } });
  fireEvent.change(screen.getByRole("textbox", { name: "New rule DNS server" }), { target: { value: "8.8.8.8:5353" } });
  const type = screen.getByRole("button", { name: /New rule DNS query type/ });
  expect(type.textContent).toContain("A + AAAA");
  fireEvent.click(type);
  fireEvent.click(await screen.findByRole("option", { name: "AAAA" }));
  expect(type.textContent).toContain("AAAA");
  fireEvent.keyDown(input, { key: "Enter" });
  await waitFor(() => expect(mocks.validate).toHaveBeenCalledWith(expect.objectContaining({
    match_type: "process", value: "dns.example", dns_server: "8.8.8.8:5353", dns_query_type: "AAAA",
  }), expect.anything()));
});

it("edits DNS query type on an existing rule", async () => {
  mocks.snapshot.mockResolvedValue({
    revision: "r1", outbounds, restart_required: false,
    rules: [{ match_type: "process", value: "app.exe", outbound: "direct", dns_server: "8.8.8.8", dns_query_type: "A" }],
  });
  renderPage();
  const type = await screen.findByRole("button", { name: /DNS query type: app.exe/ });
  expect(type.textContent).toContain("A");
  fireEvent.click(type);
  fireEvent.click(await screen.findByRole("option", { name: "AAAA" }));
  await waitFor(() => expect(mocks.save).toHaveBeenCalledWith(
    [expect.objectContaining({ value: "app.exe", dns_query_type: "AAAA" })], expect.any(Array), "r1",
  ), { timeout: 4000 });
});

it("removes hidden rules from a selection before deleting", async () => {
  renderPage();
  fireEvent.click(await screen.findByRole("checkbox", { name: "Select browser.exe" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "Select old.exe" }));
  expect(screen.getByRole("button", { name: /Delete selected \(2\)/ })).toBeTruthy();
  fireEvent.change(screen.getByRole("searchbox", { name: "Filter current rules" }), { target: { value: "browser" } });
  fireEvent.click(screen.getByRole("button", { name: /Delete selected \(1\)/ }));
  fireEvent.click(screen.getByRole("button", { name: "Delete" }));
  fireEvent.change(screen.getByRole("searchbox", { name: "Filter current rules" }), { target: { value: "" } });
  expect(screen.getByDisplayValue("old.exe")).toBeTruthy();
  expect(screen.queryByDisplayValue("browser.exe")).toBeNull();
});

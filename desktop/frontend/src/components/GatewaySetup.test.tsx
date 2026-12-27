// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { GatewaySetup } from "./GatewaySetup";
import { productInfo } from "../product";
import { desktopPlatform } from "../platform/desktop";
import { parseProfile } from "../state/useGatewaySetup";

const setup = vi.hoisted(() => vi.fn());
const settings = vi.hoisted(() => ({ get: vi.fn(), update: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: {
  settings,
  engine: { snapshot: async () => ({ phase: "stopped", mode: "tun" }) },
  gateway: { setup }, routing: { snapshot: async () => ({
  outbounds: [{ id: "remote_gw_123", target: "public" }, { id: west.exit_id, target: "dual" }, { id: east.exit_id, target: "dual" }],
  rules: [{ match_type: "process", value: "app.exe", outbound: "remote_gw_123", remote_target: "public" }],
}) } } }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../preview/enabled", () => ({ designPreviewEnabled: () => false }));
vi.mock("../platform/desktop", () => ({ desktopPlatform: { openURL: vi.fn() } }));
vi.mock("../product", () => ({ productInfo: { version: "3.0.0-beta.8", repository: "https://github.com/Hypostasis-Cat/HypoMux" } }));

const profile = { version: 1, endpoint: "8.8.8.8:7443", target: "1.1.1.1:443",
  certificate: "-----BEGIN CERTIFICATE-----\nZmFrZQ==\n-----END CERTIFICATE-----" };
const inventory = [{ if_index: 5, name: "Ethernet", source_ipv4: "10.0.0.3" },
  { if_index: 8, name: "Wi-Fi", source_ipv4: "10.1.0.4" }];
const adapters = inventory.map(({ if_index, source_ipv4 }) => ({ if_index, source_ipv4, transport: "auto" }));
const paths = [{ if_index: 5, transport: "tcp", rtt_ms: 10, kbps: 4180 },
  { if_index: 8, transport: "quic", rtt_ms: 12, kbps: 7200 }];
const empty = { state: "ok", revision: "empty", inventory };
const stored = { state: "ok", revision: "123", profile, inventory, adapters, exit_id: "remote_gw_123" };
const west = { id: "gw_00000000000000000001", exit_id: "remote_gw_00000000000000000001", name: "West",
  profile: { ...profile, version: 3, target: "dual" }, adapters: [{ ...adapters[0], transport: "split" }] };
const east = { id: "gw_00000000000000000002", exit_id: "remote_gw_00000000000000000002", name: "East",
  profile: { ...west.profile, endpoint: "9.9.9.9:7443" }, adapters: [{ ...adapters[0], transport: "tcp" }] };
const multiple = { state: "ok", revision: "r1", inventory, servers: [west, east] };
const button = (name: string) => screen.findByRole("button", { name });
const chooseServer = async (name: string) => {
  fireEvent.click(await screen.findByRole("button", { name: /Select server$/ }));
  fireEvent.click(await screen.findByRole("option", { name: new RegExp(name) }));
};
beforeEach(() => {
  setup.mockReset();
  settings.get.mockReset().mockResolvedValue({ default_outbound: "direct" });
  settings.update.mockReset().mockImplementation(async patch => patch);
  vi.stubGlobal("ResizeObserver", class { observe() {} unobserve() {} disconnect() {} });
});
afterEach(() => { cleanup(); vi.unstubAllGlobals(); });

const choose = async (field: string, label: string) => {
  fireEvent.click(await screen.findByRole("button", { name: new RegExp(field + "$") }));
  fireEvent.click(await screen.findByRole("option", { name: new RegExp(label) }));
};

it("keeps ordered candidates per exit and requires at least one compatible backup", async () => {
  const alternate = { ...east, id: "gw_03", exit_id: "remote_gw_03", name: "North" };
  const legacy = { ...east, id: "gw_04", exit_id: "remote_gw_04", name: "Old", profile };
  const policy = { bonding_mode: "latency", server_selection: "failover", fallback_ids: [alternate.id, east.id] };
  setup.mockResolvedValueOnce({ ...multiple, servers: [west, east, alternate, legacy] })
    .mockResolvedValueOnce({ state: "ok", revision: "r2", exit_id: west.exit_id, paths })
    .mockResolvedValueOnce({ ...multiple, revision: "r2", servers: [{ ...west, ...policy }, east, alternate, legacy] });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />);
  await choose("Bonding mode", "Low latency");
  await choose("Server selection", "Failover");
  expect(await button("Verify and save")).toHaveProperty("disabled", true);
  expect(screen.queryByRole("checkbox", { name: "Old" })).toBeNull();
  expect(screen.queryByRole("checkbox", { name: "West" })).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", { name: "North" }));
  fireEvent.click(screen.getByRole("checkbox", { name: "East" }));
  fireEvent.click(await button("Verify and save"));
  await button("Configure routing");
  expect(setup.mock.calls[1][0]).toEqual({ action: "save", revision: "r1", name: "West", server_id: west.id,
    profile: west.profile, adapters: west.adapters, ...policy });
  await chooseServer("East");
  expect(screen.queryByRole("checkbox", { name: "North" })).toBeNull();
  await chooseServer("West");
  expect(screen.getByRole("checkbox", { name: "North" })).toHaveProperty("checked", true);
  await choose("Server selection", "This server only");
  expect(screen.queryByRole("checkbox", { name: "North" })).toBeNull();
  fireEvent.click(await button("Cancel changes"));
  expect(screen.getByRole("checkbox", { name: "North" })).toHaveProperty("checked", true);
});

it("sends explicit defaults to reset a saved policy and clears all fallback references", async () => {
  const bonded = { ...west, bonding_mode: "speed", server_selection: "smart", fallback_ids: [east.id] };
  setup.mockResolvedValueOnce({ ...multiple, servers: [bonded, east] })
    .mockResolvedValueOnce({ state: "ok", revision: "r2", exit_id: west.exit_id, paths })
    .mockResolvedValueOnce({ ...multiple, revision: "r2" });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />);
  await choose("Bonding mode", "Adaptive");
  await choose("Server selection", "This server only");
  fireEvent.click(await button("Verify and save"));
  await button("Configure routing");
  expect(setup.mock.calls[1][0]).toEqual({ action: "save", revision: "r1", name: "West", server_id: west.id,
    adapters: west.adapters, profile: west.profile, bonding_mode: "auto", server_selection: "fixed" });
  expect(screen.queryByRole("checkbox", { name: "East" })).toBeNull();
});

it("requires confirmation for the cloud default and patches only that setting", async () => {
  setup.mockResolvedValue(multiple);
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  const trigger = await button("Set as global default");
  await waitFor(() => expect(trigger).toHaveProperty("disabled", false));
  fireEvent.click(trigger);
  const dialog = await screen.findByRole("alertdialog");
  expect(settings.update).not.toHaveBeenCalled();
  fireEvent.click(within(dialog).getByRole("button", { name: "Set as global default" }));
  await screen.findByText("Saved global default");
  expect(settings.update.mock.calls).toEqual([[{ default_outbound: west.exit_id }, ["default_outbound"]]]);
  expect(setup).toHaveBeenCalledTimes(1);
});

it("blocks cloud defaults while app-list-only routing is active", async () => {
  setup.mockResolvedValue(multiple);
  settings.get.mockResolvedValue({ local_policy: { only_apps: true } });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  await screen.findByText(/Turn off app-list-only/);
  expect(await button("Set as global default")).toHaveProperty("disabled", true);
});

it("keeps separate transports and stable routing identities for multiple gateways sharing an adapter", async () => {
  const routing = vi.fn();
  const changed = { ...east, adapters: [...east.adapters, adapters[1]] };
  setup.mockResolvedValueOnce(multiple).mockResolvedValueOnce({ state: "ok", revision: "r2", exit_id: east.exit_id, paths })
    .mockResolvedValueOnce({ ...multiple, revision: "r2", servers: [west, changed] });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={routing} />);
  await screen.findByText("Match protocol", { selector: ".select__value" });
  await chooseServer("East");
  expect(screen.getByLabelText("Server name")).toHaveProperty("value", "East");
  expect(screen.getByText("TCP + TLS only", { selector: ".select__value" })).toBeTruthy();
  fireEvent.click(screen.getByRole("checkbox", { name: "Wi-Fi" }));
  expect(screen.getByRole("button", { name: /Select server$/ })).toHaveProperty("disabled", true);
  fireEvent.click(await button("Verify and save"));
  fireEvent.click(await button("Configure routing"));
  expect(setup.mock.calls[1][0]).toEqual({ action: "save", revision: "r1", name: "East", server_id: east.id,
    adapters: changed.adapters, profile: east.profile });
  expect(routing).toHaveBeenCalledWith(expect.any(Element), { id: east.exit_id, target: "dual" });
  await chooseServer("West");
  expect(screen.getByText("Match protocol", { selector: ".select__value" })).toBeTruthy();
  expect(screen.getByRole("checkbox", { name: "Wi-Fi" })).toHaveProperty("checked", false);
});

it("creates a new named pairing without sending the selected server ID or its saved paths", async () => {
  setup.mockResolvedValueOnce({ ...multiple, servers: [west] })
    .mockResolvedValueOnce({ state: "ok", device: "ZmFrZQ==" })
    .mockResolvedValueOnce({ state: "ok", paths })
    .mockResolvedValueOnce({ state: "ok", revision: "r2", exit_id: east.exit_id, paths })
    .mockResolvedValueOnce({ ...multiple, revision: "r2", servers: [west, { ...east, adapters }] });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />);
  fireEvent.click(await button("Add server"));
  fireEvent.click(await button("Import existing server"));
  fireEvent.change(screen.getByLabelText("Server profile"), { target: { value: JSON.stringify(east.profile) } });
  fireEvent.click(await button("Prepare device certificate"));
  fireEvent.change(await screen.findByLabelText("Server name"), { target: { value: " East " } });
  fireEvent.click(await button("Verify connection"));
  fireEvent.click(await button("Verify and save"));
  await button("Configure routing");
  expect(screen.getByLabelText("Server name")).toHaveProperty("value", "East");
  expect(setup.mock.calls[3][0]).toEqual({ action: "save", revision: "r1", profile: east.profile, name: "East", adapters });
  expect(setup.mock.calls[4][0]).toEqual({ action: "inspect" });
});

it("renames without a network probe, validates Unicode length and requires confirmation to delete", async () => {
  const name = "🌏".repeat(40);
  setup.mockResolvedValueOnce(multiple).mockResolvedValueOnce({ state: "ok", revision: "r2" })
    .mockResolvedValueOnce({ ...multiple, revision: "r2", servers: [{ ...west, name }, east] })
    .mockResolvedValueOnce({ state: "ok", revision: "r3" })
    .mockResolvedValueOnce({ ...multiple, revision: "r3", servers: [east] });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />);
  const input = await screen.findByLabelText("Server name");
  fireEvent.change(input, { target: { value: name + "!" } });
  expect(await button("Save name")).toHaveProperty("disabled", true);
  fireEvent.change(input, { target: { value: "E\u200bast" } });
  expect(await button("Save name")).toHaveProperty("disabled", true);
  fireEvent.change(input, { target: { value: name } });
  fireEvent.click(await button("Save name"));
  await button("Configure routing");
  expect(setup.mock.calls[1][0]).toEqual({ action: "rename", revision: "r1", server_id: west.id, name });
  fireEvent.click(await button("Delete server"));
  fireEvent.click(await button("Cancel"));
  expect(setup).toHaveBeenCalledTimes(3);
  fireEvent.click(await button("Delete server"));
  fireEvent.click(await button("Confirm deletion"));
  await waitFor(() => expect(screen.getByLabelText("Server name")).toHaveProperty("value", "East"));
  expect(setup.mock.calls[3][0]).toEqual({ action: "delete", server_id: west.id, revision: "r2" });
});

it("reloads the catalog without replaying a completed mutation if the follow-up read fails", async () => {
  setup.mockResolvedValueOnce(multiple).mockResolvedValueOnce({ state: "ok", revision: "r2" })
    .mockRejectedValueOnce(new Error("unavailable"))
    .mockResolvedValueOnce({ ...multiple, revision: "r2", servers: [{ ...west, name: "Berlin" }, east] });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.change(await screen.findByLabelText("Server name"), { target: { value: "Berlin" } });
  fireEvent.click(await button("Save name"));
  fireEvent.click(await button("Reload"));
  expect(await screen.findByLabelText("Server name")).toHaveProperty("value", "Berlin");
  expect(setup.mock.calls.map(([request]) => request.action)).toEqual(["inspect", "rename", "inspect", "inspect"]);
});

it("keeps the remaining servers accessible when an expired server is still referenced", async () => {
  setup.mockResolvedValueOnce({ ...multiple, servers: [{ ...west, error: "profile" }, east] })
    .mockResolvedValueOnce({ state: "error", error: "in_use" });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />);
  expect(await screen.findByLabelText("Server name")).toHaveProperty("value", "East");
  await chooseServer("West");
  await screen.findByText(/This server certificate is invalid/);
  expect(screen.queryByText("Verify connection")).toBeNull();
  fireEvent.click(await button("Delete server"));
  fireEvent.click(await button("Confirm deletion"));
  await waitFor(() => expect(screen.getByRole("alertdialog").textContent).toMatch(/Change or remove all routing rules/));
  expect(setup.mock.calls[1][0]).toEqual({ action: "delete", server_id: west.id, revision: "r1" });
});

it("can break a cycle of expired servers offline and keeps the selected exit across revisions", async () => {
  const first = { ...west, error: "profile", server_selection: "smart", fallback_ids: [east.id] };
  const second = { ...east, error: "profile", server_selection: "failover", fallback_ids: [west.id] };
  setup.mockResolvedValueOnce({ ...multiple, inventory: [], servers: [first, second] })
    .mockResolvedValueOnce({ state: "ok", revision: "r2" })
    .mockResolvedValueOnce({ ...multiple, revision: "r2", inventory: [], servers: [second, { ...west, error: "profile" }] })
    .mockResolvedValueOnce({ state: "ok", revision: "r3" })
    .mockResolvedValueOnce({ ...multiple, revision: "r3", inventory: [], servers: [{ ...west, error: "profile" }] });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  await screen.findByText(/This server certificate is invalid/);
  fireEvent.click(await button("Clear candidates"));
  const dialog = await screen.findByRole("alertdialog");
  expect(dialog.textContent).toContain("West");
  expect(dialog.textContent).toContain("This works offline");
  fireEvent.click(within(dialog).getByRole("button", { name: "Cancel" }));
  expect(setup).toHaveBeenCalledTimes(1);
  fireEvent.click(await button("Clear candidates"));
  fireEvent.click(await button("Confirm clearing"));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(screen.queryByRole("button", { name: "Clear candidates" })).toBeNull();
  expect(screen.getByText(/This server certificate is invalid/)).toBeTruthy();
  expect(setup.mock.calls).toEqual([[{ action: "inspect" }],
    [{ action: "clear_fallbacks", server_id: west.id, revision: "r1" }], [{ action: "inspect" }]]);
  await chooseServer("East");
  fireEvent.click(await button("Delete server"));
  fireEvent.click(await button("Confirm deletion"));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(setup.mock.calls[3][0]).toEqual({ action: "delete", server_id: east.id, revision: "r2" });
});

it("protects unsaved changes and requires a reload after a stale candidate removal", async () => {
  const pooled = { ...west, server_selection: "failover", fallback_ids: [east.id] };
  setup.mockResolvedValueOnce({ ...multiple, servers: [pooled, east] })
    .mockResolvedValueOnce({ state: "error", error: "conflict" })
    .mockResolvedValueOnce({ ...multiple, revision: "r2" });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.change(await screen.findByLabelText("Server name"), { target: { value: "New name" } });
  expect(screen.queryByRole("button", { name: "Clear candidates" })).toBeNull();
  fireEvent.click(await button("Cancel changes"));
  fireEvent.click(await button("Clear candidates"));
  fireEvent.click(await button("Confirm clearing"));
  const dialog = within(await screen.findByRole("alertdialog"));
  await dialog.findByText(/The pairing plan has changed/);
  expect(dialog.getByRole("button", { name: "Confirm clearing" })).toHaveProperty("disabled", true);
  fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
  fireEvent.click(await button("Reload"));
  await waitFor(() => expect(screen.queryByRole("button", { name: "Clear candidates" })).toBeNull());
  expect(setup.mock.calls.map(([request]) => request.action)).toEqual(["inspect", "clear_fallbacks", "inspect"]);
});

it("explains invalid deployment fields and keeps the command unavailable until both hosts are valid", async () => {
  setup.mockResolvedValueOnce(empty);
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.click(await button("Set up server"));
  const server = screen.getByLabelText("Server public IPv4 and port");
  fireEvent.change(server, { target: { value: "8.8.8.8:443" } });
  expect(screen.getByText(/public IPv4 address and a port/)).toBeTruthy();
  expect(await button("Copy setup command")).toHaveProperty("disabled", true);
  fireEvent.change(server, { target: { value: profile.endpoint } });
  await choose("Forwarding scope", "Fixed service");
  const target = screen.getByLabelText("Allowed destination");
  fireEvent.change(target, { target: { value: "8.8.8.8:443" } });
  expect(screen.getByText(/destination IP must differ/)).toBeTruthy();
  expect(await button("Copy setup command")).toHaveProperty("disabled", true);
  fireEvent.change(target, { target: { value: profile.target } });
  expect(await button("Copy setup command")).toHaveProperty("disabled", false);
  expect(screen.queryByText(/destination IP must differ/)).toBeNull();
  expect(setup).toHaveBeenCalledTimes(1);
});

it("explains an empty path selection and clears the warning when an adapter is restored", async () => {
  setup.mockResolvedValueOnce(multiple);
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  const ethernet = await screen.findByRole("checkbox", { name: "Ethernet" });
  fireEvent.click(ethernet);
  expect(screen.getByText("0 of 4 selected")).toBeTruthy();
  expect(screen.getByText(/Select at least one adapter/)).toBeTruthy();
  expect(await button("Verify and save")).toHaveProperty("disabled", true);
  fireEvent.click(ethernet);
  expect(screen.queryByText(/Select at least one adapter/)).toBeNull();
  expect(screen.getByText("1 of 4 selected")).toBeTruthy();
});

it("offers dual-stack deployment over an IPv4 endpoint and requires an explicit v3 grant", async () => {
  setup.mockResolvedValueOnce(empty).mockResolvedValueOnce({ state: "ok", device: "ZmFrZQ==" })
    .mockResolvedValueOnce({ state: "ok", paths: paths.map(p => ({ ...p, transport: "tcp", quic_ready: true })) });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.click(await button("Set up server"));
  const version = productInfo.version;
  expect(screen.getByText(`Matching server · Linux v${version}`)).toBeTruthy();
  for (const [mirror, base] of [["GitHub", "https://github.com/Hypostasis-Cat/HypoMux"], ["CNB", "https://cnb.cool/Hypostasis-Cat/HypoMux/-"]]) {
    for (const label of ["AMD64", "ARM64", "SHA-256"]) {
      const file = label === "SHA-256" ? "SHA256SUMS.txt" : `HypoMux-Server-${version}-linux-${label.toLowerCase()}.tar.gz`;
      const url = `${base}/releases/download/v${version}/${file}`;
      const link = screen.getByRole("link", { name: `${mirror} · ${label}` });
      expect(link.getAttribute("href")).toBe(url);
      fireEvent.click(link);
      expect(desktopPlatform.openURL).toHaveBeenLastCalledWith(url);
    }
  }
  fireEvent.change(screen.getByLabelText("Server public IPv4 and port"), { target: { value: profile.endpoint } });
  expect(screen.getByText(`./hypomux-server setup -endpoint 8.8.8.8:7443 -target dual -client-version ${version}`)).toBeTruthy();
  expect(screen.getByText(/Both Ethernet and Wi-Fi/)).toBeTruthy();
  fireEvent.click(await button("Import profile"));
  const dual = { ...profile, version: 3, target: "dual" };
  expect(parseProfile(JSON.stringify(dual))).toEqual(dual);
  expect(parseProfile(JSON.stringify({ ...dual, version: 2 }))).toBeUndefined();
  expect(parseProfile(JSON.stringify({ ...dual, target: "public" }))).toBeUndefined();
  fireEvent.change(screen.getByLabelText("Server profile"), { target: { value: JSON.stringify(dual) } });
  fireEvent.click(await button("Prepare device certificate"));
  fireEvent.click(await button("Verify connection"));
  await button("Verify and save");
  expect(setup.mock.calls[2][0]).toEqual({ action: "verify", profile: dual, adapters });
  expect(screen.getByText("IPv4 + IPv6 · TCP / UDP")).toBeTruthy();
});

it("keeps fixed and public grants separate, and reports when UDP has no usable path", async () => {
  const dynamic = { ...profile, version: 2, target: "public" };
  expect(parseProfile(JSON.stringify(dynamic))).toEqual(dynamic);
  expect(parseProfile(JSON.stringify({ ...dynamic, version: 1 }))).toBeUndefined();
  expect(parseProfile(JSON.stringify({ ...profile, version: 2 }))).toBeUndefined();
  const routing = vi.fn();
  setup.mockResolvedValueOnce(empty).mockResolvedValueOnce({ state: "ok", device: "ZmFrZQ==" })
    .mockResolvedValueOnce({ state: "ok", paths: [paths[0]] })
    .mockResolvedValueOnce({ state: "ok", paths: [{ ...paths[0], quic_ready: true }], revision: "123", exit_id: stored.exit_id });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={routing} />);
  fireEvent.click(await button("Import existing server"));
  fireEvent.change(screen.getByLabelText("Server profile"), { target: { value: JSON.stringify(dynamic) } });
  fireEvent.click(await button("Prepare device certificate"));
  await button("Verify connection");
  fireEvent.click(screen.getByRole("checkbox", { name: "Wi-Fi" }));
  fireEvent.click(await button("Verify connection"));
  await screen.findByText(/No QUIC probe succeeded/);
  expect(setup.mock.calls[2][0].adapters).toEqual([adapters[0]]);
  fireEvent.click(await button("Verify and save"));
  fireEvent.click(await button("Configure routing"));
  expect(screen.queryByText(/No QUIC probe succeeded/)).toBeNull();
  expect(await screen.findByText("1 matching rule")).toBeTruthy();
  expect(routing).toHaveBeenCalledWith(expect.any(Element), { id: stored.exit_id, target: "public" });
});

it("offers matching downloads after failed verification without changing the existing pairing", async () => {
  setup.mockResolvedValueOnce(stored).mockResolvedValueOnce({ state: "error", error: "unreachable", paths: [] });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.click(await button("Verify connection"));
  expect(await screen.findByText("./hypomux-server version")).toBeTruthy();
  expect(screen.getByText(/keep gateway-data/)).toBeTruthy();
  expect(screen.getByRole("link", { name: "CNB · ARM64" }).getAttribute("href"))
    .toContain(`/releases/download/v${productInfo.version}/`);
  expect(setup.mock.calls.map(([req]) => req.action)).toEqual(["inspect", "verify"]);
});

it("explains how to retry when only QUIC is reachable on a split path", async () => {
  const dynamic = { ...profile, version: 2, target: "public" };
  const split = { ...adapters[0], transport: "split" };
  setup.mockResolvedValueOnce({ ...stored, profile: dynamic, adapters: [split] })
    .mockResolvedValueOnce({ state: "error", error: "unreachable", paths: [
      { if_index: split.if_index, transport: "", quic_ready: true },
    ] });
  render(<GatewaySetup active onAdvanced={vi.fn()} />);
  fireEvent.click(await button("Verify connection"));
  expect(await screen.findByText("QUIC available")).toBeTruthy();
  expect(screen.getByText(/select QUIC only or Auto and retry/)).toBeTruthy();
  expect(screen.queryByText("./hypomux-server version")).toBeNull();
  expect(screen.queryByText("Unreachable")).toBeNull();
  expect(setup.mock.calls[1][0].adapters).toEqual([split]);
});

it("only verifies on demand, exposes partial failures and persists exactly the chosen adapters", async () => {
  const routing = vi.fn();
  setup.mockResolvedValueOnce(empty).mockResolvedValueOnce({ state: "ok", device: "ZmFrZQ==" })
    .mockResolvedValueOnce({ state: "ok", paths: [paths[0], { ...paths[1], transport: "" }] })
    .mockResolvedValueOnce({ state: "ok", paths: [paths[0]], revision: "123", exit_id: stored.exit_id });
  render(<GatewaySetup active onAdvanced={vi.fn()} onOpenRouting={routing} />);
  fireEvent.click(await button("Import existing server"));
  expect(setup.mock.calls).toEqual([[{ action: "inspect" }]]);
  const editor = screen.getByLabelText("Server profile");
  fireEvent.change(editor, { target: { value: "-----BEGIN PRIVATE KEY-----" } });
  expect(await button("Prepare device certificate")).toHaveProperty("disabled",true);
  fireEvent.change(editor, { target: { value: JSON.stringify(profile) } });
  fireEvent.click(await button("Prepare device certificate"));
  await screen.findByText(/approve -device 'ZmFrZQ=='/);
  expect(setup).toHaveBeenCalledTimes(2);
  fireEvent.click(await button("Verify connection"));
  await screen.findByText("Unreachable");
  expect(screen.queryByText("Configure routing")).toBeNull();
  fireEvent.click(screen.getByRole("checkbox", { name: "Wi-Fi" }));
  fireEvent.click(await button("Verify and save"));
  fireEvent.click(await button("Configure routing"));
  expect(routing).toHaveBeenCalledOnce();
  expect(setup.mock.calls.slice(1)).toEqual([[{ action: "identity", profile }],
    [{ action: "verify", profile, adapters }], [{ action: "save", profile, adapters: [adapters[0]], revision: "empty" }]]);
});

it("preserves a saved server on return and does not replay or silently retry a failed write", async () => {
  setup.mockResolvedValueOnce(stored).mockResolvedValueOnce(structuredClone(stored))
    .mockRejectedValueOnce(new Error("private details"));
  const page = (active: boolean) => <GatewaySetup active={active} onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />;
  const view = render(page(true));
  await button("Configure routing");
  expect(setup.mock.calls).toEqual([[{ action: "inspect" }]]);
  view.rerender(page(false));
  view.rerender(page(true));
  await waitFor(() => expect(screen.getByRole("button", { name: "Verify connection" })).toHaveProperty("disabled",false));
  fireEvent.click(screen.getByRole("checkbox", { name: "Wi-Fi" }));
  fireEvent.click(await button("Verify and save"));
  await screen.findByText(/Unable to confirm/);
  expect(screen.queryByText(/private details/)).toBeNull();
  expect(setup).toHaveBeenCalledTimes(3);
});

it("offers re-pairing when the saved certificate expires while the page is hidden", async () => {
  setup.mockResolvedValueOnce(stored)
    .mockResolvedValueOnce({ state: "error", error: "profile", revision: stored.revision, inventory });
  const page = (active: boolean) => <GatewaySetup active={active} onAdvanced={vi.fn()} onOpenRouting={vi.fn()} />;
  const view = render(page(true));
  await button("Configure routing");
  view.rerender(page(false));
  view.rerender(page(true));
  await screen.findByText(/invalid or expired/);
  expect(screen.queryByText("Configure routing")).toBeNull();
  fireEvent.click(await button("Import existing server"));
  expect(screen.getByLabelText("Server profile")).toBeTruthy();
  expect(setup.mock.calls).toEqual([[{ action: "inspect" }], [{ action: "inspect" }]]);
});

it("preserves manual plans and refuses an untrusted profile or approval command", async () => {
  expect(parseProfile(JSON.stringify({ ...profile, key: "unexpected" }))).toBeUndefined();
  expect(parseProfile(JSON.stringify({ ...profile, endpoint: "host:99 && extra" }))).toBeUndefined();
  const advanced = vi.fn();
  setup.mockResolvedValue({ state: "error", error: "plan" });
  render(<GatewaySetup active onAdvanced={advanced} />);
  fireEvent.click(await button("View existing exits"));
  expect(advanced).toHaveBeenCalledOnce();
  expect(screen.queryByText("Set up server")).toBeNull();
  expect(setup).toHaveBeenCalledOnce();
});

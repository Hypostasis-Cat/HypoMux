// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { defaultAppearance } from "../theme/appearance.presets";
import { ToolsPage } from "./ToolsPage";
import { SettingsPage } from "./SettingsPage";
import { PageActivity } from "../components/shell/PageActivity";

const mocks = vi.hoisted(() => ({
  get: vi.fn(),
  allow: vi.fn(),
  migrationStatus: vi.fn(),
  migrateLegacy: vi.fn(),
  rollbackLegacy: vi.fn(),
  update: vi.fn(),
  routing: vi.fn(),
  notify: vi.fn(),
  locale: "en",
  translate: (key: string) => key,
  setLocale: vi.fn(),
  preflight: vi.fn(),
  setSteamCDNEnabled: vi.fn(),
  steamCDNStatus: vi.fn(),
  hotspotPreferences: vi.fn(),
  hotspotAdapters: vi.fn(),
  hotspotStatus: vi.fn(),
}));

vi.mock("../platform/services", () => ({
  appServices: {
    adapters: { allow: mocks.allow },
    tun: { preflight: mocks.preflight },
    routing: { snapshot: mocks.routing },
    engine: { hotspotAdapters: mocks.hotspotAdapters, hotspotPreferences: mocks.hotspotPreferences, setSteamCDNEnabled: mocks.setSteamCDNEnabled, steamCDNStatus: mocks.steamCDNStatus, hotspotStatus: mocks.hotspotStatus },
    settings: {
      get: mocks.get,
      update: mocks.update,
      configPath: async () => "C:\\HypoMux\\settings.json",
      migrationStatus: mocks.migrationStatus,
      migrateLegacy: mocks.migrateLegacy,
      rollbackLegacy: mocks.rollbackLegacy,
    },
  },
}));
vi.mock("../platform/desktop", () => ({ desktopPlatform: {} }));
vi.mock("../theme/appearance.store", () => ({
  useAppearance: () => ({ settings: defaultAppearance, update: vi.fn() }),
}));
vi.mock("../components/notifications/AppNotifications", () => ({
  useAppNotifications: () => ({ notify: mocks.notify }),
}));
vi.mock("../i18n/i18n", () => ({
  useI18n: () => ({ locale: mocks.locale, t: mocks.translate, setLocale: mocks.setLocale }),
}));

const initial = {
  mode: "tun", language: "en", tun_stack: "system", socks_port: 10800, http_port: 10801,
  system_proxy_takeover: true, strict_route: true, dns_server: "223.5.5.5", dns_policy: "auto",
  dns_egress_mode: "auto", selected_adapter_ids: [], adapter_weights: {},
};

beforeEach(() => {
  vi.clearAllMocks();
  mocks.locale = "en";
  window.history.replaceState(null, "", "/");
  mocks.get.mockResolvedValue(initial);
  mocks.routing.mockResolvedValue({ outbounds: [], rules: [] });
  mocks.migrationStatus.mockResolvedValue({ legacy_found: false, applied: false, message: "" });
  mocks.setSteamCDNEnabled.mockImplementation(async (enabled) => {
    const saved = { ...initial, steam_cdn_enabled: enabled };
    mocks.get.mockResolvedValue(saved);
    return saved;
  });
  mocks.steamCDNStatus.mockResolvedValue({available: true, enabled: false, probing: 0, replacements: 0, fallbacks: 0, entries: []});
  mocks.hotspotPreferences.mockResolvedValue({ ssid: "HypoMux", password: "", band: "auto" });
  mocks.hotspotAdapters.mockResolvedValue([]);
  mocks.hotspotStatus.mockResolvedValue({state: "stopped", ready: false, ssid: "", clients: 0, band: "auto", sharing_verified: false});
  mocks.update.mockImplementation(async (settings) => settings);
  class Observer {
    observe() {}
    unobserve() {}
    disconnect() {}
  }
  vi.stubGlobal("ResizeObserver", Observer);
  vi.stubGlobal("IntersectionObserver", Observer);
});

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

async function openCategory(name: string) {
  fireEvent.click(screen.getByRole("tab", { name }));
  await waitFor(() => expect(screen.getByRole("tab", { name }).getAttribute("aria-selected")).toBe("true"));
}

it("shows common preferences first and exposes one category at a time", async () => {
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  expect(screen.getByRole("tabpanel", { name: "General" })).toBeTruthy();
  expect(screen.getByRole("switch", { name: "Connect Wi-Fi at startup" })).toBeTruthy();
  expect(screen.queryByRole("textbox", { name: "DNS 1" })).toBeNull();
  expect(screen.queryByRole("switch", { name: "Enable AI features" })).toBeNull();
  await openCategory("Appearance");
  expect(screen.getByRole("tabpanel", { name: "Appearance" })).toBeTruthy();
  expect(screen.getByRole("radiogroup", { name: "Window style" })).toBeTruthy();
  expect(screen.queryByRole("tab", { name: "Surfaces" })).toBeNull();
  expect(screen.getByRole<HTMLInputElement>("radio", { name: "Opaque" }).checked).toBe(true);
  expect(screen.getByRole("radio", { name: "Gaussian blur" })).toBeTruthy();
  expect(screen.queryByRole("switch", { name: "Connect Wi-Fi at startup" })).toBeNull();
  expect(new URLSearchParams(window.location.search).get("settingsCategory")).toBe("appearance");
});

it("keeps unsaved port edits out of migration and rollback", async () => {
  mocks.migrationStatus.mockResolvedValue({ legacy_found: true, applied: true });
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  await openCategory("Network & DNS");
  fireEvent.change(screen.getByRole("spinbutton", { name: "SOCKS5" }), { target: { value: "12346" } });
  await openCategory("Configuration");
  expect(screen.getByText("Save port and DNS changes before migrating or rolling back.")).toBeTruthy();
  for (const name of ["Migrate legacy settings", "Rollback"]) {
    expect(screen.getByRole("button", { name }).hasAttribute("disabled")).toBe(true);
  }
  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  expect(document.activeElement).toBe(screen.getByRole("tab", { name: "Network & DNS" }));
  expect((await screen.findByRole("spinbutton", { name: "SOCKS5" }) as HTMLInputElement).value).toBe("12346");
});

it("keeps a rejected migration in the dialog and clears the message when reopened", async () => {
  mocks.migrationStatus.mockResolvedValueOnce({ legacy_found: true, applied: false });
  mocks.migrateLegacy.mockRejectedValueOnce(new Error("Cannot read backup"));
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  await openCategory("Configuration");
  const open = screen.getByRole("button", { name: "Migrate legacy settings" });
  fireEvent.click(open);
  await screen.findByRole("alertdialog", { name: "Migrate HypoMux v2.x settings?" });
  fireEvent.click(screen.getByRole("button", { name: "Confirm migration" }));
  expect((await screen.findByRole("alert")).textContent).toContain("Cannot read backup");
  fireEvent.click(screen.getByRole("button", { name: "routing_dialog_cancel" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  fireEvent.click(open);
  await screen.findByRole("alertdialog");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(mocks.migrateLegacy).toHaveBeenCalledOnce();
});

it.each(["migrate", "rollback"])("publishes committed %s before any follow-up read", async action => {
  const rollingBack = action === "rollback";
  mocks.migrationStatus.mockResolvedValueOnce({ legacy_found: true, applied: rollingBack })
    .mockRejectedValueOnce(new Error("status unavailable"));
  const next = { ...initial, socks_port: 23542 };
  const commit = rollingBack ? mocks.rollbackLegacy : mocks.migrateLegacy;
  commit.mockResolvedValue(next);
  const changed = vi.fn();
  window.addEventListener("hypomux:config-changed", changed, { once: true });
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  await openCategory("Configuration");
  fireEvent.click(screen.getByRole("button", { name: rollingBack ? "Rollback" : "Migrate legacy settings" }));
  fireEvent.click(await screen.findByRole("button", { name: rollingBack ? "Confirm rollback" : "Confirm migration" }));
  await waitFor(() => expect(changed).toHaveBeenCalledTimes(1));
  expect(commit).toHaveBeenCalledTimes(1);
  expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
    title: rollingBack ? "Migration rolled back" : "Legacy settings migrated", intent: "success",
  }));
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Failed to load settings" })));
  expect(mocks.notify).not.toHaveBeenCalledWith(expect.objectContaining({ title: "Configuration migration failed" }));
  await openCategory("Network & DNS");
  expect((screen.getByRole("spinbutton", { name: "SOCKS5" }) as HTMLInputElement).value).toBe("23542");
});

it("opens a linked category and restores category navigation with browser back", async () => {
  window.history.replaceState(null, "", "/?settingsCategory=network");
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  expect(screen.getByRole("tabpanel", { name: "Network & DNS" })).toBeTruthy();
  fireEvent.change(screen.getByRole("textbox", { name: "DNS 1" }), { target: { value: "1.1.1.1" } });
  await openCategory("General");
  expect(screen.getByRole("button", { name: "Review changes" })).toBeTruthy();
  await act(async () => window.history.back());
  await screen.findByRole("tabpanel", { name: "Network & DNS" });
  expect((screen.getByRole("textbox", { name: "DNS 1" }) as HTMLInputElement).value).toBe("1.1.1.1");
  expect(mocks.update).not.toHaveBeenCalled();
});

it("handles each Home shortcut once, restoring General without discarding network edits", async () => {
  const show = (generalRequest: number, active = true) => (
    <PageActivity.Provider value={active}>
      <SettingsPage adapterRuntime={[]} generalRequest={generalRequest} onOpenBlockedDomains={() => {}} />
    </PageActivity.Provider>
  );
  window.history.replaceState(null, "", "/?settingsCategory=network");
  const view = render(show(0));
  await screen.findByText("Settings synced");
  fireEvent.change(screen.getByRole("textbox", { name: "DNS 1" }), { target: { value: "1.1.1.1" } });
  const network = screen.getByRole("tab", { name: "Network & DNS", description: "Unsaved changes" });
  expect(network.querySelector(".tab-draft-dot")).toBeTruthy();

  view.rerender(show(0, false));
  view.rerender(show(1));
  await screen.findByText("Unsaved port and DNS changes");
  expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1, name: "Settings" }));
  expect(new URLSearchParams(window.location.search).get("settingsCategory")).toBe("general");
  const panel = screen.getByRole("tabpanel", { name: "General" });
  panel.scrollTop = 150;
  view.rerender(show(1));
  expect(panel.scrollTop).toBe(150);
  view.rerender(show(2));
  expect(panel.scrollTop).toBe(0);

  fireEvent.click(screen.getByRole("button", { name: "Review changes" }));
  view.rerender(show(2, false));
  view.rerender(show(2));
  await screen.findByText("Unsaved port and DNS changes");
  const dns = screen.getByRole<HTMLInputElement>("textbox", { name: "DNS 1" });
  expect(dns.value).toBe("1.1.1.1");
  fireEvent.change(dns, { target: { value: initial.dns_server } });
  expect(screen.queryByRole("tab", { description: "Unsaved changes" })).toBeNull();
  expect(mocks.update).not.toHaveBeenCalled();
});

describe("TUN settings", () => {
  it("requires explicit removal and drops an offline exit confirmation if it reconnects", async () => {
    mocks.get.mockResolvedValue({ ...initial, allowed_adapter_ids: ["Ethernet"] });
    const view = render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const remove = screen.getByRole("button", { name: "Remove exit Ethernet" });
    fireEvent.click(remove);
    await screen.findByRole("alertdialog", { description: /Ethernet/ });
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    fireEvent.click(remove);
    await screen.findByRole("alertdialog");
    const connected = {
      id: "Ethernet", name: "Ethernet", description: "", address: "192.0.2.5", prefix_length: 24,
      if_index: 5, dns_servers: [], metric: 1, automatic_metric: true, weight: 1, kind: "ethernet",
      selected: true, operational: true,
    };
    view.rerender(<SettingsPage adapterRuntime={[connected]} onOpenBlockedDomains={() => {}} />);
    await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
    view.rerender(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByRole("button", { name: "Remove exit Ethernet" });
    expect(screen.queryByRole("alertdialog")).toBeNull();
    expect(mocks.allow).not.toHaveBeenCalled();
  });

  it("only retries reading after a committed exit removal and a failed refresh", async () => {
    mocks.get.mockResolvedValueOnce({ ...initial, allowed_adapter_ids: ["old"] })
      .mockRejectedValueOnce(new Error("read interrupted"));
    mocks.allow.mockResolvedValueOnce([]);
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    fireEvent.click(screen.getByRole("button", { name: "Remove exit old" }));
    fireEvent.click(await screen.findByRole("button", { name: "Confirm removal" }));
    await waitFor(() => expect(mocks.get).toHaveBeenCalledTimes(3));
    await waitFor(() => expect(screen.queryByText("Offline exits")).toBeNull());
    expect(mocks.allow.mock.calls).toEqual([["old", false]]);
    expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ intent: "warning" }));
  });

  it("defaults global routing to aggregation and auto-saves only the chosen exit", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const control = screen.getByRole("button", { name: /Global default rule$/ });
    expect(control.textContent).toContain("Multi-adapter aggregation (default)");
    expect(screen.getByText(/Traffic that matches no manual rule/).textContent).toContain("next time TUN starts");
    for (const [label, value] of [["Direct", "direct"], ["Reject connections", "reject"], ["Multi-adapter aggregation (default)", "aggregation"]]) {
      fireEvent.click(control);
      fireEvent.click(await screen.findByRole("option", { name: label }));
      await waitFor(() => expect(mocks.update).toHaveBeenLastCalledWith(
        expect.objectContaining({ default_outbound: value }), ["default_outbound"],
      ));
      await waitFor(() => expect((control as HTMLButtonElement).disabled).toBe(false));
    }
  });

  it("keeps the selected proxy across default adapter changes and permits explicit removal", async () => {
    const id = "a".repeat(24);
    mocks.routing.mockResolvedValue({ proxies: [{ id, name: "Office", address: "127.0.0.1", port: 7890, protocol: "socks5" }] });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const proxy = screen.getByRole("button", { name: /Default proxy server$/ }) as HTMLButtonElement;
    const exit = screen.getByRole("button", { name: /Global default rule$/ }) as HTMLButtonElement;
    const choose = async (control: HTMLButtonElement, name: string, value: string) => {
      await waitFor(() => expect(control.disabled).toBe(false));
      fireEvent.click(control);
      if (control === exit) {
        expect((await screen.findByRole("option", { name: "Reject connections" })).getAttribute("aria-disabled")).toBe("true");
      }
      fireEvent.click(await screen.findByRole("option", { name }));
      await waitFor(() => expect(mocks.update).toHaveBeenLastCalledWith(
        expect.objectContaining({ default_outbound: value }), ["default_outbound"],
      ));
    };
    await choose(proxy, "Office", `proxy_${id}_aggregation`);
    await choose(exit, "System interface", `proxy_${id}_direct`);
    expect(proxy.textContent).toContain("Office");
    await choose(proxy, "No proxy", "direct");
    expect(exit.textContent).toContain("Direct");
  });

  it("keeps unavailable cloud exits out of the default options", async () => {
    mocks.get.mockResolvedValue({ ...initial, default_outbound: "remote_ab" });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const control = screen.getByRole("button", { name: /Global default rule$/ });
    expect(control.textContent).toContain("Cloud exit unavailable");
    expect(control.textContent).not.toContain("remote_ab");
    fireEvent.click(control);
    expect(screen.getAllByRole("option")).toHaveLength(3);
    expect(screen.getByText(/saved cloud exit is unavailable/)).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it("can refresh failed cloud exits without changing the saved default or losing focus", async () => {
    mocks.get.mockResolvedValue({ ...initial, default_outbound: "remote_ab" });
    mocks.routing.mockRejectedValueOnce(new Error("offline"))
      .mockResolvedValueOnce({ outbounds: [{ id: "remote_ab", target: "dual", label: "East" }] });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    await screen.findByText(/Could not load cloud exits/);
    expect(screen.queryByText(/saved cloud exit is unavailable/)).toBeNull();
    const refresh = screen.getByRole("button", { name: "Refresh exit list" });
    refresh.focus();
    fireEvent.click(refresh);
    await screen.findByText(/Cloud exits keep local DNS/);
    expect(screen.getByRole("button", { name: /Global default rule$/ }).textContent).toContain("Cloud · East");
    expect(document.activeElement).toBe(refresh);
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it("saves only an eligible dual-stack gateway as the global TUN default", async () => {
    mocks.routing.mockResolvedValue({ outbounds: [
      { id: "remote_ab", target: "dual", label: "East" },
      { id: "remote_old", target: "public", label: "West" },
      { id: "remote_bad!", target: "dual", label: "Invalid" },
    ] });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    await screen.findByText(/Cloud exits keep local DNS/);
    fireEvent.click(screen.getByRole("button", { name: /Global default rule$/ }));
    expect(screen.getAllByRole("option")).toHaveLength(4);
    fireEvent.click(await screen.findByRole("option", { name: "Cloud · East" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(
      expect.objectContaining({ default_outbound: "remote_ab" }), ["default_outbound"],
    ));
  });

  it("keeps cloud and proxy defaults out of app-list-only routing", async () => {
    mocks.get.mockResolvedValue({ ...initial, local_policy: { only_apps: true } });
    mocks.routing.mockResolvedValue({
      outbounds: [{ id: "remote_ab", target: "dual", label: "East" }],
      proxies: [{ id: "a".repeat(24), name: "Office", address: "127.0.0.1", port: 7890, protocol: "socks5" }],
    });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    await screen.findByText(/Disable app-list-only routing/);
    expect((screen.getByRole("button", { name: /Default proxy server$/ }) as HTMLButtonElement).disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: /Global default rule$/ }));
    expect(screen.queryByRole("option", { name: "Cloud · East" })).toBeNull();
  });

  it("offers active selected adapters and keeps an unavailable saved exit visible", async () => {
    mocks.get.mockResolvedValue({ ...initial, default_outbound: "nic_old" });
    const adapters = [
      { id: "ready", name: "Ethernet", selected: true, operational: true },
      { id: "disabled", name: "Disabled Wi-Fi", selected: false, operational: true },
      { id: "offline", name: "Offline Wi-Fi", selected: true, operational: false },
    ].map(adapter => ({
      description: "", address: "192.0.2.10", prefix_length: 24, if_index: 1,
      dns_servers: [], metric: 1, automatic_metric: true, weight: 1, kind: "ethernet", ...adapter,
    }));
    render(<SettingsPage adapterRuntime={adapters} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const control = screen.getByRole("button", { name: /Global default rule$/ });
    expect(control.textContent).toContain("Unavailable adapter · old");
    expect(screen.getByText(/The saved adapter is disabled or unavailable/)).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.click(control);
    expect(screen.queryByRole("option", { name: /Disabled Wi-Fi|Offline Wi-Fi/ })).toBeNull();
    fireEvent.click(await screen.findByRole("option", { name: "Adapter · Ethernet" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(
      expect.objectContaining({ default_outbound: "nic_ready" }), ["default_outbound"],
    ));
    await waitFor(() => expect(screen.queryByText(/The saved adapter is disabled or unavailable/)).toBeNull());
  });

  it("restores the saved global exit when persistence fails", async () => {
    mocks.get.mockResolvedValue({ ...initial, default_outbound: "direct", force_tun_connectivity_bypass: false, blocked_domain_bypass: false, blocked_domain_expiry: true });
    mocks.update.mockRejectedValue(new Error("disk full"));
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    await openCategory("Advanced Network");
    const control = screen.getByRole("button", { name: /Global default rule$/ });
    fireEvent.click(control);
    fireEvent.click(await screen.findByRole("option", { name: "Reject connections" }));
    await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Save failed", message: "Error: disk full", intent: "error" })));
    await waitFor(() => expect(control.textContent).toContain("Direct"));
  });

  it("shows the global rule in Chinese and loads a persisted choice", async () => {
    mocks.locale = "zh";
    mocks.get.mockResolvedValue({ ...initial, language: "zh", default_outbound: "reject" });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("配置已同步");
    await openCategory("高级网络");
    expect(screen.getByRole("button", { name: /全局默认规则$/ }).textContent).toContain("拒绝连接");
  });

  it("defaults to stable and persists the chosen update channel separately", async () => {
    const view = render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await screen.findByText("Settings synced");
    const channel = screen.getByRole("button", { name: /Update channel$/ });
    expect(channel.textContent).toContain("Stable");
    fireEvent.click(channel);
    fireEvent.click(await screen.findByRole("option", { name: "Preview (Beta / RC)" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(
      expect.objectContaining({ update_channel: "preview" }), ["update_channel"],
    ));
    mocks.get.mockResolvedValue({ ...initial, update_channel: "preview" });
    view.unmount();
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await waitFor(() => expect(screen.getByRole("button", { name: /Update channel$/ }).textContent).toContain("Preview"));
  });
  it("shows a recoverable read failure instead of claiming settings are synced", async () => {
    mocks.get.mockRejectedValueOnce(new Error("Temporarily unavailable"));
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    expect(await screen.findByText("Settings unavailable")).toBeTruthy();
    expect(screen.queryByText("Settings synced")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Retry" }));
    expect(await screen.findByText("Settings synced")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Retry" })).toBeNull();
  });
  it("opens the aggregation hotspot from the toolbox and restores entry focus", async () => {
    render(<ToolsPage />);
    const entry = screen.getByRole("button", { name: "View aggregation hotspot details" });
    fireEvent.click(entry);
    expect(await screen.findByRole("switch", { name: "Aggregation hotspot" })).toBeTruthy();
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1, name: "Aggregation hotspot" }));
    fireEvent.click(screen.getByRole("button", { name: "Back to toolbox" }));
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "View aggregation hotspot details" }));
  });
  it.each([
    ["en", "Diagnostics", ["Link check", "NAT type", "Path MTU", "Speed & download"]],
    ["zh", "网络诊断", ["链路体检", "NAT 类型", "路径 MTU", "测速与下载"]],
  ] as const)("groups all four diagnostic shortcuts and passes their focus targets in %s", async (locale, label, names) => {
    mocks.locale = locale;
    const onDiagnosis = vi.fn();
    render(<ToolsPage onDiagnosis={onDiagnosis} />);
    const group = within(await screen.findByRole("region", {name: label}));
    const buttons = group.getAllByRole("button");
    expect(buttons).toHaveLength(4);
    const ids = ["link", "nat", "mtu", "transfer"];
    names.forEach((name, index) => {
      const button = group.getByRole("button", {name});
      expect(button).toBe(buttons[index]);
      fireEvent.click(group.getByText(name));
      expect(onDiagnosis).toHaveBeenNthCalledWith(index + 1, ids[index], button);
    });
    expect(buttons[3].dataset.tool).toBe("transfer");
    expect(mocks.setSteamCDNEnabled).not.toHaveBeenCalled();
  });
  it("opens tool details separately and restores focus when returning", async () => {
    render(<ToolsPage />);
    const entry = await screen.findByRole("button", { name: "View Steam download optimization details" });
    const page = screen.getByRole("main");
    page.scrollTop = 72;
    expect(screen.queryByRole("button", { name: "Re-evaluate nodes" })).toBeNull();
    expect(screen.queryByText("Global networks")).toBeNull();
    fireEvent.click(entry);
    expect(await screen.findByRole("button", { name: "Re-evaluate nodes" })).toBeTruthy();
    expect(page.scrollTop).toBe(0);
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1, name: "Steam download optimization" }));
    fireEvent.click(screen.getByRole("button", { name: "Back to toolbox" }));
    expect(page.scrollTop).toBe(72);
    expect(screen.queryByRole("button", { name: "Re-evaluate nodes" })).toBeNull();
    expect(document.activeElement).toBe(screen.getByRole("button", { name: "View Steam download optimization details" }));
  });
  it("distinguishes enabled preference from waiting for the engine", async () => {
    mocks.get.mockResolvedValue({ ...initial, steam_cdn_enabled: true });
    render(<ToolsPage />);
    expect(await screen.findByText("Enabled · waiting for engine")).toBeTruthy();
    const toggle = screen.getByRole("switch", { name: "Steam download optimization" });
    fireEvent.click(toggle);
    expect(await screen.findByText("Off")).toBeTruthy();
    expect(screen.queryByRole("button", { name: "Back to toolbox" })).toBeNull();
  });
  it("keeps a single Steam settings retry available in the error notice", async () => {
    let finish!: (value: typeof initial) => void;
    mocks.get.mockRejectedValueOnce(new Error("Service unavailable"))
      .mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    render(<ToolsPage />);
    await screen.findByText("Settings unavailable");
    fireEvent.click(screen.getByRole("button", { name: "View Steam download optimization details" }));
    const alert = screen.getByRole("alert");
    expect(alert.textContent).toContain("Unable to load tool settings");
    expect(alert.textContent).toContain("Service unavailable");
    const retry = within(alert).getByRole("button", { name: "Retry" });
    fireEvent.click(retry);
    expect(retry).toHaveProperty("disabled", true);
    await act(async () => { finish(initial); });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.getByRole("button", { name: "Re-evaluate nodes" })).toBeTruthy();
    expect(mocks.setSteamCDNEnabled).not.toHaveBeenCalled();
  });
  it("toolbox defaults Steam CDN off and uses the runtime-aware toggle", async () => {
    render(<ToolsPage />);
    const toggle = await screen.findByRole("switch", { name: "Steam download optimization" });
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
    expect((toggle as HTMLInputElement).checked).toBe(false);
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.setSteamCDNEnabled).toHaveBeenCalledWith(true));
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.setSteamCDNEnabled).toHaveBeenCalledWith(false));
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it("restores the saved toolbox preference when a toggle fails", async () => {
    mocks.get.mockResolvedValue({ ...initial, steam_cdn_enabled: true });
    mocks.setSteamCDNEnabled.mockRejectedValueOnce(new Error("Core unavailable"));
    render(<ToolsPage />);
    const toggle = await screen.findByRole("switch", { name: "Steam download optimization" });
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ intent: "error" })));
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
    expect((toggle as HTMLInputElement).checked).toBe(true);
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it("defaults to hiding virtual adapters and persists turning it off", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    const toggle = await screen.findByRole("switch", { name: "Hide virtual adapters on Home" });
    await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
    expect((toggle as HTMLInputElement).checked).toBe(true);
    fireEvent.click(toggle);
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ hide_virtual_adapters: false }), ["hide_virtual_adapters"]));
  });
  it.each([
    ["Mixed (hybrid)", "mixed"],
    ["gVisor (userspace)", "gvisor"],
  ])("persists %s and explains that it applies on the next start", async (label, stack) => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Advanced Network");
    const dropdown = await screen.findByRole("button", { name: /TUN stack$/ });
    await waitFor(() => expect(dropdown.hasAttribute("disabled")).toBe(false));
    expect(dropdown.textContent).toContain("System (default)");
    fireEvent.click(dropdown);
    fireEvent.click(await screen.findByRole("option", { name: label }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({
      tun_stack: stack, dns_policy: "auto", strict_route: true,
    }), ["tun_stack"]));
    await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({
      message: "TUN stack saved; applies the next time TUN starts",
    })));
    expect(screen.getByText(/%ProgramData%\\HypoMuxCoreRuntime/)).toBeTruthy();
  });

  it("shows the saved stack and Chinese labels", async () => {
    mocks.locale = "zh";
    mocks.get.mockResolvedValue({ ...initial, language: "zh", tun_stack: "gvisor" });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("高级网络");
    await waitFor(() => expect(screen.getByRole("button", { name: /TUN 协议栈$/ }).textContent).toContain("gVisor（用户态）"));
    expect(screen.getByText("FakeIP 与规则集缓存")).toBeTruthy();
  });
});


it("keeps a successful WFP check successful when the language changes", async () => {
  mocks.locale = "zh";
  mocks.get.mockResolvedValue({ ...initial, language: "zh" });
  mocks.preflight.mockResolvedValueOnce({ wfp_ready: true });
  const view = () => <SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />;
  const { rerender } = render(view());
  await openCategory("高级网络");
  const check = screen.getByRole("button", { name: "settings_wfp_repair_button" });
  await waitFor(() => expect(check.hasAttribute("disabled")).toBe(false));
  fireEvent.click(check);
  await screen.findByText(/WFP 基础组件可用/);
  mocks.locale = "en";
  rerender(view());
  expect(screen.getByText(/WFP components are available/)).toBeTruthy();
  expect(screen.queryByText(/WFP verification failed/)).toBeNull();
});

it("adds Wi-Fi startup control below auto acceleration and persists opt-in", async () => {
  mocks.get.mockResolvedValue({ ...initial, autostart: true, auto_start_engine: true });
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  const toggle = await screen.findByRole("switch", { name: "Connect Wi-Fi at startup" });
  await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
  expect((toggle as HTMLInputElement).checked).toBe(false);
  fireEvent.click(toggle);
  await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ auto_connect_wifi: true }), ["auto_connect_wifi"]));
});

it("disables Wi-Fi startup control when automatic acceleration is off", async () => {
  mocks.get.mockResolvedValue({ ...initial, autostart: true, auto_start_engine: false, auto_connect_wifi: true });
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  const toggle = await screen.findByRole("switch", { name: "Connect Wi-Fi at startup" });
  await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));
  expect(toggle.hasAttribute("disabled")).toBe(true);
  expect(mocks.update).not.toHaveBeenCalled();
});


describe("manual network drafts", () => {
  it("keeps address-list focus after a removal and saves only the visible draft with Ctrl+S", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    const add = screen.getByRole("button", { name: "Add DoH" });
    fireEvent.click(add);
    const first = screen.getByRole("textbox", { name: "DoH 1" });
    expect(document.activeElement).toBe(first);
    fireEvent.change(first, { target: { value: "https://dns.example.com/dns-query" } });
    fireEvent.click(add);
    fireEvent.click(screen.getByRole("button", { name: "Remove DoH 2" }));
    expect(document.activeElement).toBe(first);
    fireEvent.click(screen.getByRole("button", { name: "Remove DoH 1" }));
    expect(document.activeElement).toBe(add);
    expect(screen.getByText("Settings synced")).toBeTruthy();
    const dns = screen.getByRole("textbox", { name: "DNS 1" });
    fireEvent.change(dns, { target: { value: "1.1.1.1" } });
    fireEvent.change(dns, { target: { value: initial.dns_server } });
    expect(screen.getByText("Settings synced")).toBeTruthy();
    fireEvent.change(screen.getByRole("spinbutton", { name: "HTTP" }), { target: { value: "12345" } });
    const shortcut = { key: "s", ctrlKey: true };
    fireEvent.keyDown(window, { ...shortcut, isComposing: true });
    fireEvent.keyDown(window, { ...shortcut, repeat: true });
    await openCategory("General");
    fireEvent.keyDown(window, shortcut);
    expect(mocks.update).not.toHaveBeenCalled();
    await openCategory("Network & DNS");
    fireEvent.keyDown(window, shortcut);
    await waitFor(() => expect(mocks.update).toHaveBeenCalledTimes(1));
    expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ http_port: 12345 }), ["http_port"]);
    await screen.findByText("Settings synced");
  });

  it.each(["", "0", "65535", "1.5"])("keeps invalid port %s editable and blocks persistence with inline focus", async value => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    const input = screen.getByRole("spinbutton", { name: "SOCKS5" }) as HTMLInputElement;
    fireEvent.change(input, { target: { value } });
    expect(input.value).toBe(value);
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    expect(await screen.findByText("Enter an integer port between 1 and 65534.")).toBeTruthy();
    expect(input.getAttribute("aria-invalid")).toBe("true");
    const error = screen.getByText("Enter an integer port between 1 and 65534.");
    expect(error.id).toBeTruthy();
    expect(input.getAttribute("aria-describedby")?.split(" ")).toContain(error.id);
    await waitFor(() => expect(document.activeElement).toBe(input));
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.change(input, { target: { value: "12345" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ socks_port: 12345 }), ["socks_port"]));
    await screen.findByText("Settings synced");
    expect(screen.queryByText("Enter an integer port between 1 and 65534.")).toBeNull();
  });

  it("focuses duplicate ports and keeps an empty draft out of automatic saves", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    const http = screen.getByRole("spinbutton", { name: "HTTP" });
    fireEvent.change(http, { target: { value: "10800" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    expect(await screen.findByText("HTTP and SOCKS5 ports must be different.")).toBeTruthy();
    await waitFor(() => expect(document.activeElement).toBe(http));
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.change(http, { target: { value: "" } });
    await openCategory("General");
    fireEvent.click(screen.getByRole("switch", { name: "Hide virtual adapters on Home" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ http_port: 10801 }), ["hide_virtual_adapters"]));
    await openCategory("Network & DNS");
    expect((screen.getByRole("spinbutton", { name: "HTTP" }) as HTMLInputElement).value).toBe("");
  });

  it("validates and saves a custom DoT policy with multiple servers", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    fireEvent.click(screen.getByRole("button", { name: /DNS resolution policy$/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Custom DoT only" }));
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    expect(await screen.findByText("Add a DoT URL or change the policy.")).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    await waitFor(() => expect(document.activeElement?.textContent).toContain("Add DoT"));
    fireEvent.click(screen.getByRole("button", { name: "Add DoT" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DoT 1" }), { target: { value: "tls://dns.example.com/query" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    expect(await screen.findByText(/Enter tls:\/\/hostname/)).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    await waitFor(() => expect(document.activeElement?.getAttribute("name")).toBe("dot_server_1"));
    fireEvent.change(screen.getByRole("textbox", { name: "DoT 1" }), { target: { value: "tls://dns.example.com:8853" } });
    fireEvent.click(screen.getByRole("button", { name: "Add DoT" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DoT 2" }), { target: { value: "tls://[2001:db8::53]" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenLastCalledWith(expect.objectContaining({ dns_policy: "dot", dot_servers: ["tls://dns.example.com:8853", "tls://[2001:db8::53]"] }), ["dns_policy", "dot_servers"]));
    await screen.findByText("Settings synced");
    fireEvent.click(screen.getByRole("button", { name: "Remove DoT 1" }));
    expect((screen.getByRole("textbox", { name: "DoT 1" }) as HTMLInputElement).value).toBe("tls://[2001:db8::53]");
  });

  it("saves server priority through the arrow buttons, drag ordering and DNS policy controls", async () => {
    mocks.get.mockResolvedValue({
      ...initial, dns_servers: [initial.dns_server, "1.1.1.1"],
      doh_servers: ["https://one.example/query", "https://two.example/query"],
      dot_servers: ["tls://one.example", "tls://two.example"],
    });
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    expect(screen.getByRole("switch", { name: "Prefer custom DNS" }).getAttribute("aria-checked")).not.toBe("true");
    expect(screen.getByRole("button", { name: "Move DNS 1 up" }).hasAttribute("disabled")).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Move DNS 2 up" }));
    expect(screen.getByRole<HTMLInputElement>("textbox", { name: "DNS 1" }).value).toBe("1.1.1.1");
    fireEvent.click(screen.getByRole("button", { name: "Move DoT 1 down" }));
    const handle = screen.getByRole("textbox", { name: "DoH 1" }).closest(".settings-address-entry")!.querySelector(".dns-grip")!;
    const drop = screen.getByRole("textbox", { name: "DoH 2" });
    const dataTransfer = { setData: vi.fn(), types: ["application/x-hypomux-dns-index"] };
    fireEvent.dragStart(handle, { dataTransfer });
    fireEvent.dragOver(drop, { dataTransfer });
    fireEvent.drop(drop, { dataTransfer });
    expect(screen.getByRole<HTMLInputElement>("textbox", { name: "DoH 1" }).value).toBe("https://two.example/query");
    fireEvent.click(screen.getByRole("button", { name: /Encrypted DNS query mode$/ }));
    fireEvent.click(await screen.findByRole("option", { name: "In order" }));
    fireEvent.click(screen.getByRole("switch", { name: "Prefer custom DNS" }));
    expect(mocks.update).not.toHaveBeenCalled();
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({
      dns_server: "1.1.1.1", dns_servers: ["1.1.1.1", initial.dns_server],
      doh_servers: ["https://two.example/query", "https://one.example/query"],
      dot_servers: ["tls://two.example", "tls://one.example"],
      dns_custom_first: true, dns_sequential: true,
    }), expect.arrayContaining(["dns_server", "dns_servers", "dot_servers", "doh_servers", "dns_custom_first", "dns_sequential"])));
  });

  it("returns to clean defaults when priority changes are undone on a legacy profile", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    const prefer = screen.getByRole("switch", { name: "Prefer custom DNS" });
    fireEvent.click(prefer);
    await screen.findByText("Unsaved port and DNS changes");
    fireEvent.click(prefer);
    await screen.findByText("Settings synced");
    expect(mocks.update).not.toHaveBeenCalled();
  });

  it("adds multiple DNS and DoH servers, removes entries, and saves the complete list", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    fireEvent.click(screen.getByRole("button", { name: "Add DNS" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DNS 2" }), { target: { value: "1.1.1.1" } });
    fireEvent.click(screen.getByRole("button", { name: "Add DoH" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DoH 1" }), { target: { value: "https://dns.example.com:8443/query?key=hello" } });
    fireEvent.click(screen.getByRole("button", { name: "Add DoH" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DoH 2" }), { target: { value: "https://dns.google/dns-query" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenLastCalledWith(expect.objectContaining({ dns_servers: ["223.5.5.5", "1.1.1.1"], doh_servers: ["https://dns.example.com:8443/query?key=hello", "https://dns.google/dns-query"] }), ["dns_server", "dns_servers", "doh_servers"]));
    await screen.findByText("Settings synced");
    fireEvent.click(screen.getByRole("button", { name: "Remove DoH 1" }));
    expect((screen.getByRole("textbox", { name: "DoH 1" }) as HTMLInputElement).value).toBe("https://dns.google/dns-query");
    fireEvent.click(screen.getByRole("button", { name: "Remove DNS 2" }));
    expect(screen.getByRole("button", { name: "Remove DNS 1" }).hasAttribute("disabled")).toBe(true);
  });

  it("shows errors beside invalid addresses and prevents saving until corrected", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    fireEvent.click(screen.getByRole("button", { name: "Add DoH" }));
    fireEvent.change(screen.getByRole("textbox", { name: "DoH 1" }), { target: { value: "http://dns.example.com/query" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    expect(await screen.findByText(/Enter a full HTTPS URL/)).toBeTruthy();
    expect(mocks.update).not.toHaveBeenCalled();
    await waitFor(() => expect(document.activeElement?.getAttribute("name")).toBe("doh_server_1"));
    fireEvent.change(screen.getByRole("textbox", { name: "DoH 1" }), { target: { value: "https://dns.example.com/query" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledTimes(1));
  });
  it("does not include unfinished ports or DNS in an unrelated automatic save", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    fireEvent.change(screen.getByRole("spinbutton", { name: "HTTP" }), { target: { value: "12345" } });
    fireEvent.change(screen.getByRole("textbox", { name: "DNS 1" }), { target: { value: "1.1.1.1" } });
    expect(screen.getByText("Unsaved port and DNS changes")).toBeTruthy();
    await openCategory("General");
    fireEvent.click(screen.getByRole("switch", { name: "Hide virtual adapters on Home" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledWith(expect.objectContaining({ http_port: 10801, dns_server: "223.5.5.5", hide_virtual_adapters: false }), ["hide_virtual_adapters"]));
    await openCategory("Network & DNS");
    const save = screen.getByRole("button", { name: "Save ports and DNS" });
    await waitFor(() => expect(save.hasAttribute("disabled")).toBe(false));
    expect((screen.getByRole("spinbutton", { name: "HTTP" }) as HTMLInputElement).value).toBe("12345");
    fireEvent.click(save);
    await waitFor(() => expect(mocks.update).toHaveBeenLastCalledWith(expect.objectContaining({ http_port: 12345, dns_server: "1.1.1.1", dns_servers: ["1.1.1.1"] }), ["http_port", "dns_server", "dns_servers"]));
    await screen.findByText("Settings synced");
  });
  it("keeps the draft editable and retryable when saving and recovery both fail", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    mocks.update.mockRejectedValueOnce(new Error("offline"));
    mocks.get.mockRejectedValueOnce(new Error("offline"));
    fireEvent.change(screen.getByRole("spinbutton", { name: "HTTP" }), { target: { value: "12345" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.notify).toHaveBeenCalledWith(expect.objectContaining({ title: "Save failed" })));
    await screen.findByText("Unsaved port and DNS changes");
    expect(screen.getByRole("button", { name: "Save ports and DNS" }).hasAttribute("disabled")).toBe(false);
    expect((screen.getByRole("spinbutton", { name: "HTTP" }) as HTMLInputElement).value).toBe("12345");
  });
  it("preserves edits typed while an earlier manual save is in flight", async () => {
    render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
    await screen.findByText("Settings synced");
    let finish!: (value: unknown) => void;
    mocks.update.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    const input = screen.getByRole("spinbutton", { name: "HTTP" });
    fireEvent.change(input, { target: { value: "12345" } });
    fireEvent.click(screen.getByRole("button", { name: "Save ports and DNS" }));
    await waitFor(() => expect(mocks.update).toHaveBeenCalledTimes(1));
    fireEvent.change(input, { target: { value: "23456" } });
    finish({ ...initial, http_port: 12345 });
    await screen.findByText("Unsaved port and DNS changes");
    expect((input as HTMLInputElement).value).toBe("23456");
  });
});

it("preserves a rule saved after loading the settings page", async () => {
  let persisted: any = { ...initial, routing_rules: [] };
  mocks.get.mockImplementation(async () => persisted);
  mocks.update.mockImplementation(async (next, fields: string[]) => {
    persisted = { ...persisted, ...Object.fromEntries(fields.map(field => [field, next[field]])) };
    return persisted;
  });
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
  await screen.findByText("Settings synced");
  const rule = { match_type: "process", value: "cs2.exe", outbound: "direct", priority: 1 };
  persisted = { ...persisted, routing_rules: [rule] };
  // The save must be safe even before the next AI notification arrives.
  fireEvent.click(screen.getByRole("switch", { name: "Hide virtual adapters on Home" }));
  await waitFor(() => expect(mocks.update).toHaveBeenCalledOnce());
  expect(mocks.update.mock.calls[0][1]).toEqual(["hide_virtual_adapters"]);
  expect(persisted.routing_rules).toEqual([rule]);
  await screen.findByText("Settings synced");
  expect(screen.getByRole("button", { name: /settings_close_behavior$/ }).textContent).toBe("settings_close_to_tray");
  expect(screen.getByRole("switch", { name: "settings_autostart" })).toHaveProperty("checked", false);
});

it("refreshes external changes without discarding the manual network draft", async () => {
  render(<SettingsPage adapterRuntime={[]} onOpenBlockedDomains={() => {}} />);
    await openCategory("Network & DNS");
  await screen.findByText("Settings synced");
  fireEvent.change(screen.getByRole("spinbutton", { name: "HTTP" }), { target: { value: "12345" } });
  mocks.get.mockResolvedValue({ ...initial, hide_virtual_adapters: false });
  act(() => { window.dispatchEvent(new CustomEvent("hypomux:config-changed")); });
  await openCategory("General");
  await waitFor(() => expect((screen.getByRole("switch", { name: "Hide virtual adapters on Home" }) as HTMLInputElement).checked).toBe(false));
  await openCategory("Network & DNS");
  expect((screen.getByRole("spinbutton", { name: "HTTP" }) as HTMLInputElement).value).toBe("12345");
  expect(screen.getByText("Unsaved port and DNS changes")).toBeTruthy();
});

it("refreshes Steam preferences when returning from another page and while already visible", async () => {
  const show = (active: boolean) => <PageActivity.Provider value={active}><ToolsPage /></PageActivity.Provider>;
  const view = render(show(true));
  const toggle = await screen.findByRole("switch", { name: "Steam download optimization" });
  await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
  view.rerender(show(false));
  mocks.get.mockResolvedValue({ ...initial, steam_cdn_enabled: true });
  view.rerender(show(true));
  await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));
  mocks.get.mockResolvedValue({ ...initial, steam_cdn_enabled: false });
  act(() => { window.dispatchEvent(new CustomEvent("hypomux:config-changed")); });
  await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(false));
});

it("ignores an old Steam preference response after a newer external change", async () => {
  render(<ToolsPage />);
  const toggle = await screen.findByRole("switch", { name: "Steam download optimization" });
  await waitFor(() => expect(toggle.hasAttribute("disabled")).toBe(false));
  let finish!: (value: unknown) => void;
  mocks.get.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  act(() => { window.dispatchEvent(new CustomEvent("hypomux:config-changed")); });
  await waitFor(() => expect(finish).toBeTypeOf("function"));
  mocks.get.mockResolvedValue({ ...initial, steam_cdn_enabled: true });
  act(() => { window.dispatchEvent(new CustomEvent("hypomux:config-changed")); });
  await waitFor(() => expect((toggle as HTMLInputElement).checked).toBe(true));
  await act(async () => { finish({ ...initial, steam_cdn_enabled: false }); });
  expect((toggle as HTMLInputElement).checked).toBe(true);
});

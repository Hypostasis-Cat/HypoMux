// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { PageActivity } from "../shell/PageActivity";
import { manualOverlaps } from "./ApplicationRouting";
import { LocalPolicyEditor } from "./LocalPolicyEditor";
import { appServices } from "../../platform/services";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({locale: "en"}) }));
vi.mock("../../platform/services", () => ({
  appServices: {
    settings: {
      get: vi.fn(async () => ({local_policy: { apps: [
        {process: "launcher.exe", download_kib: 512},
        {process: "chat.exe"},
      ] }})),
      update: vi.fn(async value => value),
    },
    routing: {snapshot: vi.fn(async () => ({rules: [], outbounds: [], revision: "", restart_required: false}))},
    transfers: {usage: vi.fn(async () => ({}))},
  },
}));

afterEach(() => { cleanup(); vi.clearAllMocks(); });

describe("local application policies", () => {
  it("marks only the tabs with pending edits and clears them on discard", async () => {
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const edits = () => screen.queryAllByRole("tab", {description: "Unsaved changes in this tab"})
      .map(tab => tab.textContent);
    expect(await screen.findByRole("heading", {name: "Scheduling preferences"})).toBeTruthy();
    expect(edits()).toEqual([]);
    fireEvent.click(screen.getByRole("switch", {name: "Game mode"}));
    expect(edits()).toEqual(["Link usage"]);
    fireEvent.click(screen.getByRole("tab", {name: "App limits"}));
    fireEvent.click(screen.getByRole("button", {name: "Add application"}));
    fireEvent.click(screen.getByRole("tab", {name: "Sites"}));
    expect(edits()).toEqual(["Link usage", "App limits"]);
    fireEvent.change(screen.getByLabelText("Hostnames"), {target: {value: "example.org"}});
    expect(edits()).toEqual(["Link usage", "App limits", "Sites"]);
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(edits()).toEqual([]);
  });

  it("recovers usage on return without showing link errors on other tabs or losing edits", async () => {
    vi.mocked(appServices.transfers.usage).mockRejectedValueOnce(new Error("usage unavailable"));
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    await screen.findByText(/usage unavailable/);
    fireEvent.click(await screen.findByRole("switch", {name: "Game mode"}));
    fireEvent.click(screen.getByRole("tab", {name: "Sites"}));
    expect(screen.queryByText(/usage unavailable/)).toBeNull();
    fireEvent.click(screen.getByRole("tab", {name: "Link usage"}));
    await waitFor(() => expect(screen.queryByText(/usage unavailable/)).toBeNull());
    expect(appServices.transfers.usage).toHaveBeenCalledTimes(2);
    expect((screen.getByRole("switch", {name: "Game mode"}) as HTMLInputElement).checked).toBe(true);
    expect(screen.getByText("Unsaved changes")).toBeTruthy();
  });

  it("ignores late usage failures and preserves save errors across successful usage refreshes", async () => {
    let fail!: (reason: Error) => void;
    vi.mocked(appServices.transfers.usage).mockImplementationOnce(() => new Promise((_, reject) => { fail = reject; }));
    vi.mocked(appServices.settings.update).mockRejectedValueOnce(new Error("save failed"));
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    fireEvent.click(await screen.findByRole("switch", {name: "Game mode"}));
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    await screen.findByText(/save failed/);
    fireEvent.click(screen.getByRole("tab", {name: "Sites"}));
    fireEvent.click(screen.getByRole("tab", {name: "Link usage"}));
    await act(async () => fail(new Error("stale response")));
    expect(screen.queryByText(/stale response/)).toBeNull();
    expect(screen.getByText(/save failed/)).toBeTruthy();
    expect(appServices.transfers.usage).toHaveBeenCalledTimes(2);
  });

  it("re-enables reload when the last policy change is reversed", async () => {
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const toggle = await screen.findByRole("switch", {name: "Game mode"});
    const reload = screen.getByRole("button", {name: "Reload"}) as HTMLButtonElement;
    fireEvent.click(toggle);
    expect(reload.disabled).toBe(true);
    fireEvent.click(toggle);
    expect(reload.disabled).toBe(false);
    expect((screen.getByRole("button", {name: "Save changes"}) as HTMLButtonElement).disabled).toBe(true);
    expect(screen.queryByText("Unsaved changes")).toBeNull();
  });

  it("recognizes restored quotas even if the last edited link was first in the saved list", async () => {
    const settings = await appServices.settings.get();
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...settings, local_policy: {
      links: [{id: "cell", role: "busy"}, {id: "lan", role: "always", daily_mib: 200}],
    }});
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const input = (await screen.findAllByLabelText("Daily"))[0];
    for (const value of ["5", ""]) {
      fireEvent.focus(input);
      fireEvent.input(input, {target: {value}});
      fireEvent.blur(input);
      expect(!!screen.queryByText("Unsaved changes")).toBe(!!value);
    }
    expect(appServices.settings.update).not.toHaveBeenCalled();
  });

  it("counts distinct hostnames and flags the site limit across tabs", async () => {
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    fireEvent.click(await screen.findByRole("tab", { name: "Sites" }));
    const field = await screen.findByLabelText("Hostnames");
    fireEvent.change(field, {target: {value: "docs.example, DOCS.example\nexample.org"}});
    expect(screen.getByText("2 / 128")).toBeTruthy();
    const save = screen.getByRole("button", {name: "Save changes"}) as HTMLButtonElement;
    expect(save.disabled).toBe(false);
    fireEvent.change(field, {target: {value: Array.from({length: 129}, (_, i) => i + ".example").join("\n")}});
    expect(field.getAttribute("aria-invalid")).toBe("true");
    fireEvent.click(screen.getByRole("tab", { name: "Link usage" }));
    expect(save.disabled).toBe(true);
    expect(screen.getByText(/128 hostnames/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(screen.queryByText(/128 hostnames/)).toBeNull();
  });

  it("caps the meter but shows actual usage for a link over its daily quota", async () => {
    const settings = await appServices.settings.get();
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...settings, local_policy: {
      links: [{id: "cell", role: "always", daily_mib: 10}],
    }});
    vi.mocked(appServices.transfers.usage).mockResolvedValueOnce({
      cell: {day_bytes: 12 * 1048576, month_bytes: 24 * 1048576},
    });
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const meter = await screen.findByRole("meter", {name: "Today"});
    expect(meter.getAttribute("aria-valuenow")).toBe("10");
    expect(screen.getByText("12.0")).toBeTruthy();
    expect(screen.getByText("Limit reached")).toBeTruthy();
    expect(screen.queryByRole("meter", {name: "This month"})).toBeNull();
  });

  it("keeps the probe notice in place and shows extra guidance separately from the switch", async () => {
    const settings = await appServices.settings.get();
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...settings, local_policy: {only_apps: true}});
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const toggle = await screen.findByRole("switch", {name: "Game mode"});
    const row = screen.getByRole("group", {name: "Game mode"});
    const copy = row.textContent;
    expect(copy).toContain("ICMP probes");
    fireEvent.click(toggle);
    expect(row.textContent).toBe(copy);
    fireEvent.click(toggle);
    expect(row.textContent).toBe(copy);
    fireEvent.click(screen.getByRole("button", {name: "About game mode"}));
    const help = await screen.findByRole("dialog");
    expect(help.textContent).toContain("53 and 443");
    expect(help.textContent).toContain("app list");
    expect(row.contains(help)).toBe(false);
  });

  it("keeps game mode opt-in and saves it alongside app rules", async () => {
    const { rerender } = render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const toggle = await screen.findByRole("switch", {name: "Game mode"}) as HTMLInputElement;
    expect(toggle.checked).toBe(false);
    fireEvent.click(toggle);
    expect(screen.getByText(/ICMP probes/)).toBeTruthy();
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(toggle.checked).toBe(false);
    fireEvent.click(toggle);
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    await screen.findByText("Saved for the next aggregation session.");
    expect(appServices.settings.update).toHaveBeenCalledWith({
      local_policy: expect.objectContaining({game_mode: true, apps: expect.arrayContaining([expect.objectContaining({process: "chat.exe"})])}),
    }, ["local_policy"]);
    rerender(<LocalPolicyEditor adapters={[]} live liveTun preview={false} />);
    expect(toggle.checked).toBe(true);
    expect(toggle.disabled).toBe(true);
  });

  it("focuses a newly added executable after a removal, but does not refocus it on tab changes", async () => {
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const tab = await screen.findByRole("tab", {name: "App limits"});
    fireEvent.click(tab);
    await screen.findByDisplayValue("launcher.exe");
    fireEvent.click(screen.getAllByRole("button", {name: "Remove application"})[1]);
    fireEvent.click(screen.getByRole("button", {name: "Add application"}));
    expect(document.activeElement).toBe(screen.getAllByPlaceholderText("steam.exe")[1]);
    fireEvent.click(screen.getByRole("button", {name: "Add application"}));
    expect(document.activeElement).toBe(screen.getAllByPlaceholderText("steam.exe")[2]);
    fireEvent.click(screen.getByRole("tab", {name: "Sites"}));
    fireEvent.click(tab);
    expect(document.activeElement).not.toBe(screen.getAllByPlaceholderText("steam.exe")[2]);
  });

  async function openApps(liveTun: boolean) {
    render(<LocalPolicyEditor adapters={[]} live liveTun={liveTun} preview={false} />);
    fireEvent.click(await screen.findByRole("tab", {name: "App limits"}));
    await screen.findByDisplayValue("launcher.exe");
  }

  it("compares enabled rules with case-insensitive process names and domain boundaries", () => {
    const hits = manualOverlaps([{process: "Launcher.exe", domain: "cdn.download.example"}], {
      outbounds: [], revision: "", restart_required: false,
      rules: [
        {match_type: "process", value: "LAUNCHER.EXE", outbound: "direct"},
        {match_type: "domain", value: "download.example", outbound: "aggregation"},
        {match_type: "domain", value: "load.example", outbound: "reject"},
        {match_type: "process", value: "Launcher.exe", outbound: "reject", disabled: true},
        {match_type: "ip", value: "127.0.0.0/8", outbound: "reject"},
      ],
    });
    expect(hits.map(hit => hit.outbound)).toEqual(["direct", "aggregation"]);
  });

  it("shows matching hand-written routes without modifying them", async () => {
    vi.mocked(appServices.routing.snapshot).mockResolvedValueOnce({
      rules: [{match_type: "process", value: "LAUNCHER.EXE", outbound: "nic_wifi"}],
      outbounds: [{id: "nic_wifi", label: "Wi-Fi"}], revision: "", restart_required: false,
    });
    await openApps(true);
    expect(await screen.findByText("launcher.exe → Wi-Fi")).toBeTruthy();
    expect(appServices.settings.update).not.toHaveBeenCalled();
  });

  it("keeps a rejecting default in force and allows editing limits", async () => {
    const current = await appServices.settings.get();
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    await screen.findByRole("switch", {name: "Reuse recent throughput"});
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...current, default_outbound: "reject"});
    fireEvent.click(screen.getByRole("tab", {name: "App limits"}));
    expect(await screen.findByText(/Default route is Reject/)).toBeTruthy();
    expect((screen.getByRole("switch", {name: "Only aggregate these apps"}) as HTMLInputElement).disabled).toBe(true);
    expect((screen.getAllByLabelText("Down")[0] as HTMLInputElement).disabled).toBe(false);
  });

  it("saves an optional link estimate without setting a quota", async () => {
    const link = {id: "nic-A", selected: true, name: "LAN", address: "192.0.2.1"} as import("../../platform/services").AdapterView;
    render(<LocalPolicyEditor adapters={[link]} live={false} liveTun={false} preview={false} />);
    const field = await screen.findByLabelText("Downlink (Mbps)") as HTMLInputElement;
    expect(field.value).toBe("");
    const startup = screen.getByRole("switch", {name: "First download"}) as HTMLInputElement;
    expect(startup.checked).toBe(true);
    fireEvent.click(startup);
    expect(field.disabled).toBe(true);
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(field.disabled).toBe(false);
    fireEvent.focus(field);
    fireEvent.input(field, {target: {value: "250"}});
    fireEvent.blur(field);
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    expect(await screen.findByText("Saved for the next aggregation session.")).toBeTruthy();
    expect(appServices.settings.update).toHaveBeenCalledWith({
      local_policy: expect.objectContaining({links: [{id: "nic-A", role: "always", reference_mbps: 250}]}),
    }, ["local_policy"]);
  });

  it("keeps the primary estimate available for on-demand links without startup sampling", async () => {
    const current = await appServices.settings.get();
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...current, local_policy: {
      disable_startup: true, links: [{id: "cell", role: "busy"}],
    }});
    const adapters = ["primary", "cell"].map(id => ({id, name: id, selected: true, address: "192.0.2.1"} as import("../../platform/services").AdapterView));
    render(<LocalPolicyEditor adapters={adapters} live={false} liveTun={false} preview={false} />);
    const [primary, helper] = await screen.findAllByLabelText("Downlink (Mbps)") as HTMLInputElement[];
    expect(primary.disabled).toBe(false);
    expect(helper.disabled).toBe(true);
    expect(screen.getByText(/leave it blank to use recent traffic/)).toBeTruthy();
    fireEvent.focus(primary);
    fireEvent.input(primary, {target: {value: "200"}});
    fireEvent.blur(primary);
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    expect(await screen.findByText("Saved for the next aggregation session.")).toBeTruthy();
    expect(appServices.settings.update).toHaveBeenCalledWith({local_policy: expect.objectContaining({
      disable_startup: true, links: [{id: "cell", role: "busy"}, {id: "primary", role: "always", reference_mbps: 200}],
    })}, ["local_policy"]);
  });

  it("persists recent throughput only when opted in", async () => {
    render(<LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview={false} />);
    const reuse = await screen.findByRole("switch", {name: "Reuse recent throughput"}) as HTMLInputElement;
    expect(reuse.checked).toBe(false);
    fireEvent.click(reuse);
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    expect(await screen.findByText("Saved for the next aggregation session.")).toBeTruthy();
    expect(appServices.settings.update).toHaveBeenCalledWith({
      local_policy: expect.objectContaining({reuse_recent: true}),
    }, ["local_policy"]);
  });

  it("locks a reordered draft when TUN starts and restores the correct limits on discard", async () => {
    const editor = (live: boolean) => <LocalPolicyEditor adapters={[]} live={live} liveTun={live} preview={false} />;
    const view = render(editor(false));
    fireEvent.click(await screen.findByRole("tab", {name: "App limits"}));
    await screen.findByDisplayValue("launcher.exe");
    fireEvent.click(screen.getAllByRole("button", {name: "Remove application"})[0]);
    view.rerender(editor(true));
    expect(screen.getByDisplayValue("chat.exe")).toBeTruthy();
    expect(screen.getByLabelText("Down").matches(":disabled")).toBe(true);
    expect(screen.getByRole("button", {name: "Save changes"}).matches(":disabled")).toBe(true);
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(screen.getAllByLabelText("Down").map(field => field.matches(":disabled"))).toEqual([false, true]);
    expect(appServices.settings.update).not.toHaveBeenCalled();
  });

  it("edits active limits without changing the live process map", async () => {
    await openApps(true);
    const [first, second] = screen.getAllByLabelText("Down") as HTMLInputElement[];
    expect(first.disabled).toBe(false);
    expect(second.disabled).toBe(true);
    expect((screen.getByDisplayValue("launcher.exe") as HTMLInputElement).disabled).toBe(true);
    fireEvent.focus(first);
    fireEvent.input(first, {target: {value: "256"}});
    fireEvent.blur(first);
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    expect(await screen.findByText("Application limits updated.")).toBeTruthy();
    expect(appServices.settings.update).toHaveBeenCalledWith({
      local_policy: {sticky: [], apps: [
        {process: "launcher.exe", download_kib: 256},
        {process: "chat.exe"},
      ]},
    }, ["local_policy"]);
  });

  it("keeps the saved hostname spelling and link order in a live rate update", async () => {
    const settings = await appServices.settings.get();
    const links = [{id: "lan", role: "always", daily_mib: 100}, {id: "cell", role: "busy"}] as const;
    const policy = {...settings.local_policy, sticky: ["CDN.Example.com"], links: [...links]};
    vi.mocked(appServices.settings.get).mockResolvedValueOnce({...settings, local_policy: policy});
    const lan = {id: "lan", selected: true, name: "LAN", address: "192.0.2.1"} as import("../../platform/services").AdapterView;
    const editor = (live: boolean) => <LocalPolicyEditor adapters={[lan]} live={live} liveTun={live} preview={false} />;
    const view = render(editor(false));
    const edit = (field: HTMLElement, value: string) => {
      fireEvent.focus(field);
      fireEvent.input(field, {target: {value}});
      fireEvent.blur(field);
    };
    const daily = (await screen.findAllByLabelText("Daily"))[0];
    edit(daily, "");
    fireEvent.click(screen.getByRole("tab", {name: "App limits"}));
    view.rerender(editor(true));
    expect(screen.getAllByLabelText("Down")[0].matches(":disabled")).toBe(true);
    view.rerender(editor(false));
    fireEvent.click(screen.getByRole("tab", {name: "Link usage"}));
    edit(screen.getAllByLabelText("Daily")[0], "100");
    expect(screen.queryByText("Unsaved changes")).toBeNull();
    view.rerender(editor(true));
    fireEvent.click(screen.getByRole("tab", {name: "App limits"}));
    edit(screen.getAllByLabelText("Down")[0], "128");
    fireEvent.click(screen.getByRole("button", {name: "Save changes"}));
    await screen.findByText("Application limits updated.");
    expect(appServices.settings.update).toHaveBeenCalledWith({
      local_policy: {...policy, apps: [{process: "launcher.exe", download_kib: 128}, {process: "chat.exe"}]},
    }, ["local_policy"]);
  });

  it("retains an unsaved draft between workspaces and respects reset", async () => {
    const editor = (active: boolean) => <PageActivity.Provider value={active}>
      <LocalPolicyEditor adapters={[]} live={false} liveTun={false} preview />
    </PageActivity.Provider>;
    const view = render(editor(true));
    fireEvent.click(await screen.findByRole("tab", {name: "Sites"}));
    const domains = screen.getByLabelText("Hostnames") as HTMLTextAreaElement;
    fireEvent.change(domains, {target: {value: "login.example.com"}});
    view.rerender(editor(false));
    view.rerender(editor(true));
    expect(domains.value).toBe("login.example.com");
    fireEvent.click(screen.getByRole("button", {name: "Discard edits"}));
    expect(domains.value).toBe("");
    expect(appServices.settings.update).not.toHaveBeenCalled();
  });

  it("blocks limit updates for running proxy sessions", async () => {
    await openApps(false);
    expect(screen.getByDisplayValue("512").matches(":disabled")).toBe(true);
    expect((screen.getByRole("button", {name: "Save changes"}) as HTMLButtonElement).disabled).toBe(true);
    expect(appServices.settings.update).not.toHaveBeenCalled();
  });
});

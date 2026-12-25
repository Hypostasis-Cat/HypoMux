// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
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
    transfers: {usage: async () => ({})},
  },
}));

afterEach(() => { cleanup(); vi.clearAllMocks(); });

describe("local application policies", () => {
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

// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { PageActivity } from "../components/shell/PageActivity";
import { GatewayPage } from "./GatewayPage";

const api = vi.hoisted(() => ({ status: vi.fn(), start: vi.fn(), stop: vi.fn(), snapshot: vi.fn(), setup: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: { gateway: { setup: api.setup }, multipath: api, routing: { snapshot: api.snapshot },
  engine: { snapshot: async () => ({ phase: "stopped", mode: "tun" }) } } }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../preview/enabled", () => ({ designPreviewEnabled: () => false }));

const exit = { id: "remote_ab", target: "1.1.1.1:443" };
const snapshot = { revision: "r1", outbounds: [exit], rules: [] };
const button = (name: string | RegExp) => screen.getByRole("button", { name });
const tab = (name: string) => screen.getByRole("tab", { name });
beforeEach(() => {
  vi.resetAllMocks();
  api.setup.mockResolvedValue({ state: "ok", revision: "empty" });
  api.status.mockResolvedValue({ state: "idle", plan_path: "config/multipath/plan.json" });
  api.snapshot.mockResolvedValue(snapshot);
});
afterEach(cleanup);

it("passes the saved exit to Configure routing even when opened from Routing", async () => {
  const onBack = vi.fn(), onOpenRouting = vi.fn();
  api.setup.mockResolvedValue({ state: "ok", revision: "r1", exit_id: exit.id, adapters: [],
    profile: { version: 1, endpoint: "8.8.8.8:7443", target: exit.target } });
  render(<GatewayPage onBack={onBack} onOpenRouting={onOpenRouting} />);
  const configure = await screen.findByRole("button", { name: "Configure routing" });
  fireEvent.click(configure);
  expect(onOpenRouting).toHaveBeenCalledWith(configure, exit);
  expect(onBack).not.toHaveBeenCalled();
  fireEvent.click(button("Back to routing"));
  expect(onBack).toHaveBeenCalledOnce();
});

it("lists only eligible exits, counts enabled matching rules and identifies changed targets", async () => {
  const rule = { match_type: "domain", value: "a.example", outbound: exit.id, remote_target: exit.target };
  api.snapshot.mockResolvedValue({
    outbounds: [exit, { id: "remote_empty" }, { id: "remote_invalid", target: "127.0.0.1:443" }, { id: "direct" }],
    rules: [rule, { ...rule, match_type: "ip", value: "1.1.1.1/32" }, { ...rule, disabled: true },
      { ...rule, remote_target: "1.1.1.1:8443" }, { ...rule, outbound: "direct" }],
  });
  const onOpenRouting = vi.fn();
  render(<GatewayPage onOpenRouting={onOpenRouting} />);
  fireEvent.click(button("Advanced tools"));
  const row = (await screen.findByText(exit.id)).closest("li")!;
  expect(screen.getAllByRole("listitem")).toHaveLength(1);
  expect(within(row).getByText("TCP " + exit.target)).toBeTruthy();
  expect(within(row).getByText("2")).toBeTruthy();
  expect(screen.getByText(/1 enabled rule has a changed or unavailable target/)).toBeTruthy();
  const routing = button("Routing");
  fireEvent.click(routing);
  expect(onOpenRouting).toHaveBeenCalledWith(routing);
  expect(api.start).not.toHaveBeenCalled();
});

it("prefills only the proxy draft on explicit selection without starting it or silently changing the target", async () => {
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  const select = await screen.findByRole("button", { name: /Use remote_ab/ });
  fireEvent.click(select);
  expect(tab("Temporary proxy").getAttribute("aria-selected")).toBe("true");
  expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("value", exit.id);
  expect(screen.getByLabelText("Fixed target")).toHaveProperty("value", exit.target);
  expect(button("Start proxy")).toHaveProperty("disabled", false);
  api.snapshot.mockResolvedValue({ ...snapshot, outbounds: [{ ...exit, target: "8.8.8.8:443" }] });
  fireEvent.click(tab("Overview"));
  await screen.findByText("TCP 8.8.8.8:443");
  fireEvent.click(tab("Temporary proxy"));
  expect(screen.getByLabelText("Fixed target")).toHaveProperty("value", exit.target);
  expect(api.start).not.toHaveBeenCalled();
});

it("keeps manual controls usable when the catalog fails and allows refreshing an empty catalog", async () => {
  api.snapshot.mockRejectedValueOnce(new Error("internal failure")).mockResolvedValueOnce({ outbounds: null, rules: null });
  render(<GatewayPage />);
  fireEvent.click(button("Advanced tools"));
  await screen.findByText(/Could not load exits/);
  expect(screen.queryByText(/internal failure/)).toBeNull();
  fireEvent.click(button("Configure proxy"));
  expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("disabled", false);
  fireEvent.click(tab("Overview"));
  await screen.findByText("No eligible exits");
  fireEvent.click(button("Refresh exits"));
  await screen.findByText(exit.id);
  expect(api.start).not.toHaveBeenCalled();
});

it("opens the overview on each routing shortcut while preserving the form and focus destination", async () => {
  const onBack = vi.fn();
  const page = (active: boolean, fromRouting = false) => <PageActivity.Provider value={active}>
    <GatewayPage onBack={fromRouting ? onBack : undefined} />
  </PageActivity.Provider>;
  const view = render(page(true));
  fireEvent.click(button("Advanced tools"));
  await screen.findByText(exit.id);
  fireEvent.click(tab("Temporary proxy"));
  fireEvent.change(screen.getByLabelText("Paired exit ID"), { target: { value: "remote_draft" } });
  for (let i = 0; i < 2; i++) {
    view.rerender(page(false));
    view.rerender(page(true, true));
    await screen.findByText(exit.id);
    expect(document.activeElement).toBe(screen.getByRole("heading", { level: 1, name: "Cloud Gateway" }));
    expect(tab("Overview").getAttribute("aria-selected")).toBe("true");
    fireEvent.click(tab("Temporary proxy"));
    expect(screen.getByLabelText("Paired exit ID")).toHaveProperty("value", "remote_draft");
    fireEvent.click(button("Back to routing"));
  }
  expect(onBack).toHaveBeenCalledTimes(2);
  expect(api.start).not.toHaveBeenCalled();
  expect(api.stop).not.toHaveBeenCalled();
});

it("ignores an older catalog arriving after the page reopens", async () => {
  let resolve!: (value: typeof snapshot) => void;
  api.snapshot.mockReturnValueOnce(new Promise(done => { resolve = done; }))
    .mockResolvedValueOnce({ ...snapshot, outbounds: [] });
  const page = (active: boolean) => <PageActivity.Provider value={active}><GatewayPage /></PageActivity.Provider>;
  const view = render(page(false));
  fireEvent.click(button("Advanced tools"));
  expect(api.snapshot).not.toHaveBeenCalled();
  view.rerender(page(true));
  await waitFor(() => expect(api.snapshot).toHaveBeenCalledOnce());
  view.rerender(page(false));
  view.rerender(page(true));
  await screen.findByText("No eligible exits");
  await act(async () => resolve(snapshot));
  expect(screen.queryByText(exit.id)).toBeNull();
});

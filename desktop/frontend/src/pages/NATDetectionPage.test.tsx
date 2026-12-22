// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { AdapterView, NATDetectionResult } from "../platform/services";
import { PageActivity } from "../components/shell/PageActivity";
import { NATDetectionPage } from "./NATDetectionPage";

const diagnostics = vi.hoisted(() => ({
  natLatest: vi.fn(), natServers: vi.fn(), cancelNAT: vi.fn(), runNAT: vi.fn(),
  addNATServer: vi.fn(), selectNATServer: vi.fn(), removeNATServer: vi.fn(), resetNATServers: vi.fn(),
}));
vi.mock("../platform/services", () => ({ appServices: { diagnostics } }));

const adapter: AdapterView = {
  id: "ethernet",
  name: "Ethernet",
  description: "Test adapter",
  address: "192.0.2.10",
  prefix_length: 24,
  if_index: 7,
  gateway: "192.0.2.1",
  dns_servers: ["192.0.2.1"],
  metric: 25,
  automatic_metric: true,
  selected: true,
  weight: 1,
  kind: "ethernet",
  operational: true,
};

const text = (_: string, en: string) => en;
const notify = vi.fn();
const page = (preview = false, active = true) => (
  <PageActivity.Provider value={active}>
    <NATDetectionPage adapters={[adapter]} enginePhase="stopped" loading={false} preview={preview} text={text} notify={notify} />
  </PageActivity.Provider>
);
beforeEach(() => {
  vi.resetAllMocks();
  diagnostics.natServers.mockResolvedValue({ selected_id: "auto", servers: [{ id: "example", name: "Example", address: "stun.example:3478" }] });
  diagnostics.natLatest.mockResolvedValue({ state: "idle" });
  diagnostics.cancelNAT.mockResolvedValue({ state: "running" });
});
afterEach(() => { cleanup(); vi.useRealTimers(); });

describe("STUN server editor", () => {
  it("ignores composition, clears a cancelled draft and returns focus to Add", async () => {
    render(page());
    const open = () => fireEvent.click(screen.getByRole("button", { name: "Add STUN server" }));
    open();
    const address = screen.getByRole("textbox", { name: "New STUN server address" });
    fireEvent.change(address, { target: { value: "new.example" } });
    fireEvent.keyDown(address, { key: "Enter", isComposing: true });
    fireEvent.keyDown(address, { key: "Enter", repeat: true });
    fireEvent.keyDown(address, { key: "Escape", keyCode: 229 });
    expect(diagnostics.addNATServer).not.toHaveBeenCalled();
    expect(address.isConnected).toBe(true);
    fireEvent.keyDown(address, { key: "Escape" });
    await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "Add STUN server" })));
    open();
    expect(screen.getByRole("textbox", { name: "New STUN server address" })).toHaveProperty("value", "");
  });

  it("keeps a saved server and closes the editor if selecting it fails", async () => {
    const server = { id: "new", name: "Custom", address: "new.example:3478", built_in: false };
    diagnostics.addNATServer.mockResolvedValue({ selected_id: "auto", servers: [server] });
    diagnostics.selectNATServer.mockRejectedValue(new Error("busy"));
    render(page());
    fireEvent.click(screen.getByRole("button", { name: "Add STUN server" }));
    const address = screen.getByRole("textbox", { name: "New STUN server address" });
    fireEvent.change(address, { target: { value: "  new.example  " } });
    fireEvent.keyDown(address, { key: "Enter" });
    await waitFor(() => expect(notify).toHaveBeenCalledWith("Server saved. Select it manually.", expect.any(String), "warning"));
    expect(diagnostics.addNATServer).toHaveBeenCalledWith("", "new.example");
    expect(address.isConnected).toBe(false);
    fireEvent.click(screen.getByRole("button", { name: /Automatic.*STUN server/ }));
    expect(await screen.findByRole("option", { name: /Custom/ })).toBeTruthy();
  });

  it("warns before replacing custom servers and allows cancelling the reset", async () => {
    render(page());
    fireEvent.click(await screen.findByRole("button", { name: /Automatic.*STUN server/ }));
    fireEvent.click(await screen.findByRole("option", { name: "Restore built-in servers" }));
    const dialog = within(await screen.findByRole("alertdialog"));
    expect(dialog.getByText(/remove all custom addresses/)).toBeTruthy();
    fireEvent.click(dialog.getByRole("button", { name: "Cancel" }));
    expect(diagnostics.resetNATServers).not.toHaveBeenCalled();
  });
});

describe("NAT detection aggregation state", () => {
  it("cancels a preview without a delayed success replacing the result", () => {
    vi.useFakeTimers();
    render(page(true));
    fireEvent.click(screen.getByRole("button", { name: "Test again" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    act(() => vi.advanceTimersByTime(1200));
    expect(screen.getByText("Detection cancelled")).toBeTruthy();
    expect(notify).not.toHaveBeenCalled();
    expect(diagnostics.runNAT).not.toHaveBeenCalled();
  });

  it("ignores a late initial read and waits for cancellation without an inconclusive warning", async () => {
    let old!: (result: NATDetectionResult) => void;
    let finish!: (result: NATDetectionResult) => void;
    diagnostics.natLatest.mockImplementationOnce(() => new Promise(resolve => { old = resolve; }));
    diagnostics.runNAT.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
    render(page());
    const start = screen.getByRole("button", { name: "Start detection" }) as HTMLButtonElement;
    await waitFor(() => expect(start.disabled).toBe(false));
    fireEvent.click(start);
    await act(async () => old({ state: "idle" }));
    fireEvent.click(screen.getByRole("button", { name: "Cancel" }));
    expect(screen.getByText("Cancelling detection")).toBeTruthy();
    expect(diagnostics.cancelNAT).toHaveBeenCalledOnce();
    await act(async () => finish({ state: "cancelled" }));
    expect(screen.getByText("Detection cancelled")).toBeTruthy();
    expect(notify).not.toHaveBeenCalled();
  });

  it("resumes an Agent run only while visible and then shows its final state", async () => {
    diagnostics.natLatest.mockResolvedValueOnce({ state: "running", adapter_id: adapter.id })
      .mockResolvedValueOnce({ state: "cancelled" });
    const view = render(page(false, false));
    expect(diagnostics.natLatest).not.toHaveBeenCalled();
    view.rerender(page());
    expect(await screen.findByText("Analyzing NAT behavior")).toBeTruthy();
    expect(await screen.findByText("Detection cancelled", {}, { timeout: 2500 })).toBeTruthy();
    expect(diagnostics.runNAT).not.toHaveBeenCalled();
  });

  it("leaves the running state even if the run and recovery read both fail", async () => {
    diagnostics.runNAT.mockRejectedValueOnce(new Error("Agent unavailable"));
    diagnostics.natLatest.mockResolvedValueOnce({ state: "idle" }).mockRejectedValueOnce(new Error("Offline"));
    render(page());
    const start = screen.getByRole("button", { name: "Start detection" }) as HTMLButtonElement;
    await waitFor(() => expect(start.disabled).toBe(false));
    fireEvent.click(start);
    await waitFor(() => expect(notify).toHaveBeenCalledWith("NAT detection failed", "Agent unavailable"));
    expect(screen.getByRole("button", { name: "Start detection" })).toBeTruthy();
  });

  it.each([
    ["running", "请先停止聚合再检测"],
    ["waiting_network", "请先在首页取消等待"],
  ] as const)("uses the blocked control layout and disables detection while %s", async (phase, message) => {
    const { container } = render(
      <NATDetectionPage
        adapters={[adapter]}
        enginePhase={phase}
        loading={false}
        preview
        text={(zh) => zh}
        notify={vi.fn()}
      />,
    );

    expect(container.querySelector(".nat-control")?.classList.contains("is-engine-blocked")).toBe(true);
    expect(container.querySelector<HTMLButtonElement>(".nat-control-actions button")?.disabled).toBe(true);
    expect(screen.getByRole("status").textContent).toContain(message);
  });
});

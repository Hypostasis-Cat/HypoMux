// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MTUDetectionPage } from "./MTUDetectionPage";
import type { AdapterView } from "../platform/services";

const api = vi.hoisted(() => ({ current: vi.fn(), detect: vi.fn(), cancel: vi.fn(), apply: vi.fn(), restore: vi.fn() }));
vi.mock("../platform/services", () => ({ appServices: { mtu: api } }));
vi.mock("../i18n/i18n", () => ({ useI18n: () => ({ locale: "zh" }) }));
const info = { adapter_id: "Ethernet", guid: "a", if_index: 7, address: "192.0.2.10", current: 1500 };
const adapters = [{ id: "Ethernet", name: "Ethernet", address: info.address, if_index: 7, selected: true }] as AdapterView[];
const props = { adapters, enginePhase: "stopped" as const, loading: false, preview: false, text: (zh: string) => zh };
beforeEach(() => { vi.resetAllMocks(); api.current.mockResolvedValue(info); api.detect.mockResolvedValue({ ...info, recommended: 1492, target: "223.5.5.5", at_limit: false }); api.apply.mockResolvedValue({ ...info, current: 1492, original: 1500 }); api.cancel.mockResolvedValue(undefined); });
afterEach(cleanup);

it("requires confirmation before changing MTU and preserves a recovery action", async () => {
  render(<MTUDetectionPage {...props} />);
  await waitFor(() => expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(screen.getByRole("button", { name: "检测推荐 MTU" }));
  await screen.findByText(/推荐从 1500 调整为 1492/);
  fireEvent.click(screen.getByRole("button", { name: "应用推荐值" }));
  expect(api.apply).not.toHaveBeenCalled();
  const dialog = await screen.findByRole("alertdialog", { name: "应用推荐 MTU", description: /1500 → 1492 字节/ });
  await waitFor(() => expect(document.activeElement).toBe(screen.getByRole("button", { name: "取消" })));
  fireEvent.keyDown(document.activeElement!, { key: "Escape" });
  await waitFor(() => expect(dialog.isConnected).toBe(false));
  expect(api.apply).not.toHaveBeenCalled();
  fireEvent.click(screen.getByRole("button", { name: "应用推荐值" }));
  fireEvent.click(screen.getByRole("button", { name: "确认修改" }));
  await screen.findByText("已应用推荐 MTU。");
  expect(api.apply).toHaveBeenCalledWith("Ethernet");
  expect((screen.getByRole("button", { name: "恢复原值" }) as HTMLButtonElement).disabled).toBe(false);
});
it("does not offer a recommendation after probe failure", async () => {
  api.detect.mockRejectedValue(new Error("ICMP timeout"));
  render(<MTUDetectionPage {...props} />);
  await waitFor(() => expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(screen.getByRole("button", { name: "检测推荐 MTU" }));
  expect((await screen.findByRole("alert")).textContent).toContain("ICMP timeout");
  expect((screen.getByRole("button", { name: "应用推荐值" }) as HTMLButtonElement).disabled).toBe(true);
});
it("blocks testing while the network service is running", async () => {
  render(<MTUDetectionPage {...props} enginePhase="running" />);
  await screen.findByText(/请先停止网络服务/);
  expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(true);
  expect(api.detect).not.toHaveBeenCalled();
});
it("explains how to cancel a pending login start before testing", async () => {
  render(<MTUDetectionPage {...props} enginePhase="waiting_network" />);
  await screen.findByText(/请先在首页取消自动启动等待/);
  expect(screen.getByRole("button", { name: "检测推荐 MTU" })).toHaveProperty("disabled", true);
});
it("invalidates the recommendation when the target changes", async () => {
  render(<MTUDetectionPage {...props} />);
  await waitFor(() => expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(screen.getByRole("button", { name: "检测推荐 MTU" }));
  await screen.findByText(/推荐从 1500 调整为 1492/);
  fireEvent.change(screen.getByRole("textbox"), { target: { value: "1.1.1.1" } });
  expect((screen.getByRole("button", { name: "应用推荐值" }) as HTMLButtonElement).disabled).toBe(true);
});

it("keeps cancellation available during a probe without enabling changes", async () => {
  let rejectProbe!: (reason: Error) => void;
  api.detect.mockReturnValue(new Promise((_, reject) => { rejectProbe = reject; }));
  api.cancel.mockImplementation(async () => { rejectProbe(new Error("Cancelled")); });
  render(<MTUDetectionPage {...props} />);
  await waitFor(() => expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(screen.getByRole("button", { name: "检测推荐 MTU" }));
  expect(screen.getByText("正在探测并复测，最长约 50 秒…")).toBeTruthy();
  expect((screen.getByRole("button", { name: "应用推荐值" }) as HTMLButtonElement).disabled).toBe(true);
  fireEvent.click(screen.getByRole("button", { name: "取消检测" }));
  await screen.findByText("检测已取消，MTU 未修改。");
  expect(screen.queryByRole("alert")).toBeNull();
  expect(api.cancel).toHaveBeenCalledOnce();
  expect(screen.queryByRole("button", { name: "取消检测" })).toBeNull();
});
it("drops an in-flight measurement if its last IPv4 adapter goes away", async () => {
  let finish!: (value: unknown) => void;
  api.detect.mockImplementationOnce(() => new Promise(resolve => { finish = resolve; }));
  const view = render(<MTUDetectionPage {...props} />);
  const start = screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement;
  await waitFor(() => expect(start.disabled).toBe(false));
  fireEvent.click(start);
  view.rerender(<MTUDetectionPage {...props} adapters={[{ ...adapters[0], address: "", source_ipv6: "2001:db8::1" }]} />);
  expect(api.cancel).toHaveBeenCalledOnce();
  finish({ ...info, recommended: 1492 });
  await waitFor(() => expect(screen.queryByRole("button", { name: "取消检测" })).toBeNull());
  expect(screen.queryByText("1492")).toBeNull();
  expect(start.disabled).toBe(true);
  expect(api.current).toHaveBeenCalledOnce();
  view.rerender(<MTUDetectionPage {...props} />);
  await waitFor(() => expect(start.disabled).toBe(false));
  expect(api.current).toHaveBeenCalledTimes(2);
});
it("explains the tested upper limit and prevents applying an unchanged MTU", async () => {
  api.detect.mockResolvedValue({ ...info, recommended: 1500, target: "223.5.5.5", at_limit: true });
  render(<MTUDetectionPage {...props} />);
  await waitFor(() => expect((screen.getByRole("button", { name: "检测推荐 MTU" }) as HTMLButtonElement).disabled).toBe(false));
  fireEvent.click(screen.getByRole("button", { name: "检测推荐 MTU" }));
  await screen.findByText(/当前 MTU 已通过检测，无需修改/);
  expect((screen.getByRole("button", { name: "应用推荐值" }) as HTMLButtonElement).disabled).toBe(true);
  expect(api.apply).not.toHaveBeenCalled();
});

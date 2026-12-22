// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LanguageProvider } from "../i18n/i18n";
import { AppNotificationProvider } from "../components/notifications/AppNotifications";
import { appServices, type BlockedDomainSnapshot } from "../platform/services";
import { BlockedDomainsPage } from "./BlockedDomainsPage";

const poll = vi.hoisted(() => ({ run: async () => {} }));
vi.mock("../platform/serialPoll", () => ({
  startSerialPoll(task: () => Promise<void>, _delay: number, options: { immediate: boolean }) {
    poll.run = task;
    if (options.immediate) void task();
    return () => {};
  },
}));
vi.mock("../platform/services", () => ({
  appServices: {
    settings: { get: async () => ({ language: "zh" }) },
    blockedDomains: { list: vi.fn(), clear: vi.fn(), remove: vi.fn() },
  },
}));

const domains = vi.mocked(appServices.blockedDomains, true);
const empty: BlockedDomainSnapshot = { enabled: true, use_expiry: true, entries: [] };
const entry = { adapter: "WLAN", domain: "example.net", remaining_seconds: 23, permanent: false, expires_at: "" };
const initial = { ...empty, entries: [entry] };
function deferred<T>() {
  let resolve!: (value: T) => void;
  let reject!: (reason: unknown) => void;
  const promise = new Promise<T>((done, fail) => { resolve = done; reject = fail; });
  return { resolve, reject, promise };
}
const renderRecords = () => render(
  <LanguageProvider><AppNotificationProvider><BlockedDomainsPage onBack={() => {}} /></AppNotificationProvider></LanguageProvider>,
);

beforeEach(() => {
  vi.resetAllMocks();
  domains.list.mockResolvedValue(initial);
});
afterEach(cleanup);

it("distinguishes a failed first read from an empty snapshot and retries in place", async () => {
  domains.list.mockRejectedValueOnce(new Error("offline")).mockResolvedValue(empty);
  renderRecords();
  expect((await screen.findByRole("alert")).textContent).toContain("offline");
  expect(screen.queryByText("暂无域名隔离记录")).toBeNull();
  expect(screen.queryByText("自动分流清单已暂停")).toBeNull();
  fireEvent.click(screen.getByRole("button", { name: "重试" }));
  expect(await screen.findByText("暂无域名隔离记录")).toBeTruthy();
  expect(screen.queryByRole("alert")).toBeNull();
});

it("keeps an empty view steady while polling and preserves the last snapshot on failure", async () => {
  domains.list.mockResolvedValueOnce(empty);
  renderRecords();
  const title = await screen.findByText("暂无域名隔离记录");
  const request = deferred<BlockedDomainSnapshot>();
  domains.list.mockReturnValueOnce(request.promise);
  let result: Promise<void>;
  act(() => { result = poll.run(); });
  expect(screen.getByText("暂无域名隔离记录")).toBe(title);
  expect(screen.getByRole("button", { name: "刷新" })).toHaveProperty("disabled", false);
  await act(async () => { request.resolve(initial); await result; });
  domains.list.mockRejectedValueOnce(new Error("timeout"));
  await act(() => poll.run());
  expect(screen.getByText("example.net")).toBeTruthy();
  expect(screen.getByText(/刷新失败/)).toBeTruthy();
});

it("keeps a failed clear in its confirmation and ignores repeated presses until it settles", async () => {
  const request = deferred<void>();
  domains.clear.mockReturnValueOnce(request.promise);
  renderRecords();
  await screen.findByText("example.net");
  fireEvent.click(screen.getByRole("button", { name: "清空全部" }));
  const dialog = within(await screen.findByRole("alertdialog"));
  const confirm = dialog.getByRole("button", { name: "确认清空" });
  fireEvent.click(confirm);
  fireEvent.click(confirm);
  expect(domains.clear).toHaveBeenCalledTimes(1);
  await act(async () => { request.reject(new Error("busy")); });
  expect((await dialog.findByRole("alert")).textContent).toContain("busy");
  fireEvent.click(dialog.getByRole("button", { name: "取消" }));
  await waitFor(() => expect(screen.queryByRole("alertdialog")).toBeNull());
  expect(screen.getByText("example.net")).toBeTruthy();
});

it("does not let a late poll reinstate a removed domain", async () => {
  renderRecords();
  await screen.findByText("example.net");
  const request = deferred<BlockedDomainSnapshot>();
  domains.list.mockReturnValueOnce(request.promise).mockResolvedValue(empty);
  const late = poll.run();
  fireEvent.click(screen.getByRole("button", { name: /移除此域名 example.net · WLAN/ }));
  await screen.findByText("暂无域名隔离记录");
  expect(domains.remove).toHaveBeenCalledWith("WLAN", "example.net");
  await act(async () => { request.resolve(initial); await late; });
  expect(screen.queryByText("example.net")).toBeNull();
});

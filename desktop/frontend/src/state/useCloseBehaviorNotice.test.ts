// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { useCloseBehaviorNotice } from "./useCloseBehaviorNotice";

const mocks = vi.hoisted(() => ({
  notify: vi.fn(), migrationStatus: vi.fn(), get: vi.fn(), open: vi.fn(),
}));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("../platform/services", () => ({ appServices: { settings: mocks } }));
vi.mock("../components/notifications/AppNotifications", () => ({ useAppNotifications: () => mocks }));

beforeEach(() => {
  vi.resetAllMocks();
  mocks.migrationStatus.mockResolvedValue({ close_behavior_migrated: true });
});
afterEach(() => { cleanup(); localStorage.clear(); });

it.each([
  [true, "zh", "后台继续聚合"],
  [false, "zh", "停止聚合并退出"],
  [true, "en", "keeps aggregation running"],
  [false, "en", "stops aggregation and quits"],
] as const)("explains the migrated %s close preference in %s once", async (keep, language, message) => {
  mocks.get.mockResolvedValue({ close_to_tray: keep, language });
  const first = renderHook(() => useCloseBehaviorNotice(mocks.open));
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledOnce());
  const notice = mocks.notify.mock.calls[0][0];
  expect(notice.message).toContain(message);
  notice.action.onClick();
  expect(mocks.open).toHaveBeenCalledOnce();
  first.unmount();
  await act(async () => { renderHook(() => useCloseBehaviorNotice(mocks.open)); });
  expect(mocks.migrationStatus).toHaveBeenCalledOnce();
  expect(mocks.notify).toHaveBeenCalledOnce();
});

it("does not show an upgrade notice to fresh installations", async () => {
  mocks.migrationStatus.mockResolvedValue({ legacy_found: false, applied: false });
  await act(async () => { renderHook(() => useCloseBehaviorNotice(mocks.open)); });
  expect(mocks.migrationStatus).toHaveBeenCalledOnce();
  expect(mocks.get).not.toHaveBeenCalled();
  expect(mocks.notify).not.toHaveBeenCalled();
});

it("does not consume the notice when the settings read fails", async () => {
  mocks.get.mockRejectedValueOnce(new Error("offline")).mockResolvedValue({ close_to_tray: true, language: "en" });
  const first = renderHook(() => useCloseBehaviorNotice(mocks.open));
  await waitFor(() => expect(mocks.get).toHaveBeenCalledOnce());
  first.unmount();
  renderHook(() => useCloseBehaviorNotice(mocks.open));
  await waitFor(() => expect(mocks.notify).toHaveBeenCalledOnce());
  expect(mocks.get).toHaveBeenCalledTimes(2);
});

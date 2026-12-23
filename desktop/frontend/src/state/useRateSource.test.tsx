// @vitest-environment jsdom
import { act, cleanup, renderHook, waitFor } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { RateSource } from "../platform/contracts";
import { useRateSource } from "./useRateSource";

const settings = vi.hoisted(() => ({ get: vi.fn(), update: vi.fn() }));
vi.mock("../platform/runtime", () => ({ isDesktopRuntime: () => true }));
vi.mock("../platform/services", () => ({ appServices: { settings } }));

beforeEach(() => {
  localStorage.clear();
  settings.get.mockReset().mockResolvedValue({});
  settings.update.mockReset().mockResolvedValue({});
});
afterEach(cleanup);

it("follows only published Agent choices and keeps a failed save out of both displays", async () => {
  const error = vi.fn();
  const { result, rerender } = renderHook(({ mode, source }: { mode: "tun" | "proxy"; source?: RateSource }) =>
    useRateSource(mode, source, error), { initialProps: { mode: "tun", source: "nic" } });
  expect(result.current[0]).toBe("nic");
  settings.update.mockRejectedValueOnce(new Error("disk unavailable"));
  act(() => result.current[1]("tun"));
  await waitFor(() => expect(error).toHaveBeenCalledOnce());
  expect(settings.update).toHaveBeenCalledWith({ tun_rate_source: "tun" }, ["tun_rate_source"]);
  expect(result.current[0]).toBe("nic");
  rerender({ mode: "tun", source: "tun" });
  expect(result.current[0]).toBe("tun");
  rerender({ mode: "proxy", source: "tun" });
  expect(result.current[0]).toBe("aggregate");
  act(() => result.current[1]("nic"));
  await waitFor(() => expect(settings.update).toHaveBeenLastCalledWith({ proxy_rate_source: "nic" }, ["proxy_rate_source"]));
  rerender({ mode: "proxy", source: "nic" });
  expect(result.current[0]).toBe("nic");
  expect(settings.get).not.toHaveBeenCalled();
});

it("serializes rapid clicks and preserves the mode at the time of the click", async () => {
  const error = vi.fn();
  let done!: () => void;
  settings.update.mockImplementationOnce(() => new Promise<void>(resolve => { done = resolve; }));
  const { result, rerender } = renderHook((mode: "proxy" | "tun") => useRateSource(mode, undefined, error),
    { initialProps: "tun" as "proxy" | "tun" });
  act(() => {
    result.current[1]("tun");
    result.current[1]("nic");
  });
  rerender("proxy");
  act(() => result.current[1]("nic"));
  await waitFor(() => expect(settings.update).toHaveBeenCalledOnce());
  done();
  await waitFor(() => expect(settings.update).toHaveBeenCalledTimes(3));
  expect(settings.update.mock.calls.map(([patch]) => patch)).toEqual([
    { tun_rate_source: "tun" }, { tun_rate_source: "nic" }, { proxy_rate_source: "nic" },
  ]);
  expect(error).not.toHaveBeenCalled();
});

it("migrates WebView preferences once without overriding existing Agent choices", async () => {
  localStorage.setItem("hypomux.home.rateSource.proxy", "nic");
  localStorage.setItem("hypomux.home.rateSource.tun", "tun");
  settings.get.mockResolvedValue({ proxy_rate_source: "aggregate" });
  const error = vi.fn();
  const first = renderHook(() => useRateSource("proxy", "aggregate", error));
  await waitFor(() => expect(settings.update).toHaveBeenCalledWith({ tun_rate_source: "tun" }, ["tun_rate_source"]));
  expect(first.result.current[0]).toBe("aggregate");
  first.unmount();
  const reopened = renderHook(() => useRateSource("tun", "tun", error));
  expect(reopened.result.current[0]).toBe("tun");
  expect(settings.get).toHaveBeenCalledOnce();
  expect(settings.update).toHaveBeenCalledOnce();
  expect(error).not.toHaveBeenCalled();
});

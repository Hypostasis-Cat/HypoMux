// @vitest-environment jsdom
import { act, renderHook } from "@testing-library/react";
import { expect, it, vi } from "vitest";
import { currentDiagnostic, useDiagnosticIndex } from "./diagnosticEvidence";

it("only exposes fresh quality samples for the same active source", () => {
  const adapter: any = { operational: true, address: "192.0.2.10" };
  const now = Date.now();
  const result: any = { address: adapter.address, status: "available", completed_at: new Date(now - 1000).toISOString() };
  expect(currentDiagnostic(adapter, result, now)).toBe(result);
  expect(currentDiagnostic(adapter, result, now + 60_000)).toBeUndefined();
  expect(currentDiagnostic({ ...adapter, address: "192.0.2.11" }, result, now)).toBeUndefined();
  expect(currentDiagnostic({ ...adapter, operational: false }, result, now)).toBeUndefined();
  expect(currentDiagnostic(adapter, { ...result, status: "unverified" }, now)).toBeUndefined();
  expect(currentDiagnostic(adapter, { ...result, completed_at: "invalid" }, now)).toBeUndefined();
});

it("invalidates dual-stack samples when IPv6 changes or disappears behind the same IPv4", () => {
  const now = Date.now();
  const adapter: any = { operational: true, address: "192.0.2.10", source_ipv6: "2001:db8::1", if_index: 10, ipv6_if_index: 11 };
  const result: any = { ...adapter, status: "available", completed_at: new Date(now).toISOString() };
  expect(currentDiagnostic(adapter, result, now)).toBe(result);
  expect(currentDiagnostic({ ...adapter, ipv6_if_index: 12 }, result, now)).toBeUndefined();
  expect(currentDiagnostic({ ...adapter, if_index: 12 }, result, now)).toBeUndefined();
  expect(currentDiagnostic({ ...adapter, source_ipv6: "2001:db8::2" }, result, now)).toBeUndefined();
  expect(currentDiagnostic({ ...adapter, source_ipv6: "" }, result, now)).toBeUndefined();
  expect(currentDiagnostic(adapter, { ...result, source_ipv6: "" }, now)).toBeUndefined();
  expect(currentDiagnostic(adapter, { ...result, checks: [{ key: "environment" }] }, now)).toBeUndefined();
  const ipv6Only = { ...adapter, address: "" };
  expect(currentDiagnostic(ipv6Only, { ...result, address: adapter.source_ipv6 }, now)).toBeDefined();
});

it("expires each sample on time while the UI is idle and cancels pending timers on unmount", () => {
  vi.useFakeTimers();
  const results: any[] = ["a", "b"].map((adapter_id, i) => ({
    adapter_id, completed_at: new Date(Date.now() - 59_000 + i * 500).toISOString(),
  }));
  const view = renderHook(() => useDiagnosticIndex(results));
  try {
    expect(view.result.current.size).toBe(2);
    act(() => { vi.advanceTimersByTime(1_000); });
    expect([...view.result.current.keys()]).toEqual(["b"]);
    expect(vi.getTimerCount()).toBe(1);
  } finally {
    view.unmount();
    const remaining = vi.getTimerCount();
    vi.useRealTimers();
    expect(remaining).toBe(0);
  }
});

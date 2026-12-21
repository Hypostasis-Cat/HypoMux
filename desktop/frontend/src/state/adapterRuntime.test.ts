import { describe, expect, it } from "vitest";
import type { AdapterView } from "../platform/services";
import type { HomeAdapter } from "./useEngineState";
import { adapterListKey, createAdapterRuntime } from "./adapterRuntime";

describe("IPv6 adapter refresh", () => {
  const adapter = { id: "dual", name: "dual", address: "192.0.2.1", source_ipv6: "2001:db8::1", ipv6_if_index: 7 } as AdapterView;
  it("refreshes when only the IPv6 address or binding changes", () => {
    const original = adapterListKey([adapter]);
    expect(adapterListKey([{ ...adapter, source_ipv6: "2001:db8::2" }])).not.toBe(original);
    expect(adapterListKey([{ ...adapter, ipv6_if_index: 8 }])).not.toBe(original);
    expect(adapterListKey([{ ...adapter, ipv6_gateway: "fe80::1%7" }])).not.toBe(original);
    expect(adapterListKey([{ ...adapter, ipv6_metric: 25 }])).not.toBe(original);
  });
});

it("keeps an inventory snapshot stable through rate updates and returns the latest rates on resubscribe", () => {
  const runtime = createAdapterRuntime();
  const link = { id: "wifi", name: "Wi-Fi", selected: true, downloadBPS: 20 } as HomeAdapter;
  const seen: number[] = [];
  const unsubscribe = runtime.subscribe(() => seen.push(runtime.getSnapshot()?.[0].downloadBPS ?? 0));
  expect(runtime.getSnapshot()).toBeUndefined();
  runtime.publish([link]);
  const inventory = runtime.getInventory();
  runtime.publish([{ ...link, downloadBPS: 40 }]);
  expect(runtime.getInventory()).toBe(inventory);
  expect(seen).toEqual([20, 40]);
  unsubscribe();
  runtime.publish([{ ...link, selected: false, downloadBPS: 0 }]);
  expect(seen).toEqual([20, 40]);
  expect(runtime.getInventory()?.[0].selected).toBe(false);
  expect(runtime.getSnapshot()?.[0].downloadBPS).toBe(0);
  runtime.publish(undefined);
  expect(runtime.getInventory()).toBeUndefined();
});

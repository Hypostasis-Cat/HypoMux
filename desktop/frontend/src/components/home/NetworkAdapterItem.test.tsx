// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import type { AdapterFeedback, HomeAdapter } from "../../state/useEngineState";
import { linkNotices } from "./linkHealth";
import { NetworkAdapterItem, weightShare } from "./NetworkAdapterItem";

vi.mock("../../i18n/i18n", () => ({
  useI18n: () => ({ locale: "en", t: (key: string) => key }),
}));

const adapter: HomeAdapter = {
  id: "ethernet",
  name: "Ethernet",
  description: "Test adapter",
  address: "192.0.2.10",
  prefix_length: 24,
  if_index: 7,
  dns_servers: ["192.0.2.1"],
  metric: 25,
  automatic_metric: true,
  selected: true,
  weight: 1,
  kind: "ethernet",
  operational: true,
  downloadBPS: 2048,
  uploadBPS: 1024,
  connections: 3,
  bytesDown: 0,
  bytesUp: 0,
  health: "healthy",
};

const renderAdapter = (disabled = false) => {
  const onOpenConnections = vi.fn();
  const onSelectedChange = vi.fn();
  const onWeightChange = vi.fn();
  render(
    <NetworkAdapterItem
      weighted={true}
      adapter={adapter}
      percentage={100}
      disabled={disabled}
      onOpenConnections={onOpenConnections}
      onSelectedChange={onSelectedChange}
      onWeightChange={onWeightChange}
    />,
  );
  return { onOpenConnections, onSelectedChange, onWeightChange };
};

describe("NetworkAdapterItem interactions", () => {
  afterEach(() => { cleanup(); vi.useRealTimers(); vi.unstubAllGlobals(); });

  it("keeps two-link percentages complementary for every supported weight pair", () => {
    expect(weightShare(3 / 16 * 100)).toBe("18.75");
    expect(weightShare(13 / 16 * 100)).toBe("81.25");
    expect(weightShare(100 / 3)).toBe("33.3");
    expect(weightShare(0)).toBe("0");
    expect(weightShare(.001)).toBe("<0.1");
    const totals = new Set<number>();
    for (let a = 1; a <= 100; a++) {
      for (let b = a; b <= 100; b++) {
        const sum = Number(weightShare(a / (a + b) * 100)) + Number(weightShare(b / (a + b) * 100));
        totals.add(Math.round(sum * 100));
      }
    }
    expect([...totals]).toEqual([10000]);
  });

  it("keeps an IP available to copy without toggling aggregation", () => {
    const { onSelectedChange } = renderAdapter();
    const ip = screen.getByText(adapter.address);
    expect(ip.hasAttribute("data-copyable")).toBe(true);
    fireEvent.click(ip);
    expect(onSelectedChange).not.toHaveBeenCalled();
    fireEvent.click(screen.getByText(adapter.name));
    expect(onSelectedChange).toHaveBeenCalledWith(false);
  });

  it("commits the complete weight on Enter, without submitting an IME confirmation or toggling the link", async () => {
    const { onSelectedChange, onWeightChange } = renderAdapter();
    const field = await screen.findByRole<HTMLInputElement>("textbox", { name: "Ethernet home_bw_column" });
    act(() => field.focus());
    fireEvent.click(field);
    fireEvent.change(field, { target: { value: "2" } });
    fireEvent.change(field, { target: { value: "25" } });
    fireEvent.keyDown(field, { key: "Enter", isComposing: true });
    expect(onWeightChange).not.toHaveBeenCalled();
    fireEvent.keyDown(field, { key: "Enter" });
    expect(onWeightChange.mock.calls).toEqual([[25]]);
    expect(onSelectedChange).not.toHaveBeenCalled();
  });

  it("restores an empty weight on blur and respects the keyboard step limits", async () => {
    const { onWeightChange } = renderAdapter();
    const field = await screen.findByRole<HTMLInputElement>("textbox", { name: "Ethernet home_bw_column" });
    act(() => field.focus());
    fireEvent.change(field, { target: { value: "" } });
    act(() => field.blur());
    expect(field.value).toBe("1");
    act(() => field.focus());
    fireEvent.keyDown(field, { key: "ArrowDown" });
    expect(onWeightChange).not.toHaveBeenCalled();
    fireEvent.keyDown(field, { key: "ArrowUp" });
    expect(onWeightChange.mock.calls).toEqual([[2]]);
    fireEvent.change(field, { target: { value: "250" } });
    act(() => field.blur());
    expect(onWeightChange).toHaveBeenLastCalledWith(100);
  });

  it("keeps the adapter identity at two lines when it becomes egress-only", () => {
    const item = (selected: boolean, live = false) => (
      <NetworkAdapterItem
        adapter={{ ...adapter, selected, allowed: true, downloadBPS: live ? 50 : 0, uploadBPS: 0, connections: live ? 1 : 0 }}
        weighted={false} percentage={0} disabled={false} onOpenConnections={vi.fn()}
        onSelectedChange={vi.fn()} onWeightChange={vi.fn()} />
    );
    const { container, rerender } = render(item(true));
    const name = container.querySelector(".device-name")!;
    expect(name.children).toHaveLength(2);
    rerender(item(false));
    expect(name.children).toHaveLength(2);
    expect(screen.getByText("Egress only").closest(".link-activity")).toBeTruthy();
    rerender(item(false, true));
    expect(name.children).toHaveLength(2);
    expect(screen.getByText("Egress only").closest(".device-title")).toBeTruthy();
  });

  it("shows IPv6-only addresses and a family failure independently of IPv4", () => {
    render(<NetworkAdapterItem adapter={{...adapter, address: "", source_ipv6: "2001:db8::1", ipv6Health: "cooldown"}} percentage={100} weighted={false} disabled={false} onOpenConnections={vi.fn()} onSelectedChange={vi.fn()} onWeightChange={vi.fn()} />);
    expect(screen.getByText("IPv6 2001:db8::1").dataset.slot).toBe("tooltip-trigger");
    expect(screen.getByText("IPv6 Cooling down")).toBeTruthy();
  });

  it("scopes admission to IPv6 in both views and waits for evidence after expiry", () => {
    vi.useFakeTimers();
    const ipv6TCP = { phase: "paused", reason: "connect_timeout", rounds: 3, failures: 5, target_groups: 2,
      retry_at: new Date(Date.now() + 2000).toISOString() };
    const link = { ...adapter, source_ipv6: "2001:db8::1", ipv4Health: "healthy", ipv6TCP };
    const item = (expanded: boolean, stale = false) => <NetworkAdapterItem adapter={link} expanded={expanded}
      percentage={100} weighted={false} disabled={false} telemetryUnavailable={stale}
      onOpenConnections={vi.fn()} onSelectedChange={vi.fn()} onWeightChange={vi.fn()} />;
    const { rerender } = render(item(false));
    expect(screen.getByText("IPv6 Paused")).toBeTruthy();
    expect(screen.queryByText("Cooldown")).toBeNull();
    rerender(item(true));
    expect(screen.getByText("IPv4 Available")).toBeTruthy();
    expect(screen.getByText("IPv6 TCP New connections paused")).toBeTruthy();
    expect(screen.getByText(/multiple destinations timed out · Retry in about 2s/)).toBeTruthy();
    act(() => vi.advanceTimersByTime(2100));
    expect(screen.getByText("IPv6 TCP Awaiting retry")).toBeTruthy();
    expect(screen.queryByText(/Retry in about/)).toBeNull();
    rerender(item(true, true));
    expect(screen.queryByText(/Awaiting retry/)).toBeNull();
  });

  it("keeps isolated evidence quiet and reports only a known scope in Chinese", () => {
    const tcp = { phase: "observing", reason: "unreachable", rounds: 1, failures: 32, target_groups: 1 };
    expect(linkNotices({ ...adapter, ipv4TCP: tcp }, false, 0)).toEqual([]);
    const limited = linkNotices({ ...adapter, ipv4TCP: { ...tcp, phase: "limited" } }, false, 0);
    expect(limited[0].label).toBe("IPv4 TCP 限制并发");
    expect(limited[0].detail).toContain("已有连接继续传输");
    const old = linkNotices({ ...adapter, ipv4Health: "cooldown" }, false, 0);
    expect(old[0].label).toBe("IPv4 暂不可用");
    expect(old[0].detail).toBe("");
  });

  it("keeps a compact dual-stack label and copies only the requested full address", async () => {
    const writeText = vi.fn().mockResolvedValueOnce(undefined).mockRejectedValueOnce(new Error("unavailable"));
    vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText } });
    const select = vi.fn();
    const source_ipv6 = "2001:db8:1234:5678:1234:5678:9abc:def0";
    const item = (expanded: boolean) => <NetworkAdapterItem adapter={{ ...adapter, source_ipv6 }} expanded={expanded}
      percentage={100} weighted={false} disabled={false} onOpenConnections={vi.fn()} onSelectedChange={select} onWeightChange={vi.fn()} />;
    const { rerender } = render(item(false));
    const address = screen.getByText(adapter.address);
    expect(address.dataset.slot).toBe("tooltip-trigger");
    fireEvent.pointerMove(document.body, { pointerType: "mouse" });
    fireEvent.pointerEnter(address, { pointerType: "mouse" });
    expect((await screen.findByRole("tooltip")).textContent).toContain(source_ipv6);
    fireEvent.pointerLeave(address, { pointerType: "mouse" });
    fireEvent.click(screen.getByText("IPv6"));
    expect(screen.queryByText(source_ipv6)).toBeNull();
    rerender(item(true));
    expect(screen.getByText(source_ipv6).hasAttribute("data-copyable")).toBe(true);
    fireEvent.click(screen.getByRole("button", { name: "Copy IPv6 address" }));
    expect(await screen.findByRole("button", { name: "IPv6 address copied" })).toBeTruthy();
    expect(writeText).toHaveBeenCalledWith(source_ipv6);
    fireEvent.click(screen.getByRole("button", { name: "Copy IPv4 address" }));
    expect(await screen.findByText("Press Ctrl+C to copy")).toBeTruthy();
    expect(window.getSelection()?.toString()).toBe(adapter.address);
    expect(select).not.toHaveBeenCalled();
  });

  it("plays confirmation only after success, restores the icon, and replays for a later change", () => {
    vi.useFakeTimers();
    const changes = [{ id: adapter.id, name: adapter.name, selected: true }];
    const item = (token: AdapterFeedback) => <NetworkAdapterItem
      adapter={adapter} weighted={false} percentage={100} disabled={token.status === "pending"}
      feedback={token.status} feedbackToken={token}
      onOpenConnections={vi.fn()} onSelectedChange={vi.fn()} onWeightChange={vi.fn()}
    />;
    const { rerender, container } = render(item({ status: "pending", changes }));
    expect(container.querySelector(".adapter-operation-ring")).not.toBeNull();
    expect(container.querySelector(".adapter-operation-icon.is-success")).toBeNull();
    rerender(item({ status: "success", changes }));
    expect(container.querySelector(".adapter-operation-icon.is-success")).not.toBeNull();
    act(() => vi.advanceTimersByTime(1800));
    expect(container.querySelector(".adapter-operation-icon")).toBeNull();
    rerender(item({ status: "success", changes }));
    expect(container.querySelector(".adapter-operation-icon.is-success")).not.toBeNull();
    rerender(item({ status: "error", changes }));
    expect(container.querySelector(".adapter-operation-icon.is-success")).toBeNull();
    expect(container.querySelector(".adapter-operation-icon.is-error")).not.toBeNull();
  });

  it("uses the card for selection and the live metrics only for navigation", () => {
    const { onOpenConnections, onSelectedChange } = renderAdapter();

    fireEvent.click(screen.getByText("Ethernet"));
    expect(onSelectedChange).toHaveBeenCalledWith(false);
    expect(onOpenConnections).not.toHaveBeenCalled();

    onSelectedChange.mockClear();
    fireEvent.click(screen.getByRole("button", { name: "View active connections for Ethernet" }));
    expect(onOpenConnections).toHaveBeenCalledOnce();
    expect(onSelectedChange).not.toHaveBeenCalled();
  });

  it("keeps live metrics navigable while selection is locked", () => {
    const { onOpenConnections, onSelectedChange } = renderAdapter(true);

    fireEvent.click(screen.getByRole("article"));
    expect(onSelectedChange).not.toHaveBeenCalled();

    fireEvent.click(screen.getByRole("button", { name: "View active connections for Ethernet" }));
    expect(onOpenConnections).toHaveBeenCalledOnce();
  });
});

it("keeps a dedicated exit separate from the aggregation switch", () => {
  const onAllowedChange = vi.fn();
  const onSelectedChange = vi.fn();
  render(<NetworkAdapterItem adapter={{ ...adapter, selected: false, allowed: true }}
    percentage={0} weighted={false} disabled={false} expanded
    onOpenConnections={vi.fn()} onSelectedChange={onSelectedChange} onWeightChange={vi.fn()} onAllowedChange={onAllowedChange} />);
  expect(screen.getByText("Egress only")).toBeTruthy();
  const permission = screen.getByRole("checkbox", { name: "Allow Ethernet for routing and DNS" });
  expect((permission as HTMLInputElement).checked).toBe(true);
  fireEvent.click(permission);
  expect(onAllowedChange).toHaveBeenCalledWith(false);
  expect(onSelectedChange).not.toHaveBeenCalled();
});

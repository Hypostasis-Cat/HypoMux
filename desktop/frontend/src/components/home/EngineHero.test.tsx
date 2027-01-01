// @vitest-environment jsdom

import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { SessionOptions } from "./SessionOptions";
import { EngineHero } from "./EngineHero";

vi.mock("../../i18n/i18n", () => ({
  useI18n: () => ({ locale: "en", t: (key: string) => key }),
}));

const props: ComponentProps<typeof EngineHero> = {
  phase: "stopped",
  links: [{ kind: "ethernet" }],
  rateSource: "aggregate",
  onRateSourceChange: vi.fn(),
  download: 0,
  upload: 0,
  transitioning: false,
  onToggle: vi.fn(),
};

it("offers the English quick start while idle without starting the service", async () => {
  const { rerender } = render(<EngineHero {...props} />);
  fireEvent.click(screen.getByRole("button", { name: "Quick start" }));
  const guide = await screen.findByRole("link", { name: "Open the full guide" });
  expect(guide.getAttribute("href")).toBe("https://hypomux.com/en/docs/getting-started");
  expect(screen.getByRole("dialog").textContent).toContain("USB tethering");
  expect(props.onToggle).not.toHaveBeenCalled();
  rerender(<EngineHero {...props} phase="running" />);
  expect(screen.queryByRole("button", { name: "Quick start" })).toBeNull();
});

const options: ComponentProps<typeof SessionOptions> = {
  control: "mode",
  mode: "proxy",
  phase: "stopped",
  transitioning: false,
  weighted: false,
  socksPort: 10800,
  httpPort: 10801,
  systemProxyTakeover: false,
  onModeChange: vi.fn(),
  onWeightedChange: vi.fn(),
};

afterEach(cleanup);

describe("connection controls", () => {
  it.each([
    [true, "Aggregation", "only traffic forwarded", "check TUN first, then Adapters"],
    [true, "TUN", "direct connections", "check Adapters"],
    [true, "Adapters", "other apps and local network traffic", "adapter used for the download is selected"],
    [false, "Aggregation", "only traffic forwarded", "check Adapters"],
  ] as const)("explains a speed source on hover without selecting it (TUN mode %s, source %s)", async (tunMode, name, scope, advice) => {
    const onRateSourceChange = vi.fn();
    render(<EngineHero {...props} phase="running" tunMode={tunMode} onRateSourceChange={onRateSourceChange} />);
    const option = screen.getByRole("radio", { name });
    fireEvent.pointerMove(document.body, { pointerType: "mouse" });
    fireEvent.pointerEnter(option, { pointerType: "mouse" });
    const tip = await screen.findByRole("tooltip");
    expect(option.getAttribute("aria-describedby")).toBe(tip.id);
    expect(tip.textContent).toContain(scope);
    expect(tip.textContent).toContain(advice);
    if (!tunMode) expect(tip.textContent).not.toContain("TUN");
    expect(onRateSourceChange).not.toHaveBeenCalled();
    expect(screen.getByRole("radio", { name: "Aggregation", checked: true })).toBeTruthy();
    fireEvent.pointerLeave(option, { pointerType: "mouse" });
  });

  it("shows the proxy scope and locks mode changes while preserving stop and strategy edits", () => {
    const { rerender } = render(<><EngineHero {...props} /><SessionOptions {...options} /></>);
    const mode = screen.getByRole("button", { name: /Aggregation mode$/ }) as HTMLButtonElement;
    expect(mode.disabled).toBe(false);
    expect(mode.textContent).toContain("Local proxy");
    expect(screen.getByText(/Local proxy ports only/)).toBeTruthy();
    rerender(<><EngineHero {...props} phase="running" /><SessionOptions {...options} mode="tun" phase="running" /></>);
    expect(mode.disabled).toBe(true);
    expect(mode.textContent).toContain("TUN");
    expect(screen.queryByText(/Local proxy ports only/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop network service" })).toBeTruthy();
  });

  it("shows real samples first, switches views and lets the keyboard inspect either end", () => {
    const history = [1, 2, 3].map(n => ({ at: new Date(n * 1000).toISOString(), download_bps: n * 1024, upload_bps: 17, links: {} }));
    const { container } = render(<EngineHero {...props} phase="running" history={history} />);
    expect(screen.getByRole("slider", { name: "Traffic history" })).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Hide history" }));
    expect(container.querySelectorAll(".route-ports .stack-port")).toHaveLength(1);
    expect(screen.queryByRole("slider")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Traffic history" }));
    const plot = screen.getByRole("slider", { name: "Traffic history" });
    expect(plot.getAttribute("aria-valuetext")).toContain("3 KB/s");
    fireEvent.keyDown(plot, { key: "ArrowLeft" });
    expect(plot.getAttribute("aria-valuetext")).toContain("Download 2 KB/s · Upload 17 B/s");
    fireEvent.pointerLeave(plot);
    expect(plot.getAttribute("aria-valuenow")).toBe("1");
    expect(container.querySelector(".plot-readout")).toBeTruthy();
    fireEvent.keyDown(plot, { key: "Escape" });
    expect(container.querySelector(".plot-readout")).toBeNull();
    expect(plot.getAttribute("aria-valuenow")).toBe("2");
    fireEvent.keyDown(plot, { key: "Home" });
    expect(plot.getAttribute("aria-valuetext")).toContain("1 KB/s");
    fireEvent.keyDown(plot, { key: "End" });
    expect(plot.getAttribute("aria-valuenow")).toBe("2");
    fireEvent.click(screen.getByRole("button", { name: "Hide history" }));
    expect(screen.queryByRole("slider")).toBeNull();
  });

  it("keeps the last pointer position as samples advance and gaps cross the guide", () => {
    const show = (times: number[]) => <EngineHero {...props} phase="running" history={times.map(n => ({
      at: new Date(n * 1000).toISOString(), download_bps: n * 1024, upload_bps: 17, links: {},
    }))} />;
    const { container, rerender } = render(show([1, 2, 3]));
    const plot = screen.getByRole("slider", { name: "Traffic history" });
    vi.spyOn(plot, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 600, 90));
    const reading = () => container.querySelector(".plot-readout")?.textContent;
    fireEvent.pointerMove(plot, { pointerType: "mouse", clientX: 583 });
    fireEvent.pointerMove(plot, { pointerType: "mouse", clientX: 579 });
    expect(reading()).toContain("1 KB/s");
    // The second move still selected sample 1. Its exact position matters
    // now that the end of the window is 3.5 seconds.
    rerender(show([1, 2, 3, 3.5]));
    expect(reading()).toContain("1 KB/s");
    rerender(show([1, 2, 3, 7]));
    expect(reading()).toBeUndefined();
    rerender(show([7, 8, 9]));
    expect(reading()).toContain("7 KB/s");
    fireEvent.pointerLeave(plot);
    rerender(show([8, 9, 10]));
    expect(reading()).toBeUndefined();
    expect(plot.getAttribute("aria-valuetext")).toContain("10 KB/s");
  });

  it("keeps a touch reading visible after lift and dismisses it when a swipe is cancelled", () => {
    const history = [1, 2, 3].map(n => ({ at: new Date(n * 1000).toISOString(), download_bps: n * 1024, upload_bps: 17, links: {} }));
    const { container } = render(<EngineHero {...props} phase="running" history={history} />);
    const plot = screen.getByRole("slider", { name: "Traffic history" });
    vi.spyOn(plot, "getBoundingClientRect").mockReturnValue(new DOMRect(10, 0, 600, 90));
    fireEvent.pointerDown(plot, { clientX: 600, pointerType: "touch" });
    fireEvent.pointerLeave(plot, { pointerType: "touch" });
    expect(container.querySelector(".plot-readout")?.textContent).toContain("2 KB/s");
    fireEvent.pointerCancel(plot, { pointerType: "touch" });
    expect(container.querySelector(".plot-readout")).toBeNull();
  });

  it.each([
    ["ipv6", "Reconnecting after an IPv6 change…"],
    ["dns", "Reconnecting after a DNS change…"],
    ["waiting", "Waiting for a selected link…"],
    ["retry", "Reconnection failed. Retrying soon…"],
  ] as const)("explains %s and keeps automatic recovery cancellable with no available links", (binding, message) => {
    const onToggle = vi.fn();
    render(<EngineHero {...props} phase="starting" links={[]} transitioning bindingRefresh={binding} onToggle={onToggle} />);
    expect(screen.getByText(message).getAttribute("aria-live")).toBe("polite");
    fireEvent.click(screen.getByRole("button", { name: "Cancel reconnection" }));
    expect(onToggle).toHaveBeenCalledTimes(1);
    expect(screen.queryByRole("button", { name: "Start network service" })).toBeNull();
  });

  it("lets a user cancel startup but locks an in-flight stop", () => {
    const { rerender } = render(<EngineHero {...props} phase="starting" transitioning />);
    expect((screen.getByRole("button", { name: "Cancel start" }) as HTMLButtonElement).disabled).toBe(false);
    rerender(<EngineHero {...props} phase="stopping" transitioning />);
    expect((screen.getByRole("button", { name: "Stopping" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("enables cleanup without a selected adapter and preserves normal startup failure actions", () => {
    const { rerender } = render(<EngineHero {...props} phase="failed" cleanupPending links={[]} />);
    expect(screen.getByText("Recovery needed")).toBeTruthy();
    const retry = screen.getByRole("button", { name: "Retry network cleanup" }) as HTMLButtonElement;
    expect(retry.disabled).toBe(false);
    expect(screen.queryByText("Enable a link to start")).toBeNull();
    rerender(<EngineHero {...props} phase="failed" />);
    expect(screen.getByRole("button", { name: "Start network service" })).toBeTruthy();
  });

  it("keeps a stale active connection stoppable and does not invent traffic", () => {
    const { rerender } = render(<EngineHero {...props} telemetryUnavailable />);
    expect((screen.getByRole("button", { name: "Start network service" }) as HTMLButtonElement).disabled).toBe(true);
    rerender(<EngineHero {...props} phase="running" telemetryUnavailable />);
    expect(screen.queryByText("0.0")).toBeNull();
    expect((screen.getByRole("button", { name: "Stop network service" }) as HTMLButtonElement).disabled).toBe(false);
  });
});

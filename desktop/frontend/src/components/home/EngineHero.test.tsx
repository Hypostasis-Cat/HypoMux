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
  download: 0,
  upload: 0,
  transitioning: false,
  onToggle: vi.fn(),
};

const options: ComponentProps<typeof SessionOptions> = {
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
  it("shows the proxy scope and locks mode changes while preserving stop and strategy edits", () => {
    const { rerender } = render(<><EngineHero {...props} /><SessionOptions {...options} /></>);
    const mode = screen.getByRole("combobox", { name: "Aggregation mode" }) as HTMLButtonElement;
    expect(mode.disabled).toBe(false);
    expect(mode.textContent).toContain("Local proxy");
    expect(screen.getByText(/Local proxy ports only/)).toBeTruthy();
    rerender(<><EngineHero {...props} phase="running" /><SessionOptions {...options} mode="tun" phase="running" /></>);
    expect(mode.disabled).toBe(true);
    expect(mode.textContent).toContain("TUN");
    expect(screen.queryByText(/Local proxy ports only/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop network service" })).toBeTruthy();
  });

  it("moves from the link diagram to real samples and lets the keyboard inspect either end", () => {
    const history = [1, 2, 3].map(n => ({ at: new Date(n * 1000).toISOString(), download_bps: n * 1024, upload_bps: 17, links: {} }));
    const { container } = render(<EngineHero {...props} phase="running" history={history} />);
    expect(container.querySelectorAll(".stack-port")).toHaveLength(1);
    expect(screen.queryByRole("slider")).toBeNull();
    fireEvent.click(screen.getByRole("button", { name: "Traffic history" }));
    const plot = screen.getByRole("slider", { name: "Traffic history" });
    expect(plot.getAttribute("aria-valuetext")).toContain("3 KB/s");
    fireEvent.keyDown(plot, { key: "ArrowLeft" });
    expect(plot.getAttribute("aria-valuetext")).toContain("2 KB/s");
    fireEvent.keyDown(plot, { key: "Home" });
    expect(plot.getAttribute("aria-valuetext")).toContain("1 KB/s");
    fireEvent.keyDown(plot, { key: "End" });
    expect(plot.getAttribute("aria-valuenow")).toBe("2");
    fireEvent.click(screen.getByRole("button", { name: "Hide history" }));
    expect(screen.queryByRole("slider")).toBeNull();
  });

  it("lets a user cancel startup but locks an in-flight stop", () => {
    const { rerender } = render(<EngineHero {...props} phase="starting" transitioning />);
    expect((screen.getByRole("button", { name: "Cancel start" }) as HTMLButtonElement).disabled).toBe(false);
    rerender(<EngineHero {...props} phase="stopping" transitioning />);
    expect((screen.getByRole("button", { name: "Stopping" }) as HTMLButtonElement).disabled).toBe(true);
  });

  it("keeps a stale active connection stoppable and does not invent traffic", () => {
    const { rerender } = render(<EngineHero {...props} telemetryUnavailable />);
    expect((screen.getByRole("button", { name: "Start network service" }) as HTMLButtonElement).disabled).toBe(true);
    rerender(<EngineHero {...props} phase="running" telemetryUnavailable />);
    expect(screen.queryByText("0.0")).toBeNull();
    expect((screen.getByRole("button", { name: "Stop network service" }) as HTMLButtonElement).disabled).toBe(false);
  });
});

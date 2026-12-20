// @vitest-environment jsdom

import { cleanup, render, screen } from "@testing-library/react";
import type { ComponentProps } from "react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { EngineHero } from "./EngineHero";

vi.mock("../../i18n/i18n", () => ({
  useI18n: () => ({ locale: "en", t: (key: string) => key }),
}));

const props: ComponentProps<typeof EngineHero> = {
  phase: "stopped",
  mode: "proxy",
  selectedCount: 1,
  download: 0,
  upload: 0,
  transitioning: false,
  weighted: false,
  socksPort: 10800,
  httpPort: 10801,
  systemProxyTakeover: false,
  onModeChange: vi.fn(),
  onWeightedChange: vi.fn(),
  onToggle: vi.fn(),
};

afterEach(cleanup);

describe("connection controls", () => {
  it("shows the proxy scope and locks mode changes while preserving stop and strategy edits", () => {
    const { rerender } = render(<EngineHero {...props} />);
    const mode = screen.getByRole("combobox", { name: "Aggregation mode" }) as HTMLButtonElement;
    expect(mode.disabled).toBe(false);
    expect(mode.textContent).toContain("Local proxy");
    expect(screen.getByText(/Local proxy ports only/)).toBeTruthy();
    rerender(<EngineHero {...props} mode="tun" phase="running" />);
    expect(mode.disabled).toBe(true);
    expect(mode.textContent).toContain("TUN");
    expect(screen.queryByText(/Local proxy ports only/)).toBeNull();
    expect(screen.getByRole("button", { name: "Stop network service" })).toBeTruthy();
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

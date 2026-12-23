// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { TitleBar } from "./TitleBar";

const host = vi.hoisted(() => ({
  isMaximised: vi.fn().mockResolvedValue(false), minimise: vi.fn(),
  toggleMaximise: vi.fn(), close: vi.fn(), flushPersistence: vi.fn(), supportsWindowDrag: () => false,
  flushBeforeClose: (flush: () => Promise<void>) => flush(),
}));
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => ({ flushPersistence: host.flushPersistence }) }));
vi.mock("../../platform/desktop", () => ({ desktopPlatform: host }));
vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
const events = vi.hoisted(() => ({
  subscriptions: new Map<string, () => Promise<void>>(),
  Emit: vi.fn().mockResolvedValue(false),
}));
vi.mock("@wailsio/runtime", () => ({ Events: {
  On: (name: string, fn: () => Promise<void>) => {
    events.subscriptions.set(name, fn);
    return () => events.subscriptions.delete(name);
  },
  Emit: events.Emit,
} }));
afterEach(() => { cleanup(); vi.clearAllMocks(); });

it("uses Windows caption order and only maximises on a bare drag strip double-click", async () => {
  const collapse = vi.fn();
  render(<TitleBar page="home" collapsed={false} onToggle={collapse} />);
  const controls = screen.getByRole("group", { name: "Window" }).querySelectorAll("button");
  expect([...controls].map(button => button.getAttribute("aria-label"))).toEqual(["Minimize", "Maximize", "Close"]);
  await act(async () => { fireEvent.click(controls[0]); });
  expect(host.minimise).toHaveBeenCalledOnce();
  fireEvent.doubleClick(controls[0]);
  expect(host.toggleMaximise).not.toHaveBeenCalled();
  host.isMaximised.mockResolvedValue(true);
  await act(async () => { fireEvent.click(controls[1]); });
  expect(host.toggleMaximise).toHaveBeenCalledOnce();
  expect(screen.getByRole("button", { name: "Restore" })).toBeTruthy();
  fireEvent.doubleClick(screen.getByRole("banner"));
  expect(host.toggleMaximise).toHaveBeenCalledTimes(2);
  await act(async () => { fireEvent.click(controls[2]); });
  expect(host.close).toHaveBeenCalledExactlyOnceWith(host.flushPersistence);
  fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
  expect(collapse).toHaveBeenCalledOnce();
});

it("acknowledges native close only after the in-flight appearance save finishes", async () => {
  let finish!: () => void;
  host.flushPersistence.mockReturnValueOnce(new Promise<void>(resolve => { finish = resolve; }));
  const bar = render(<TitleBar page="home" collapsed={false} onToggle={vi.fn()} />);
  let closing!: Promise<void>;
  await act(async () => {
    closing = events.subscriptions.get("hypomux:flush-appearance")!();
  });
  expect(host.flushPersistence).toHaveBeenCalledOnce();
  expect(events.Emit).not.toHaveBeenCalled();
  await act(async () => { finish(); await closing; });
  expect(events.Emit).toHaveBeenCalledExactlyOnceWith("hypomux:appearance-flushed", null);
  expect(host.close).not.toHaveBeenCalled();
  bar.unmount();
  expect(events.subscriptions.size).toBe(0);
});

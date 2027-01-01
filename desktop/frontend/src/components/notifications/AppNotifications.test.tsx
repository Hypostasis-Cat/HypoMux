// @vitest-environment jsdom

import { act, cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, describe, expect, it, vi } from "vitest";
import { AppNotificationCenter, AppNotificationProvider, useAppNotifications, type AppNotificationInput } from "./AppNotifications";
import { overlayOwnsKeyboard } from "../shell/useListShortcuts";
import { MotionModeContext } from "../../theme/motion";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));

const rawError = "stage=tun_data_path endpoint=http://www.msftconnecttest.com/connecttest.txt: curl: (28) Resolving timed out after 4007 milliseconds";
const failure = { title: "Operation incomplete", message: rawError, intent: "error", dedupeKey: "test-error" } as const;
const saved = { title: "Saved", timeout: 1000, intent: "success" } as const;

function setup() {
  vi.useFakeTimers();
  let notify!: (notice: AppNotificationInput) => void;
  function Sender() {
    notify = useAppNotifications().notify;
    return <button>Outside</button>;
  }
  render(<AppNotificationProvider><AppNotificationCenter /><Sender /></AppNotificationProvider>);
  return (notice: AppNotificationInput) => act(() => notify(notice));
}

const advance = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
const dismiss = () => fireEvent.click(screen.getByRole("button", { name: "Dismiss notification" }));
const toast = () => screen.getByRole("alertdialog");
const region = () => document.querySelector<HTMLElement>('[data-slot="toast-region"]')!;

describe("AppNotificationCenter", () => {
  afterEach(() => {
    cleanup();
    vi.restoreAllMocks();
    vi.useRealTimers();
    delete document.documentElement.dataset.motion;
  });

  it("uses the top-center HeroUI stack without blocking workspace shortcuts", () => {
    const send = setup();
    send(saved);
    expect(region().classList.contains("toast-region--top")).toBe(true);
    expect(toast().classList.contains("toast--success")).toBe(true);
    expect(overlayOwnsKeyboard()).toBe(false);
    send({ title: "Warning", intent: "warning" });
    send({ title: "Information" });
    expect(region().querySelectorAll("[data-slot=toast]")).toHaveLength(3);
    expect(region().querySelector("[data-frontmost=true]")?.textContent).toContain("Information");
    fireEvent.pointerEnter(region());
    expect(region().getAttribute("data-expanded")).toBe("true");
    fireEvent.pointerLeave(region());
    expect(region().getAttribute("data-expanded")).toBeNull();
  });

  it("bounds the backlog and only displays three across a burst", () => {
    document.documentElement.dataset.motion = "off";
    const send = setup();
    for (let i = 1; i <= 7; i++) send({ title: "Message " + i, timeout: 0 });
    expect(region().querySelectorAll("[data-slot=toast]")).toHaveLength(5);
    expect(region().querySelectorAll("[data-slot=toast]:not([data-hidden])")).toHaveLength(3);
    expect(screen.queryByText("Message 2")).toBeNull();
    expect(screen.getByText("Message 7")).toBeTruthy();
  });

  it("merges an error in place, preserves the new evidence and lets the reader copy it", () => {
    const send = setup();
    send(failure);
    const first = toast();
    expect(first.textContent).toContain("The operation timed out. Please try again.");
    expect(first.textContent).toContain("HM-E1001");
    expect(first.textContent).not.toContain("msftconnecttest");
    const latest = rawError + "\nrequest #2";
    send({ ...failure, message: latest });
    expect(toast()).toBe(first);
    expect(first.textContent).toContain("×2");
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    const dialog = screen.getByRole("dialog");
    expect(overlayOwnsKeyboard()).toBe(true);
    const evidence = within(dialog).getByRole("region", { name: "Details" });
    expect(evidence.hasAttribute("data-copyable")).toBe(true);
    expect(evidence.textContent).toContain(latest);
    fireEvent.click(within(dialog).getByRole("button", { name: "Close" }));
    expect(screen.queryByRole("dialog")).toBeNull();
  });

  it("does not let an exit or an older timer remove a new message with the same key", () => {
    const send = setup();
    send(saved);
    advance(700);
    send(saved);
    advance(400);
    expect(toast().textContent).toContain("×2");
    const first = toast();
    dismiss();
    expect(first.getAttribute("data-exiting")).toBe("true");
    send(saved);
    advance(400);
    expect(toast().textContent).toContain("Saved");
    expect(toast()).not.toBe(first);
    expect(toast().textContent).not.toContain("×2");
  });

  it.each(["reduced", "off"])("removes a toast immediately in %s mode", mode => {
    document.documentElement.dataset.motion = mode;
    const send = setup();
    send(saved);
    dismiss();
    expect(document.querySelector("[data-slot=toast]")).toBeNull();
  });

  it("honours motion changes while a toast is visible without restarting its timer", () => {
    vi.useFakeTimers();
    let notify!: (notice: AppNotificationInput) => void;
    function Center() {
      notify = useAppNotifications().notify;
      return <AppNotificationCenter />;
    }
    const app = (motion: "off" | "standard" | "reduced") => (
      <MotionModeContext.Provider value={motion}>
        <AppNotificationProvider><Center /></AppNotificationProvider>
      </MotionModeContext.Provider>
    );
    const view = render(app("off"));
    act(() => notify(saved));
    const first = toast();
    advance(600);
    view.rerender(app("standard"));
    expect(toast()).toBe(first);
    advance(410);
    expect(first.dataset.exiting).toBe("true");
    view.rerender(app("reduced"));
    expect(first.isConnected).toBe(false);
    act(() => notify(saved));
    const second = toast();
    view.rerender(app("off"));
    expect(toast()).toBe(second);
    dismiss();
    expect(second.isConnected).toBe(false);
  });

  it("pauses the timer across hover and keyboard focus and resumes with the remaining time", () => {
    const send = setup();
    send(saved);
    advance(600);
    fireEvent.pointerEnter(region());
    advance(5000);
    const close = screen.getByRole("button", { name: "Dismiss notification" });
    act(() => close.focus());
    fireEvent.pointerLeave(region());
    advance(5000);
    expect(toast().textContent).toContain("Saved");
    act(() => screen.getByText("Outside").focus());
    advance(399);
    expect(toast().textContent).toContain("Saved");
    advance(1);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("does not expire messages while the window is hidden", () => {
    const send = setup();
    send(saved);
    const hidden = vi.spyOn(document, "hidden", "get").mockReturnValue(true);
    fireEvent(document, new Event("visibilitychange"));
    advance(10000);
    expect(toast().textContent).toContain("Saved");
    hidden.mockReturnValue(false);
    fireEvent(document, new Event("visibilitychange"));
    advance(1400);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("preserves timers while reading details and can clear the entire queue", () => {
    const send = setup();
    send(saved);
    send(failure);
    fireEvent.click(screen.getByRole("button", { name: "Details" }));
    advance(10000);
    expect(screen.getByText("Saved")).toBeTruthy();
    fireEvent.click(screen.getByRole("button", { name: "Clear all" }));
    advance(400);
    expect(screen.queryByRole("dialog")).toBeNull();
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("keeps actions available and supports Escape on the focused toast", () => {
    const send = setup();
    send({ title: "Review changes", action: { label: "Review", onClick: vi.fn() } });
    advance(30000);
    fireEvent.keyDown(screen.getByRole("button", { name: "Review" }), { key: "Escape" });
    advance(400);
    expect(screen.queryByRole("alertdialog")).toBeNull();
  });

  it("consumes a retry once and keeps a new failure with the same key", () => {
    const send = setup();
    const retry = vi.fn(() => send({ ...failure, title: "Second failure" }));
    send({ ...failure, action: { label: "Retry", onClick: retry } });
    const button = screen.getByRole("button", { name: "Retry" });
    fireEvent.click(button);
    fireEvent.click(button);
    advance(400);
    expect(retry).toHaveBeenCalledOnce();
    expect(toast().textContent).toContain("Second failure");
    expect(toast().textContent).not.toContain("×2");
  });
});

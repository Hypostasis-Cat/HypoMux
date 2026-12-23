// @vitest-environment jsdom
import { act, cleanup, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { PageActivity } from "../components/shell/PageActivity";
import { ConnectionDuration, createDurationClock } from "./ConnectionDuration";

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
});

it("shares a single tick between visible durations and releases it when cached", async () => {
  vi.useFakeTimers();
  const intervals = vi.spyOn(window, "setInterval");
  const cleared = vi.spyOn(window, "clearInterval");
  try {
    vi.setSystemTime(new Date("2026-08-24T01:03:00Z"));
    type OnVisibility = (entries: Pick<IntersectionObserverEntry, "target" | "isIntersecting">[]) => void;
    const observers: OnVisibility[] = [];
    const disconnect = vi.fn();
    vi.stubGlobal("IntersectionObserver", class {
      constructor(callback: OnVisibility) { observers.push(callback); }
      observe() {}
      unobserve() {}
      disconnect = disconnect;
    });
    const clock = createDurationClock();
    const page = (active: boolean) => <PageActivity.Provider value={active}>
      <ConnectionDuration clock={clock} startedAt="2026-08-24T01:00:00Z" />
      <ConnectionDuration clock={clock} startedAt="2026-08-24T01:02:00Z" />
    </PageActivity.Provider>;
    const view = render(page(true));
    const clocks = intervals.mock.calls.flatMap((call, i) => call[1] === 1000 ? [intervals.mock.results[i].value] : []);
    expect(clocks).toHaveLength(1);
    expect(observers).toHaveLength(1);
    const first = screen.getByText("3:00");
    const second = screen.getByText("1:00");
    act(() => observers[0]([
      { target: first, isIntersecting: true }, { target: second, isIntersecting: false },
    ]));
    await act(async () => { await vi.advanceTimersByTimeAsync(1000); });
    expect(first.textContent).toBe("3:01");
    expect(second.textContent).toBe("1:00");
    view.rerender(page(false));
    expect(cleared).toHaveBeenCalledWith(clocks[0]);
    expect(disconnect).toHaveBeenCalledOnce();
    view.unmount();
  } finally {
    intervals.mockRestore();
    cleared.mockRestore();
    vi.useRealTimers();
  }
});

// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { LaunchOverlay } from "./LaunchOverlay";

beforeEach(() => { vi.useFakeTimers(); });
afterEach(() => { cleanup(); vi.useRealTimers(); delete document.documentElement.dataset.motion; });

it("covers the window and hides the titlebar icon until the window is ready", () => {
  const { container } = render(<LaunchOverlay ready={false} onEnter={() => {}} />);
  expect(container.querySelector(".launch-overlay")).not.toBeNull();
  expect(document.documentElement.dataset.launching).toBe("true");
  act(() => { vi.advanceTimersByTime(5000); });
  expect(container.querySelector(".launch-overlay")).not.toBeNull();
});

it("enters the app and always removes itself once ready, even when it cannot draw the mark", () => {
  // jsdom has no SVG geometry, which exercises the same quick path as reduced motion.
  const onEnter = vi.fn();
  const { container, rerender } = render(<LaunchOverlay ready={false} onEnter={onEnter} />);
  rerender(<LaunchOverlay ready onEnter={onEnter} />);
  expect(onEnter).toHaveBeenCalledTimes(1);
  act(() => { vi.advanceTimersByTime(200); });
  expect(container.querySelector(".launch-overlay")).toBeNull();
  expect(document.documentElement.dataset.launching).toBeUndefined();
});

it("skips the sequence when the motion preference is reduced", () => {
  document.documentElement.dataset.motion = "reduced";
  const onEnter = vi.fn();
  const { container } = render(<LaunchOverlay ready onEnter={onEnter} />);
  expect(onEnter).toHaveBeenCalledTimes(1);
  act(() => { vi.advanceTimersByTime(200); });
  expect(container.querySelector(".launch-overlay")).toBeNull();
});

it("hands the logo to the caption only after the mark, not just the background, has finished", async () => {
  const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "animate");
  const moves: { element: HTMLElement; keyframes: Keyframe[]; finish: () => void; cancel: ReturnType<typeof vi.fn> }[] = [];
  Object.defineProperty(HTMLElement.prototype, "animate", {
    configurable: true,
    value(this: HTMLElement, keyframes: Keyframe[]) {
      const cancel = vi.fn();
      const finished = new Promise<void>(finish => moves.push({ element: this, keyframes, finish, cancel }));
      return { cancel, finished };
    },
  });
  try {
    const onEnter = vi.fn();
    const launch = (ready: boolean) => <><img className="product-mark" alt="" /><LaunchOverlay ready={ready} onEnter={onEnter} /></>;
    const view = render(launch(false));
    const bounds = (name: string, x: number, y: number, size: number) =>
      vi.spyOn(view.container.querySelector(name)!, "getBoundingClientRect")
        .mockReturnValue({ x, y, width: size, height: size } as DOMRect);
    bounds(".launch-mark", 361, 261, 78);
    bounds(".product-mark", 21, 7, 26);
    view.rerender(launch(true));
    const [mark, backdrop] = moves;
    expect(mark.element.className).toBe("launch-mark");
    expect(mark.keyframes[1].transform).toContain("translate(-340px, -254px)");
    expect(mark.keyframes[1].opacity).toBeUndefined();
    expect(backdrop.element.className).toBe("launch-backdrop");
    await act(async () => backdrop.finish());
    expect(document.documentElement.dataset.launching).toBe("true");
    expect(view.container.querySelector(".launch-mark")).toBe(mark.element);
    await act(async () => mark.finish());
    expect(document.documentElement.dataset.launching).toBeUndefined();
    expect(view.container.querySelector(".launch-overlay")).toBeNull();
    expect(onEnter).toHaveBeenCalledTimes(1);
    expect(mark.cancel).toHaveBeenCalledOnce();
  } finally {
    if (original) Object.defineProperty(HTMLElement.prototype, "animate", original);
    else Reflect.deleteProperty(HTMLElement.prototype, "animate");
  }
});

it("leaves no delay or launch flag when effects are off", () => {
  document.documentElement.dataset.motion = "off";
  const onEnter = vi.fn();
  const { container } = render(<LaunchOverlay ready onEnter={onEnter} />);
  expect(onEnter).toHaveBeenCalledOnce();
  expect(container.querySelector(".launch-overlay")).toBeNull();
  expect(document.documentElement.dataset.launching).toBeUndefined();
});

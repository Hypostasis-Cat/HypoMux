// @vitest-environment jsdom
import { act, cleanup, render } from "@testing-library/react";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { MotionModeContext } from "../../theme/motion";
import { PageActivity } from "../shell/PageActivity";
import { NoticeTransition } from "./NoticeTransition";

const original = Object.getOwnPropertyDescriptor(HTMLElement.prototype, "animate");
const animate = vi.fn((_frames: Keyframe[]) => ({
  cancel: vi.fn(), reverse: vi.fn(), onfinish: null as (() => void) | null,
}));

beforeEach(() => {
  animate.mockClear();
  Object.defineProperty(HTMLElement.prototype, "animate", { configurable: true, value: animate });
});
afterEach(() => {
  cleanup();
  if (original) Object.defineProperty(HTMLElement.prototype, "animate", original);
  else Reflect.deleteProperty(HTMLElement.prototype, "animate");
});

function notices(show: boolean, mode: "standard" | "off" | "reduced" = "standard", active = true) {
  return <PageActivity.Provider value={active}>
    <MotionModeContext.Provider value={mode}>
      <NoticeTransition>{show && <button>Retry</button>}</NoticeTransition>
    </MotionModeContext.Provider>
  </PageActivity.Provider>;
}

it("keeps exiting content inert and reverses in place if it returns before the exit ends", () => {
  const view = render(notices(true));
  const button = view.getByRole("button");
  expect(animate).not.toHaveBeenCalled();
  view.rerender(notices(false));
  expect(button.isConnected).toBe(true);
  expect(button.closest("[inert][aria-hidden=true]")).not.toBeNull();
  const exit = animate.mock.results[0].value;
  view.rerender(notices(true));
  expect(view.getByRole("button")).toBe(button);
  expect(button.closest("[inert]")).toBeNull();
  expect(exit.reverse).toHaveBeenCalledOnce();
  expect(animate).toHaveBeenCalledOnce();
  act(() => exit.onfinish());
  expect(button.isConnected).toBe(true);
  view.rerender(notices(false));
  act(() => animate.mock.results[1].value.onfinish());
  expect(button.isConnected).toBe(false);
});

it("only fades in reduced mode and cancels an ongoing exit when motion is disabled", () => {
  const view = render(notices(false, "reduced"));
  view.rerender(notices(true, "reduced"));
  expect(animate.mock.calls[0][0]).toEqual([{ opacity: 0 }, { opacity: 1 }]);
  const enter = animate.mock.results[0].value;
  view.rerender(notices(false, "reduced"));
  expect(enter.reverse).toHaveBeenCalledOnce();
  view.rerender(notices(false, "off"));
  expect(enter.cancel).toHaveBeenCalled();
  expect(view.container.childElementCount).toBe(0);
});

it("does not animate or leave empty slots on hidden pages or with motion off", () => {
  const view = render(notices(false));
  view.rerender(notices(true, "off"));
  view.rerender(notices(false, "off"));
  view.rerender(notices(true, "standard", false));
  view.rerender(notices(false, "standard", false));
  expect(animate).not.toHaveBeenCalled();
  expect(view.container.childElementCount).toBe(0);
});

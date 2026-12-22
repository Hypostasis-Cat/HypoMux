// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { MotionProvider } from "./MotionProvider";
import { effectiveMotion, prefersReducedMotion, useMotionMode } from "./motion";
import { SelectionHighlight } from "../components/ui/SelectionHighlight";
import { useCardGlowField } from "../components/material/useCardGlowField";

const appearance = vi.hoisted(() => ({ motion: "standard" }));
vi.mock("./appearance.store", () => ({ useAppearance: () => ({ settings: appearance }) }));

afterEach(() => {
  cleanup();
  vi.unstubAllGlobals();
  appearance.motion = "standard";
  delete document.documentElement.dataset.motion;
});

it("honours the more restrictive of system and app settings", () => {
  for (const reduced of [false, true]) {
    expect(effectiveMotion("standard", reduced)).toBe(reduced ? "reduced" : "standard");
    expect(effectiveMotion("reduced", reduced)).toBe("reduced");
    expect(effectiveMotion("off", reduced)).toBe("off");
  }
  document.documentElement.dataset.motion = "off";
  expect(prefersReducedMotion()).toBe(true);
});

it("clears the card under a stationary pointer as soon as motion is reduced", async () => {
  const media = Object.assign(new EventTarget(), { matches: false });
  vi.stubGlobal("matchMedia", vi.fn((query: string) => query.includes("prefers-reduced-motion")
    ? media : { matches: query.includes("pointer: fine") }));
  function Card() {
    useCardGlowField();
    return <div className="hm-card">Card</div>;
  }
  render(<MotionProvider><Card /></MotionProvider>);
  const card = screen.getByText("Card");
  vi.spyOn(card, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, 100, 100));
  fireEvent.pointerMove(card, { pointerType: "mouse", clientX: 10, clientY: 12 });
  await waitFor(() => expect(card.classList.contains("is-glow-source")).toBe(true));
  act(() => {
    media.matches = true;
    media.dispatchEvent(new Event("change"));
  });
  expect(card.classList.contains("is-glow-lit")).toBe(false);
  expect(card.style.getPropertyValue("--hm-card-light-strength")).toBe("");
});

it("cancels spatial motion when the OS preference changes without remounting focused controls", () => {
  const media = Object.assign(new EventTarget(), { matches: false });
  vi.stubGlobal("matchMedia", vi.fn(() => media));
  const remove = vi.spyOn(media, "removeEventListener");
  function Example() {
    const mode = useMotionMode();
    const [draft, setDraft] = useState("unsaved");
    return <><output>{mode}</output>
      <input value={draft} onChange={event => setDraft(event.target.value)} />
      <SelectionHighlight className="selected" id="sample" />
    </>;
  }
  const mount = () => <MotionProvider><Example /></MotionProvider>;
  const view = render(mount());
  const field = screen.getByRole("textbox");
  field.focus();
  expect(screen.getByText("standard")).toBeTruthy();
  const change = (matches: boolean) => act(() => {
    media.matches = matches;
    media.dispatchEvent(new Event("change"));
  });
  const marker = view.container.querySelector(".selected");
  change(true);
  expect(screen.getByText("reduced")).toBeTruthy();
  expect(view.container.querySelector(".selected")).not.toBe(marker);
  expect(document.activeElement).toBe(field);
  appearance.motion = "off";
  view.rerender(mount());
  change(false);
  expect(screen.getByText("off")).toBeTruthy();
  appearance.motion = "standard";
  view.rerender(mount());
  expect(screen.getByText("standard")).toBeTruthy();
  expect(screen.getByRole("textbox")).toBe(field);
  expect(document.activeElement).toBe(field);
  view.unmount();
  expect(remove).toHaveBeenCalledWith("change", expect.any(Function));
});

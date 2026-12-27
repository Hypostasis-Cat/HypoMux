// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen, waitFor } from "@testing-library/react";
import { useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { MotionProvider } from "./MotionProvider";
import { effectiveMotion, prefersReducedMotion, useMotionMode } from "./motion";
import { SelectionHighlight } from "../components/ui/SelectionHighlight";
import { useCardGlowField } from "../components/material/useCardGlowField";
import { CardLight } from "../components/ui/Surfaces";

const appearance = vi.hoisted(() => ({ motion: "standard", cardGlow: true }));
vi.mock("./appearance.store", () => ({ useAppearance: () => ({ settings: appearance }) }));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  appearance.motion = "standard";
  appearance.cardGlow = true;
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

function setupCard(width = 100) {
  const reduced = Object.assign(new EventTarget(), { matches: false });
  const forced = Object.assign(new EventTarget(), { matches: false });
  vi.stubGlobal("matchMedia", vi.fn((query: string) => query.includes("prefers-reduced-motion")
    ? reduced : query.includes("forced-colors") ? forced : { matches: query.includes("pointer: fine") }));
  const context = {
    setTransform: vi.fn(), resetTransform: vi.fn(), createRadialGradient: () => ({ addColorStop: vi.fn() }),
    fillRect: vi.fn(), createPattern: vi.fn(() => ({})),
    clearRect: vi.fn(), beginPath: vi.fn(), roundRect: vi.fn(), fill: vi.fn(), stroke: vi.fn(),
  };
  vi.spyOn(HTMLCanvasElement.prototype, "getContext").mockReturnValue(context as unknown as CanvasRenderingContext2D);
  function Card({ page }: { page: string }) {
    useCardGlowField(page);
    return <div className="hm-card" style={{ borderTopLeftRadius: 12 }}>Card<CardLight /></div>;
  }
  const mount = (page: string) => <MotionProvider><Card page={page} /></MotionProvider>;
  const view = render(mount("home"));
  const card = screen.getByText("Card");
  vi.spyOn(card, "getBoundingClientRect").mockReturnValue(new DOMRect(0, 0, width, 100));
  const move = (pointerType = "mouse") => fireEvent.pointerMove(card, { pointerType, clientX: 10, clientY: 12 });
  const canvas = () => card.querySelector("canvas");
  const light = async () => {
    move();
    await waitFor(() => expect(canvas()).toBeTruthy());
    return canvas()!;
  };
  return { reduced, forced, context, canvas, light, move, navigate: () => view.rerender(mount("health")) };
}

it("skips neighbouring card measurements in the interior of a large panel", async () => {
  const { canvas } = setupCard(900);
  const card = screen.getByText("Card");
  vi.mocked(card.getBoundingClientRect).mockReturnValue(new DOMRect(0, 0, 900, 700));
  const other = render(<div className="hm-card">Neighbour<CardLight /></div>);
  const measure = vi.spyOn(other.getByText("Neighbour"), "getBoundingClientRect");
  fireEvent.pointerMove(card, { pointerType: "mouse", clientX: 430, clientY: 325 });
  await waitFor(() => expect(canvas()).toBeTruthy());
  expect(measure).not.toHaveBeenCalled();
  fireEvent.pointerMove(card, { pointerType: "mouse", clientX: 885, clientY: 325 });
  await waitFor(() => expect(measure).toHaveBeenCalled());
});

it("clears the card under a stationary pointer as soon as motion is reduced", async () => {
  const { light, canvas, reduced } = setupCard();
  const patch = await light();
  const layer = patch.parentElement!;
  expect(layer.style.opacity).toBe("1");
  act(() => {
    reduced.matches = true;
    reduced.dispatchEvent(new Event("change"));
  });
  expect(canvas()).toBeNull();
  expect(patch.width).toBe(0);
  expect(layer.style.opacity).toBe("");
});

it("only allocates a bounded patch on demand and reuses it until the fade finishes", async () => {
  vi.stubGlobal("devicePixelRatio", 3);
  const { context, canvas, light, move } = setupCard(600);
  move("touch");
  await new Promise(requestAnimationFrame);
  expect(canvas()).toBeNull();
  const patch = await light();
  expect(patch.width).toBe(720);
  expect(patch.height).toBe(204);
  expect(context.setTransform).toHaveBeenCalledWith(2, 0, 0, 2, 0, -334);
  expect(context.roundRect).toHaveBeenCalledWith(169.5, 167.5, 601, 101, 12);
  fireEvent.pointerLeave(document);
  expect(await light()).toBe(patch);
  await waitFor(() => expect(context.stroke).toHaveBeenCalledTimes(2));
  expect(context.createPattern).toHaveBeenCalledTimes(1);
  fireEvent.pointerLeave(document);
  await waitFor(() => expect(canvas()).toBeNull());
  expect(patch.width).toBe(0);
  await light();
  expect(context.createPattern).toHaveBeenCalledTimes(2);
});

it("shares the diffuse fill between nearby cards and drops both patches when glow is disabled", async () => {
  const { context, light, navigate } = setupCard();
  const neighbour = render(<div className="hm-card">Nearby<CardLight /></div>).getByText("Nearby");
  vi.spyOn(neighbour, "getBoundingClientRect").mockReturnValue(new DOMRect(110, 0, 100, 100));
  const source = await light();
  const reflection = neighbour.querySelector("canvas")!;
  expect(reflection).toBeTruthy();
  expect(context.createPattern).toHaveBeenCalledTimes(1);
  expect(context.fill).toHaveBeenCalledTimes(2);
  expect(Number(reflection.parentElement!.style.opacity)).toBeLessThan(1);
  appearance.cardGlow = false;
  navigate();
  expect(source.width).toBe(0);
  expect(reflection.width).toBe(0);
  fireEvent.pointerMove(neighbour, { pointerType: "mouse", clientX: 130, clientY: 12 });
  await new Promise(requestAnimationFrame);
  expect(neighbour.querySelector("canvas")).toBeNull();
});

it("releases light buffers immediately on navigation, hiding the window or changing contrast", async () => {
  vi.stubGlobal("devicePixelRatio", 1.25);
  const { canvas, light, navigate, forced } = setupCard();
  expect((await light()).width).toBe(128);
  navigate();
  expect(canvas()).toBeNull();
  await light();
  fireEvent(document, new Event("visibilitychange"));
  expect(canvas()).toBeNull();
  await light();
  forced.matches = true;
  forced.dispatchEvent(new Event("change"));
  expect(canvas()).toBeNull();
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

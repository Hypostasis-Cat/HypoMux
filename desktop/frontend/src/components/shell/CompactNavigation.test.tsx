// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CompactNavigation, pageOrder, type AppPage } from "./CompactNavigation";
import { MotionModeContext } from "../../theme/motion";
import type { MotionMode } from "../../theme/appearance.types";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
const animate = vi.hoisted(() => vi.fn((_node: Element, _frames: Record<string, number[]>) => ({ cancel: vi.fn() })));
vi.mock("motion/react", async importOriginal => ({ ...await importOriginal<typeof import("motion/react")>(), animate }));
const update = vi.hoisted(() => vi.fn());
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => ({ settings: { mode: "system" }, resolvedMode: "light", update }) }));
afterEach(cleanup);

it("exposes the network workspaces and marks the current destination", () => {
  const nav = vi.fn();
  render(<CompactNavigation page="blocked-domains" onPageChange={nav} />);
  for (const [group, labels] of [
    ["Network", ["Aggregate", "Cloud Gateway", "Connections"]], ["Traffic control", ["Policies", "Routing"]],
    ["Utilities", ["Tools", "Diagnostics"]], ["Application", ["Settings", "About"]],
  ] as const) {
    const buttons = within(screen.getByRole("group", { name: group })).getAllByRole("button");
    expect(buttons.map(button => button.getAttribute("aria-label"))).toEqual(labels);
    buttons.forEach(button => fireEvent.click(button));
  }
  expect(nav.mock.calls.flat()).toEqual(pageOrder.filter(id => !["blocked-domains", "appearance"].includes(id)));
  expect(screen.getByRole("button", { name: "Settings" }).getAttribute("aria-current")).toBe("page");
  expect(screen.queryByRole("button", { name: /assistant/i })).toBeNull();
  fireEvent.keyDown(window, { key: "7", ctrlKey: true });
  expect(nav).toHaveBeenLastCalledWith("policy");
});

it("describes the live status without changing the name of the navigation button", () => {
  const show = (enginePhase?: "running" | "degraded") =>
    <CompactNavigation page="gateway" collapsed enginePhase={enginePhase} onPageChange={() => {}} />;
  const view = render(show("running"));
  const home = screen.getByRole("button", { name: "Aggregate", description: "Running" });
  expect(home.querySelector(".nav-live-dot")?.getAttribute("data-state")).toBe("running");
  view.rerender(show("degraded"));
  expect(screen.getByRole("button", { name: "Aggregate", description: "Degraded" })).toBe(home);
  view.rerender(show());
  expect(home.querySelector(".nav-live-dot")).toBeNull();
  expect(home.hasAttribute("aria-describedby")).toBe(false);
});

it.each([true, false])("keeps the gateway on Ctrl+8 and Connections on Ctrl+2 (collapsed=%s)", collapsed => {
  const navigate = vi.fn();
  render(<CompactNavigation page="gateway" collapsed={collapsed} onPageChange={navigate} />);
  const gateway = screen.getByRole("button", { name: "Cloud Gateway", current: "page" });
  expect(gateway.getAttribute("aria-keyshortcuts")).toBe("Control+8");
  expect(pageOrder.slice(0, 3)).toEqual(["home", "gateway", "connections"]);
  fireEvent.keyDown(window, { key: "8", ctrlKey: true });
  fireEvent.keyDown(window, { key: "2", ctrlKey: true });
  expect(navigate.mock.calls).toEqual([["gateway"], ["connections"]]);
});

it("moves one highlight, limits long jumps and cancels both effects on interruption", () => {
  const show = (page: AppPage, mode: MotionMode = "standard", collapsed = false) => (
    <MotionModeContext.Provider value={mode}>
      <CompactNavigation page={page} collapsed={collapsed} onPageChange={() => {}} />
    </MotionModeContext.Provider>
  );
  animate.mockClear();
  const view = render(show("home"));
  const row = (name: string, y: number) => {
    const button = screen.getByRole("button", { name });
    vi.spyOn(button, "getBoundingClientRect").mockReturnValue(new DOMRect(0, y, 160, 42));
    return button;
  };
  const home = row("Aggregate", 80);
  const gateway = row("Cloud Gateway", 127);
  const about = row("About", 620);
  gateway.focus();
  view.rerender(show("gateway"));
  expect(animate.mock.calls[0][0]).toBe(gateway.querySelector(".nav-lens"));
  expect(animate.mock.calls[0][1].y).toEqual([-47, 0]);
  expect(animate.mock.calls[1][0]).toBe(gateway.querySelector("svg"));
  view.rerender(show("gateway", "standard", true));
  expect(animate).toHaveBeenCalledTimes(2);
  view.rerender(show("about"));
  expect(animate.mock.calls[2][0]).toBe(about.querySelector(".nav-lens"));
  expect(Math.abs(animate.mock.calls[2][1].y[0])).toBeLessThan(42);
  view.rerender(show("home"));
  expect(animate.mock.calls[4][1].y[0]).toBeGreaterThan(0);
  expect(view.container.querySelectorAll(".nav-lens")).toHaveLength(1);
  expect(home.querySelector(".nav-lens")).toBeTruthy();

  view.rerender(show("home", "reduced"));
  for (const playback of animate.mock.results) expect(playback.value.cancel).toHaveBeenCalledOnce();
  view.rerender(show("gateway", "reduced"));
  view.rerender(show("about", "off"));
  view.rerender(show("about", "standard"));
  expect(animate).toHaveBeenCalledTimes(6);
  expect(about.querySelector(".nav-lens")).toBeTruthy();
  expect(document.activeElement).toBe(gateway);
});

it("moves focus separately from activation and leaves shortcuts to open dialogs", () => {
  const nav = vi.fn();
  const view = render(<CompactNavigation page="routing" onPageChange={nav} />);
  const routing = screen.getByRole("button", { name: "Routing" });
  routing.focus();
  fireEvent.keyDown(routing, { key: "ArrowLeft" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Policies" }));
  fireEvent.keyDown(document.activeElement!, { key: "ArrowUp" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Connections" }));
  expect(nav).not.toHaveBeenCalled();
  fireEvent.keyDown(window, { key: "4", ctrlKey: true });
  expect(nav).toHaveBeenCalledWith("tools");
  view.rerender(<><CompactNavigation page="tools" onPageChange={nav} /><div aria-modal="true" /></>);
  fireEvent.keyDown(window, { key: ",", ctrlKey: true });
  expect(nav).toHaveBeenCalledTimes(1);
});

it.each(["dialog", "alertdialog", "menu", "listbox"])("keeps page shortcuts out of a %s and resumes when it closes", role => {
  const navigate = vi.fn();
  const view = render(<><CompactNavigation page="routing" onPageChange={navigate} /><div role={role} /></>);
  fireEvent.keyDown(window, { key: "2", ctrlKey: true });
  expect(navigate).not.toHaveBeenCalled();
  view.rerender(<><CompactNavigation page="routing" onPageChange={navigate} /><div role={role} hidden /></>);
  fireEvent.keyDown(window, { key: "2", ctrlKey: true, keyCode: 229 });
  expect(navigate).not.toHaveBeenCalled();
  fireEvent.keyDown(window, { key: "2", ctrlKey: true });
  expect(navigate).toHaveBeenCalledWith("connections");
});

it("keeps About accessible in either layout and skips hidden theme controls on End", () => {
  const navigate = vi.fn();
  const view = render(<CompactNavigation page="about" onPageChange={navigate} />);
  const about = screen.getByRole("button", { name: "About" });
  expect(about.getAttribute("aria-current")).toBe("page");
  fireEvent.keyDown(screen.getByRole("button", { name: "Aggregate" }), { key: "End" });
  expect(document.activeElement).toBe(about);
  fireEvent.keyDown(window, { key: "6", ctrlKey: true });
  expect(navigate).toHaveBeenCalledWith("about");
  expect(screen.getByRole("radio", { name: "Use system theme" }).getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByRole("radio", { name: "Switch to dark mode" }));
  expect(update).toHaveBeenCalledWith({ mode: "dark" });
  view.rerender(<CompactNavigation page="settings" onPageChange={navigate} collapsed />);
  expect(screen.getByRole("button", { name: "About" })).toBe(about);
  fireEvent.click(about);
  expect(navigate).toHaveBeenCalledTimes(2);
  fireEvent.keyDown(about, { key: "End" });
  expect(document.activeElement).toBe(screen.getByRole("button", { name: "Switch to dark mode" }));
});

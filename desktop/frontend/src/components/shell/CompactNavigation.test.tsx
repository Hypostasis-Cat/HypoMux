// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CompactNavigation } from "./CompactNavigation";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
const update = vi.hoisted(() => vi.fn());
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => ({ settings: { mode: "system" }, resolvedMode: "light", update }) }));
afterEach(cleanup);

it("exposes the network workspaces and marks the current destination", () => {
  const nav = vi.fn();
  render(<CompactNavigation page="blocked-domains" onPageChange={nav} />);
  for (const name of ["Aggregate", "Policies", "Connections", "Routing", "Tools", "Diagnostics", "Settings"]) {
    fireEvent.click(screen.getByRole("button", { name }));
  }
  expect(nav.mock.calls.flat()).toEqual(["home", "policy", "connections", "routing", "tools", "health", "settings"]);
  expect(screen.getByRole("button", { name: "Settings" }).getAttribute("aria-current")).toBe("page");
  expect(screen.queryByRole("button", { name: /assistant/i })).toBeNull();
  fireEvent.keyDown(window, { key: "7", ctrlKey: true });
  expect(nav).toHaveBeenLastCalledWith("policy");
});

it("moves focus separately from activation and leaves shortcuts to open dialogs", () => {
  const nav = vi.fn();
  const view = render(<CompactNavigation page="routing" onPageChange={nav} />);
  const routing = screen.getByRole("button", { name: "Routing" });
  routing.focus();
  fireEvent.keyDown(routing, { key: "ArrowLeft" });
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

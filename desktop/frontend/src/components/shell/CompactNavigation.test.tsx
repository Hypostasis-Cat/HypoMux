// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { CompactNavigation } from "./CompactNavigation";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../../theme/appearance.store", () => ({ useAppearance: () => ({ resolvedMode: "light", update: vi.fn() }) }));
afterEach(cleanup);

it("exposes the network workspaces and marks the current destination", () => {
  const nav = vi.fn();
  render(<CompactNavigation page="blocked-domains" onPageChange={nav} />);
  for (const name of ["Aggregate", "Connections", "Routing", "Tools", "Diagnostics", "Settings"]) {
    fireEvent.click(screen.getByRole("button", { name }));
  }
  expect(nav.mock.calls.flat()).toEqual(["home", "connections", "routing", "tools", "health", "settings"]);
  expect(screen.getByRole("button", { name: "Settings" }).getAttribute("aria-current")).toBe("page");
  expect(screen.queryByRole("button", { name: /assistant/i })).toBeNull();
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

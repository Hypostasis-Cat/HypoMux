// @vitest-environment jsdom
import { act, cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { TitleBar } from "./TitleBar";

const host = vi.hoisted(() => ({
  isMaximised: vi.fn().mockResolvedValue(false), minimise: vi.fn(),
  toggleMaximise: vi.fn(), close: vi.fn(), supportsWindowDrag: () => false,
}));
vi.mock("../../platform/desktop", () => ({ desktopPlatform: host }));
vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("@wailsio/runtime", () => ({ Events: { On: () => () => {} } }));
afterEach(cleanup);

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
  fireEvent.click(controls[2]);
  expect(host.close).toHaveBeenCalledOnce();
  fireEvent.click(screen.getByRole("button", { name: "Collapse sidebar" }));
  expect(collapse).toHaveBeenCalledOnce();
});

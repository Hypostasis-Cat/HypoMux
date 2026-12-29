// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, within } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { AutomationPreferences } from "./AutomationPreferences";

afterEach(cleanup);

type Props = ComponentProps<typeof AutomationPreferences>;
const setup = (settings: Partial<Props["settings"]>, overrides: Partial<Omit<Props, "settings" | "patchAndSave">> = {}) => {
  const save = vi.fn();
  render(<AutomationPreferences settings={settings as Props["settings"]} patchAndSave={save}
    text={(_, en) => en} loading={false} loadFailed={false} saving={false} {...overrides} />);
  return save;
};

it("changes exactly one CLI permission at a time", () => {
  const save = setup({ disable_cli_nat: true });
  const nat = screen.getByRole("switch", { name: "Detect NAT type" }) as HTMLInputElement;
  expect(nat.checked).toBe(false);
  fireEvent.click(nat);
  expect(save).toHaveBeenCalledWith({ disable_cli_nat: false });
  fireEvent.click(screen.getByRole("switch", { name: "Start and stop the hotspot" }));
  expect(save).toHaveBeenLastCalledWith({ disable_cli_hotspot: true });
});

it("disabling all automation retains the individual choices", () => {
  const save = setup({ disable_external_control: true, disable_cli_nat: true });
  expect(screen.getByRole("group", { name: "Actions the CLI can request", description: /restore your previous choices/ })).toBeTruthy();
  const rows = screen.getAllByRole("switch") as HTMLInputElement[];
  expect(rows).toHaveLength(6);
  expect(rows.slice(1).every(row => row.disabled && !row.checked)).toBe(true);
  fireEvent.click(rows[0]);
  expect(save.mock.calls).toEqual([[{ disable_external_control: false }]]);
});

it("labels the five CLI permissions separately from external access in Chinese", () => {
  setup({}, { text: zh => zh });
  const permissions = screen.getByRole("group", { name: "CLI 可申请的操作", description: /每次申请都需要你在本机确认/ });
  expect(within(permissions).getAllByRole("switch")).toHaveLength(5);
  expect(permissions.contains(screen.getByRole("switch", { name: "允许外部工具连接" }))).toBe(false);
});

it.each(["loading", "loadFailed"] as const)("does not show default permissions when %s", state => {
  setup({}, { [state]: true });
  expect(screen.queryAllByRole("switch")).toHaveLength(0);
  expect(screen.getByRole("group", { name: "Actions the CLI can request",
    description: state === "loading" ? /Loading permissions/ : /Could not load permissions/ })).toBeTruthy();
});

// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import type { ComponentProps } from "react";
import { AutomationPreferences } from "./AutomationPreferences";

afterEach(cleanup);

type Props = ComponentProps<typeof AutomationPreferences>;
const setup = (settings: Partial<Props["settings"]>) => {
  const save = vi.fn();
  render(<AutomationPreferences settings={settings as Props["settings"]} patchAndSave={save}
    text={(_, en) => en} loading={false} loadFailed={false} saving={false} />);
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
  const rows = screen.getAllByRole("switch") as HTMLInputElement[];
  expect(rows).toHaveLength(6);
  expect(rows.slice(1).every(row => row.disabled && !row.checked)).toBe(true);
  fireEvent.click(rows[0]);
  expect(save.mock.calls).toEqual([[{ disable_external_control: false }]]);
});

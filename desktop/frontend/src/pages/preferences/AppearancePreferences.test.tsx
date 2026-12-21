// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { SurfaceProvider } from "../../components/ui/Surfaces";
import { defaultAppearance } from "../../theme/appearance.presets";
import type { AppearanceSettings } from "../../theme/appearance.types";
import { AppearancePreferences } from "./AppearancePreferences";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../../platform/services", () => ({ appServices: {} }));

const text = (_zh: string, en: string) => en;
const changed = vi.fn();

function Editor({ start = defaultAppearance }: { start?: AppearanceSettings }) {
  const [appearance, setAppearance] = useState(start);
  const backgroundInput = useRef<HTMLInputElement>(null);
  return (
    <SurfaceProvider settings={appearance}>
      <AppearancePreferences appearance={{
        appearance, backgroundInput, text, t: key => key, notify: vi.fn(),
        appearancePersistenceError: undefined,
        persistenceState: "idle", retryPersistence: vi.fn(),
        updateAppearance: patch => {
          changed(patch);
          setAppearance(current => ({ ...current, ...patch }));
        },
      }} />
    </SurfaceProvider>
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

async function show(name: string) {
  fireEvent.click(screen.getByRole("tab", { name }));
  return within(await screen.findByRole("tabpanel", { name }));
}

it("uses independent HeroUI surfaces and applies the chosen backdrop to a real dialog", async () => {
  render(<Editor />);
  const panel = await show("Surfaces");
  const stage = screen.getByRole("region", { name: /Interactive preview/ });
  // HeroUI removes its inner SurfaceContext for a transparent Card, replacing the node.
  const card = () => within(stage).getByText("Throughput").closest("section");
  expect(stage.classList.contains("surface--default")).toBe(true);
  expect(card()?.classList.contains("card--default")).toBe(true);
  expect(card()?.classList.contains("hm-card")).toBe(true);

  const workspace = within(panel.getByRole("radiogroup", { name: "Workspace surface" }));
  const cards = within(panel.getByRole("radiogroup", { name: "Card surface" }));
  fireEvent.click(workspace.getByRole("radio", { name: "Tertiary" }));
  fireEvent.click(cards.getByRole("radio", { name: "Secondary" }));
  await waitFor(() => expect(stage.classList.contains("surface--tertiary")).toBe(true));
  expect(card()?.classList.contains("card--secondary")).toBe(true);
  fireEvent.click(cards.getByRole("radio", { name: "Clear" }));
  await waitFor(() => expect(card()?.classList.contains("card--transparent")).toBe(true));

  fireEvent.click(panel.getByRole("radio", { name: "Dim" }));
  fireEvent.click(panel.getByRole("button", { name: "Preview modal" }));
  const dialog = await screen.findByRole("dialog", { name: "Modal preview" });
  expect(dialog.closest(".modal__backdrop--opaque")).not.toBeNull();
  fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
});

it("undoes and redoes complete changes and discards redo after a different edit", async () => {
  render(<Editor />);
  const press = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  const isDark = () => screen.getByRole("radio", { name: "Dark" }).getAttribute("aria-checked") === "true";
  fireEvent.click(screen.getByRole("radio", { name: "Dark" }));
  await waitFor(() => expect(isDark()).toBe(true));
  press("Reset all");
  expect(isDark()).toBe(false);
  press("Undo");
  expect(isDark()).toBe(true);
  press("Redo");
  expect(isDark()).toBe(false);
  press("Undo");
  press("Shuffle theme");
  expect(isDark()).toBe(true);
  expect(screen.getByRole("button", { name: "Redo" }).hasAttribute("disabled")).toBe(true);
  expect(screen.queryByRole("button", { name: "Default Theme" })).toBeNull();
});

it("only affects example data when operating the live preview", async () => {
  render(<Editor />);
  const preview = within(screen.getByRole("region", { name: /Interactive preview/ }));
  expect(preview.getByText("86.4")).toBeTruthy();
  fireEvent.click(preview.getByRole("switch", { name: "Preview Wi-Fi" }));
  expect(preview.getByText("52.1")).toBeTruthy();
  fireEvent.click(screen.getByRole("radio", { name: "Components" }));
  fireEvent.click(await preview.findByRole("button", { name: "Disconnect" }));
  expect(preview.getByText("Offline")).toBeTruthy();
  expect(changed).not.toHaveBeenCalled();
});

it("shows just the background controls relevant to the active source", async () => {
  render(<Editor />);
  const panel = await show("Background");
  expect(panel.getByRole("button", { name: "Default background" }).getAttribute("aria-pressed")).toBe("true");
  expect(panel.queryByRole("slider", { name: "Blur" })).toBeNull();
  fireEvent.click(panel.getByRole("button", { name: "Lilac & mint" }));
  expect(panel.getByRole("slider", { name: "Blur" })).toBeTruthy();
  expect(panel.getByRole("slider", { name: "Contrast" })).toBeTruthy();
  fireEvent.click(panel.getByRole("button", { name: "Gradient" }));
  expect(panel.queryByRole("slider", { name: "Blur" })).toBeNull();
  expect(panel.getByRole("button", { name: "Start" })).toBeTruthy();
  expect(panel.getByRole("slider", { name: "Angle" })).toBeTruthy();
  fireEvent.click(panel.getByRole("button", { name: "Default background" }));
  expect(changed).toHaveBeenLastCalledWith({ backgroundSource: "system" });
});

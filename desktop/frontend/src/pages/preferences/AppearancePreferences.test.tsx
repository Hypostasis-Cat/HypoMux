// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { SurfaceProvider } from "../../components/ui/Surfaces";
import { defaultAppearance } from "../../theme/appearance.presets";
import { MotionModeContext } from "../../theme/motion";
import { themeOptions, themePatch } from "../../theme/palette";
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
        appearance, resolvedMode: appearance.mode === "dark" ? "dark" : "light", backgroundInput, text, t: key => key, notify: vi.fn(),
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

it("explains a system motion override without replacing the saved motion or glow choice", async () => {
  const editor = (mode: "reduced" | "standard") => <MotionModeContext.Provider value={mode}><Editor /></MotionModeContext.Provider>;
  const { rerender } = render(editor("reduced"));
  const display = await show("Layout & motion");
  expect(display.getByText(/System motion settings/).getAttribute("role")).toBe("status");
  expect(display.getByRole("radio", { name: "Full" }).getAttribute("aria-checked")).toBe("true");
  const glow = display.getByRole<HTMLInputElement>("switch", { name: "Card glow" });
  expect(glow.disabled).toBe(true);
  expect(glow.checked).toBe(true);
  rerender(editor("standard"));
  expect(display.queryByText(/System motion settings/)).toBeNull();
  expect(glow.disabled).toBe(false);
  expect(changed).not.toHaveBeenCalled();
});

it("shows six paired palettes and treats each preset as one undoable edit", async () => {
  const start = {
    ...defaultAppearance, mode: "dark", workspaceSurface: "secondary", cardSurface: "tertiary",
    backgroundSource: "local", localBackgroundUrl: "wallpaper", customAccent: "#0a4d5d", motion: "off",
  } as const;
  render(<Editor start={start} />);
  const group = screen.getByRole("radiogroup", { name: "Built-in themes" });
  const swatches = within(group);
  expect(swatches.getAllByRole("radio")).toHaveLength(6);
  expect(group.querySelectorAll(".theme-pair .color-swatch")).toHaveLength(12);
  for (const theme of [...themeOptions.slice(1), themeOptions[0]]) {
    const radio = swatches.getByRole<HTMLInputElement>("radio", { name: theme.en });
    fireEvent.click(radio);
    expect(radio.checked).toBe(true);
    expect(changed).toHaveBeenLastCalledWith(themePatch(theme));
    expect(group.querySelectorAll("input:checked")).toHaveLength(1);
  }
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  expect(changed).toHaveBeenLastCalledWith(themePatch(themeOptions.at(-1)!));
  expect(swatches.getByRole<HTMLInputElement>("radio", { name: "Graphite" }).checked).toBe(true);
  expect(screen.getByRole("radio", { name: "Dark" }).getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByRole("button", { name: "Redo" }));
  expect(changed).toHaveBeenLastCalledWith(themePatch(themeOptions[0]));
  expect(swatches.getByRole<HTMLInputElement>("radio", { name: "Sky" }).checked).toBe(true);
});

it("keeps a custom palette intact until a theme is explicitly chosen", () => {
  render(<Editor start={{ ...defaultAppearance, accentPreset: "custom", customAccent: "#6c4381" }} />);
  const themes = screen.getByRole("radiogroup", { name: "Built-in themes" });
  expect(themes.querySelector("input:checked")).toBeNull();
  expect(themes.textContent).toContain("Custom colours");
  fireEvent.click(within(themes).getByRole("radio", { name: "Jade" }));
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  expect(themes.querySelector("input:checked")).toBeNull();
  expect(changed).toHaveBeenLastCalledWith(expect.objectContaining({ accentPreset: "custom" }));
  expect(changed.mock.calls.at(-1)?.[0]).not.toHaveProperty("customAccent");
  expect(screen.getByRole("button", { name: "Custom accent color" }).textContent).toContain("#6C4381");
});

it("opens both color editors in dark mode and closes them with Escape without changing the theme", async () => {
  render(<Editor start={{ ...defaultAppearance, mode: "dark" }} />);
  for (const name of ["Custom accent color", "Upload color"]) {
    const trigger = screen.getByRole("button", { name });
    fireEvent.click(trigger);
    const input = await screen.findByRole<HTMLInputElement>("textbox", { name: "Hex color" });
    expect(input.value.toUpperCase()).toContain(trigger.textContent!.trim().slice(1));
    expect(screen.queryByLabelText("Accent swatches") !== null).toBe(name === "Custom accent color");
    fireEvent.keyDown(input, { key: "Escape", code: "Escape" });
    await waitFor(() => expect(screen.queryByRole("textbox", { name: "Hex color" })).toBeNull());
  }
  expect(changed).not.toHaveBeenCalled();
});

it("applies window and card shortcuts together without changing the dialog or wallpaper", async () => {
  const start = { ...defaultAppearance, accentPreset: "purple", dialogBackdrop: "opaque", mode: "dark",
    backgroundSource: "local", localBackgroundUrl: "wallpaper", motion: "off" } as const;
  render(<Editor start={start} />);
  const panel = await show("Surfaces");
  const pairs = within(panel.getByRole("group", { name: "Quick combinations" }));
  const click = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  expect(pairs.getByRole("button", { name: "Simple" }).getAttribute("aria-pressed")).toBe("true");
  click("Lift cards");
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "secondary", cardSurface: "default" });
  const window = within(panel.getByRole("radiogroup", { name: "Window surface" }));
  expect(window.getByRole<HTMLInputElement>("radio", { name: "Lighter" }).checked).toBe(true);
  click("Blend in");
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "transparent", cardSurface: "transparent" });
  click("Undo");
  expect(pairs.getByRole("button", { name: "Lift cards" }).getAttribute("aria-pressed")).toBe("true");
  click("Reset surfaces");
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "default", cardSurface: "default", dialogBackdrop: "blur" });
  click("Undo");
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "secondary", cardSurface: "default", dialogBackdrop: "opaque" });
  expect(pairs.getByRole("button", { name: "Lift cards" }).getAttribute("aria-pressed")).toBe("true");
  expect(screen.getByRole("radio", { name: "Dark" }).getAttribute("aria-checked")).toBe("true");
  fireEvent.click(screen.getByRole("radio", { name: "Light" }));
  expect(window.getByRole<HTMLInputElement>("radio", { name: "Darker" }).checked).toBe(true);
});

it("compares all three backdrops in-place without closing the preview or losing focus", async () => {
  render(<Editor />);
  const panel = await show("Surfaces");
  fireEvent.click(panel.getByRole("button", { name: "Preview modal" }));
  const dialog = await screen.findByRole("dialog");
  for (const [name, variant] of [["Clear", "transparent"], ["Dim", "opaque"], ["Blur", "blur"]]) {
    const button = within(dialog).getByRole("radio", { name });
    button.focus();
    fireEvent.click(button);
    await waitFor(() => expect(dialog.closest(".modal__backdrop--" + variant)).not.toBeNull());
    expect(screen.getByRole("dialog")).toBe(dialog);
    expect(document.activeElement).toBe(button);
  }
  fireEvent.click(within(dialog).getByRole("button", { name: "Done" }));
  await waitFor(() => expect(screen.queryByRole("dialog")).toBeNull());
  const backdrops = panel.getByRole("radiogroup", { name: "Modal backdrop" });
  expect(within(backdrops).getByRole("radio", { name: "Blur" }).getAttribute("aria-checked")).toBe("true");
});

it("uses independent HeroUI surfaces and applies the chosen backdrop to a real dialog", async () => {
  render(<Editor />);
  const panel = await show("Surfaces");
  const stage = screen.getByRole("region", { name: /Interactive preview/ });
  // HeroUI removes its inner SurfaceContext for a transparent Card, replacing the node.
  const card = () => within(stage).getByText("Throughput").closest("section");
  expect(stage.classList.contains("surface--default")).toBe(true);
  expect(card()?.classList.contains("card--default")).toBe(true);
  expect(card()?.classList.contains("hm-card")).toBe(true);

  const workspace = within(panel.getByRole("radiogroup", { name: "Window surface" }));
  const cards = within(panel.getByRole("radiogroup", { name: "Card surface" }));
  fireEvent.click(workspace.getByRole("radio", { name: "Darkest" }));
  fireEvent.click(cards.getByRole("radio", { name: "Darker" }));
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

it("offers only supported HeroUI samples and preserves unrelated choices through undo, redo and reset", async () => {
  render(<Editor start={{ ...defaultAppearance, accentPreset: "purple", backgroundSource: "builtin", builtinBackground: "soft-bloom" }} />);
  const panel = await show("Surfaces");
  expect(panel.queryByRole("switch")).toBeNull();
  expect(panel.queryByRole("slider")).toBeNull();
  expect(panel.getAllByRole("radiogroup")).toHaveLength(3);
  const press = (name: string) => fireEvent.click(screen.getByRole("button", { name }));
  const windowGroup = within(panel.getByRole("radiogroup", { name: "Window surface" }));
  const cardGroup = within(panel.getByRole("radiogroup", { name: "Card surface" }));
  const backdrop = within(panel.getByRole("radiogroup", { name: "Modal backdrop" }));
  expect(backdrop.getAllByRole("radio").map(item => item.getAttribute("aria-label"))).toEqual(["Dim", "Blur", "Clear"]);
  const variants = ["default", "secondary", "tertiary", "transparent"];
  for (const [label, component] of [["Window surface", "surface"], ["Card surface", "card"]]) {
    const group = panel.getByRole("radiogroup", { name: label });
    expect(within(group).getAllByRole("radio")).toHaveLength(4);
    for (const variant of variants) {
      expect(group.querySelector(".surface-swatch." + component + "--" + variant)).not.toBeNull();
    }
  }
  const active = (name: string) => windowGroup.getByRole<HTMLInputElement>("radio", { name }).checked;
  expect(active("Default")).toBe(true);
  fireEvent.click(windowGroup.getByRole("radio", { name: "Darkest" }));
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "tertiary" });
  fireEvent.click(cardGroup.getByRole("radio", { name: "Darker" }));
  fireEvent.click(windowGroup.getByRole("radio", { name: "Clear" }));
  expect(active("Clear")).toBe(true);
  press("Undo");
  expect(active("Darkest")).toBe(true);
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "tertiary" });
  expect(cardGroup.getByRole<HTMLInputElement>("radio", { name: "Darker" }).checked).toBe(true);
  press("Redo");
  expect(active("Clear")).toBe(true);
  expect(changed).toHaveBeenLastCalledWith({ workspaceSurface: "transparent" });
  press("Reset surfaces");
  expect(active("Default")).toBe(true);
  expect(changed.mock.calls.at(-1)?.[0]).not.toHaveProperty("material");
  const display = await show("Layout & motion");
  expect(display.getByRole("switch", { name: "Card glow" })).toBeTruthy();
  expect(display.getByRole("switch", { name: "Field borders" })).toBeTruthy();
});

it.each([["Dim", "opaque"], ["Blur", "blur"], ["Clear", "transparent"]])("renders the %s backdrop in the live modal", async (name, variant) => {
  render(<Editor />);
  const panel = await show("Surfaces");
  const group = within(panel.getByRole("radiogroup", { name: "Modal backdrop" }));
  fireEvent.click(group.getByRole("radio", { name }));
  fireEvent.click(panel.getByRole("button", { name: "Preview modal" }));
  const dialog = await screen.findByRole("dialog", { name: "Modal preview" });
  expect(dialog.closest(".modal__backdrop--" + variant)).not.toBeNull();
});

it("opens the image picker once and leaves the current background alone on cancel", async () => {
  render(<Editor />);
  const panel = await show("Background");
  const picker = panel.getByLabelText<HTMLInputElement>("settings_background_image_choose");
  expect(picker.type).toBe("file");
  expect(picker.hidden).toBe(true);
  expect(picker.accept).toContain("image/webp");
  const open = vi.spyOn(picker, "click").mockImplementation(() => {});
  fireEvent.click(panel.getByRole("button", { name: "Local image" }));
  expect(open).toHaveBeenCalledOnce();
  fireEvent.change(picker, { target: { files: [] } });
  expect(changed).not.toHaveBeenCalled();
  expect(panel.getByRole("button", { name: "Default background" }).getAttribute("aria-pressed")).toBe("true");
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

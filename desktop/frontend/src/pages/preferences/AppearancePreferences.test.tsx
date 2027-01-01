// @vitest-environment jsdom
import { cleanup, fireEvent, render, screen, waitFor, within } from "@testing-library/react";
import { useRef, useState } from "react";
import { afterEach, expect, it, vi } from "vitest";
import { defaultAppearance } from "../../theme/appearance.presets";
import { MotionModeContext } from "../../theme/motion";
import { themeOptions, themePatch } from "../../theme/palette";
import { interfaceStyles, type AppearanceSettings } from "../../theme/appearance.types";
import { AppearancePreferences } from "./AppearancePreferences";

vi.mock("../../i18n/i18n", () => ({ useI18n: () => ({ locale: "en" }) }));
vi.mock("../../platform/services", () => ({ appServices: {} }));

const text = (_zh: string, en: string) => en;
const changed = vi.fn();

function Editor({ start = defaultAppearance, materialFallback = false }: { start?: AppearanceSettings; materialFallback?: boolean }) {
  const [appearance, setAppearance] = useState(start);
  const backgroundInput = useRef<HTMLInputElement>(null);
  return (
    <AppearancePreferences appearance={{
      appearance, resolvedMode: appearance.mode === "dark" ? "dark" : "light", backgroundInput, text, materialFallback, fixedBlur: false, t: key => key, notify: vi.fn(),
      appearancePersistenceError: undefined,
      persistenceState: "idle", retryPersistence: vi.fn(),
      updateAppearance: patch => {
        changed(patch);
        setAppearance(current => ({ ...current, ...patch }));
      },
    }} />
  );
}

afterEach(() => {
  cleanup();
  vi.clearAllMocks();
});

it("offers all six toast positions and lets the user undo or reset a change", async () => {
  render(<Editor />);
  const trigger = () => screen.getByRole("button", { name: /Notification position/ });
  expect(trigger().textContent).toContain("Top center");
  fireEvent.click(trigger());
  const list = within(await screen.findByRole("listbox"));
  expect(list.getAllByRole("option").map(option => option.textContent)).toEqual([
    "Top left", "Top center", "Top right", "Bottom left", "Bottom center", "Bottom right",
  ]);
  fireEvent.click(list.getByRole("option", { name: "Bottom right" }));
  await waitFor(() => expect(trigger().textContent).toContain("Bottom right"));
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  expect(trigger().textContent).toContain("Top center");
  fireEvent.click(screen.getByRole("button", { name: "Redo" }));
  expect(trigger().textContent).toContain("Bottom right");
  fireEvent.click(screen.getByRole("button", { name: "Reset all" }));
  expect(trigger().textContent).toContain("Top center");
});

it("explains a system motion override without replacing the saved preference", () => {
  const editor = (mode: "reduced" | "standard") => <MotionModeContext.Provider value={mode}><Editor /></MotionModeContext.Provider>;
  const { rerender } = render(editor("reduced"));
  expect(screen.getByText(/System motion settings/).getAttribute("role")).toBe("status");
  expect(screen.getByRole("radio", { name: "Full" }).getAttribute("aria-checked")).toBe("true");
  rerender(editor("standard"));
  expect(screen.queryByText(/System motion settings/)).toBeNull();
  expect(changed).not.toHaveBeenCalled();
});

it("shows six paired palettes and treats each preset as one undoable edit", async () => {
  const start = {
    ...defaultAppearance, mode: "dark", interfaceStyle: "glass",
    backgroundSource: "local", localBackgroundUrl: "wallpaper", customAccent: "#0a4d5d", motion: "off",
  } as const;
  render(<Editor start={start} />);
  const group = screen.getByRole("radiogroup", { name: "Color palette" });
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
  const themes = screen.getByRole("radiogroup", { name: "Color palette" });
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

it("uses one style choice and keeps the wallpaper, palette and mode through undo and redo", () => {
  const start = { ...defaultAppearance, accentPreset: "purple", mode: "dark",
    backgroundSource: "local", localBackgroundUrl: "wallpaper", motion: "off" } as const;
  render(<Editor start={start} />);
  const group = within(screen.getByRole("radiogroup", { name: "Window style" }));
  const options = group.getAllByRole<HTMLInputElement>("radio");
  expect(options.map(item => item.value)).toEqual(interfaceStyles);
  expect(screen.queryByRole("tab")).toBeNull();
  expect(screen.queryByRole("button", { name: "Preview modal" })).toBeNull();
  expect(screen.queryByRole("button", { name: "Shuffle theme" })).toBeNull();
  for (const option of options.slice(1)) {
    fireEvent.click(option);
    expect(changed).toHaveBeenLastCalledWith({ interfaceStyle: option.value });
    expect(option.checked).toBe(true);
    expect(screen.getByRole<HTMLInputElement>("slider", { name: "Transparency" }).value).toBe("80");
    expect(screen.queryByRole("slider", { name: "Blur" }) !== null).toBe(option.value !== "mica");
    expect(screen.queryByRole("slider", { name: "Overlay" })).toBeNull();
    const image = screen.queryByRole("button", { name: "Local image" });
    if (option.value === "glass") expect(image?.getAttribute("aria-pressed")).toBe("true");
    else expect(image).toBeNull();
  }
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  expect(changed).toHaveBeenLastCalledWith({ interfaceStyle: "acrylic" });
  fireEvent.click(screen.getByRole("button", { name: "Redo" }));
  expect(changed).toHaveBeenLastCalledWith({ interfaceStyle: "glass" });
  expect(screen.getByRole("radio", { name: "Dark" }).getAttribute("aria-checked")).toBe("true");
});

it("keeps independent blur levels and resets to opaque white", () => {
  render(<Editor start={{ ...defaultAppearance, interfaceStyle: "acrylic", acrylicBlur: 37, glassBlur: 12 }} />);
  const blur = () => screen.getByRole<HTMLInputElement>("slider", { name: "Blur" });
  expect(blur().value).toBe("37");
  expect(blur().min).toBe("0");
  expect(blur().max).toBe("96");
  fireEvent.click(screen.getByRole("radio", { name: "Gaussian blur" }));
  expect(blur().value).toBe("12");
  fireEvent.click(screen.getByRole("button", { name: "Undo" }));
  expect(blur().value).toBe("37");
  fireEvent.click(screen.getByRole("button", { name: "Reset all" }));
  expect(screen.getByRole<HTMLInputElement>("radio", { name: "Opaque" }).checked).toBe(true);
  expect(screen.queryByRole("slider", { name: "Transparency" })).toBeNull();
  expect(screen.queryByRole("slider", { name: "Blur" })).toBeNull();
});

it("shows the Gaussian fallback and offers an adjustable wallpaper when Windows declines a material", () => {
  const start = { ...defaultAppearance, interfaceStyle: "mica" } as const;
  render(<Editor start={start} materialFallback />);
  expect(screen.getByRole<HTMLInputElement>("radio", { name: "Mica" }).checked).toBe(true);
  expect(screen.getByText(/material is unavailable/)).toBeTruthy();
  expect(screen.getByRole<HTMLInputElement>("slider", { name: "Blur" }).value).toBe(String(start.glassBlur));
  expect(screen.getByRole("button", { name: "Local image" })).toBeTruthy();
  expect(changed).not.toHaveBeenCalled();
});

it("opens the image picker once and leaves the current background alone on cancel", async () => {
  render(<Editor start={{ ...defaultAppearance, interfaceStyle: "glass" }} />);
  const panel = screen;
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
  fireEvent.click(screen.getByRole("radio", { name: "Jade" }));
  expect(isDark()).toBe(true);
  expect(screen.getByRole("button", { name: "Redo" }).hasAttribute("disabled")).toBe(true);
  expect(screen.queryByRole("button", { name: "Default Theme" })).toBeNull();
});

it("shows just the background controls relevant to the active source", async () => {
  render(<Editor start={{ ...defaultAppearance, interfaceStyle: "default" }} />);
  const panel = screen;
  expect(panel.getByRole("button", { name: "Default background" }).getAttribute("aria-pressed")).toBe("true");
  expect(panel.queryByRole("slider", { name: "Transparency" })).toBeNull();
  expect(panel.queryByRole("slider", { name: "Blur" })).toBeNull();
  fireEvent.click(panel.getByRole("button", { name: "Lilac & mint" }));
  expect(panel.getByRole("slider", { name: "Overlay" })).toBeTruthy();
  expect(panel.queryByRole("slider", { name: "Contrast" })).toBeNull();
  fireEvent.click(panel.getByRole("button", { name: "Gradient" }));
  expect(panel.queryByRole("slider", { name: "Blur" })).toBeNull();
  expect(panel.getByRole("button", { name: "Start" })).toBeTruthy();
  expect(panel.getByRole("slider", { name: "Angle" })).toBeTruthy();
  fireEvent.click(panel.getByRole("button", { name: "Default background" }));
  expect(changed).toHaveBeenLastCalledWith({ backgroundSource: "system" });
});

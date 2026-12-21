import type { ComponentProps } from "react";
import type { Modal, Surface } from "@heroui/react";

export type SurfaceStyle = NonNullable<ComponentProps<typeof Surface>["variant"]>;
export type BackdropStyle = NonNullable<ComponentProps<typeof Modal.Backdrop>["variant"]>;
export type AppearanceMode = "system" | "light" | "dark";
export type ResolvedAppearance = "light" | "dark";
export type WindowMaterial = "mica" | "solid";
export type AccentPreset = "system" | "hypomux" | "cyan" | "purple" | "orange" | "green" | "rose" | "custom";
export type BackgroundSource = "system" | "builtin" | "local" | "solid" | "gradient";
export type BackgroundScale = "cover" | "contain" | "fill";
export type BackgroundAlignment = "center" | "top" | "bottom" | "left" | "right";
export type InterfaceFont = "inter" | "system" | "deng" | "serif";
export type InterfaceDensity = "compact" | "standard" | "comfortable";
export type MotionMode = "off" | "reduced" | "standard";

export type AppearanceSettings = {
  schemaVersion: number;
  // Opaque identifier preserved when reading and writing older desktop profiles.
  presetId: string;
  mode: AppearanceMode;
  material: WindowMaterial;
  accentPreset: AccentPreset;
  customAccent: string;
  uploadColor: string;
  baseChroma: number;
  fontFamily: InterfaceFont;
  formRadius: number;
  cardGlow: boolean;
  cardSurface: SurfaceStyle;
  workspaceSurface: SurfaceStyle;
  dialogBackdrop: BackdropStyle;
  fieldOutline: boolean;
  monospaceNumbers: boolean;
  chartFill: number;
  backgroundSource: BackgroundSource;
  builtinBackground: "soft-dots" | "soft-bloom";
  localBackgroundUrl?: string;
  solidBackground: string;
  gradientBackground: string;
  backgroundBrightness: number;
  backgroundSaturation: number;
  backgroundContrast: number;
  backgroundOverlay: number;
  backgroundBlur: number;
  backgroundScale: BackgroundScale;
  backgroundAlignment: BackgroundAlignment;
  panelOpacity: number;
  panelBlur: number;
  density: InterfaceDensity;
  radius: number;
  motion: MotionMode;
};

export interface AppearancePersistence {
  load(): Promise<(AppearanceSettings & { localBackgroundUnavailable?: boolean }) | null>;
  save(settings: AppearanceSettings): Promise<void>;
}

export type NativeAppearanceResult = {
  applied: boolean;
  fallback: boolean;
  reason?: string;
};

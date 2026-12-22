import type { ComponentProps } from "react";
import type { AlertDialog, Card, Modal, Surface } from "@heroui/react";

// Settings must be supported by both consumers, including confirmation dialogs.
export type SurfaceStyle = NonNullable<ComponentProps<typeof Surface>["variant"] & ComponentProps<typeof Card>["variant"]>;
export type BackdropStyle = NonNullable<ComponentProps<typeof Modal.Backdrop>["variant"] & ComponentProps<typeof AlertDialog.Backdrop>["variant"]>;
export const surfaceVariants = ["default", "secondary", "tertiary", "transparent"] as const satisfies readonly SurfaceStyle[];
export const backdropVariants = ["opaque", "blur", "transparent"] as const satisfies readonly BackdropStyle[];
export type AppearanceMode = "system" | "light" | "dark";
export type ResolvedAppearance = "light" | "dark";
export type AccentPreset =
  | "hypomux" | "purple" | "jade" | "clay" | "camellia" | "graphite" | "custom"
  | "system" | "cyan" | "orange" | "green" | "rose"; // Saved profiles from earlier versions.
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

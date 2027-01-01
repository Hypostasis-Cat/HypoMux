export const interfaceStyles = ["default", "mica", "acrylic", "glass"] as const;
export type InterfaceStyle = typeof interfaceStyles[number];
export type WindowMaterial = "solid" | "mica" | "acrylic";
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
export const notificationPlacements = ["top start", "top", "top end", "bottom start", "bottom", "bottom end"] as const;
export type NotificationPlacement = typeof notificationPlacements[number];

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
  interfaceStyle: InterfaceStyle;
  glassTransparency: number;
  acrylicBlur: number;
  glassBlur: number;
  fieldOutline: boolean;
  monospaceNumbers: boolean;
  chartFill: number;
  backgroundSource: BackgroundSource;
  builtinBackground: "dawn" | "soft-dots" | "soft-bloom";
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
  notificationPlacement: NotificationPlacement;
};

export interface AppearancePersistence {
  load(): Promise<(AppearanceSettings & { localBackgroundUnavailable?: boolean }) | null>;
  save(settings: AppearanceSettings): Promise<void>;
}

export type NativeAppearanceResult = {
  applied: boolean;
  fallback: boolean;
  fixedBlur?: boolean;
  reason?: string;
};

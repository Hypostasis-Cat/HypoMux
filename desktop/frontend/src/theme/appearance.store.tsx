import { createContext, useContext, useEffect, useLayoutEffect, useMemo, useRef, useState, type PropsWithChildren } from "react";
import { desktopPlatform } from "../platform/desktop";
import { appearancePersistence, loadLegacyBrowserAppearance } from "./background.service";
import { accentColours, defaultAppearance, resolveAccent, validHex } from "./appearance.presets";
import { appearanceColors, themeOptions, themePatch, workspaceTint } from "./palette";
import { builtinBackgroundSizes, localPhotoURL } from "./wallpaper";
import type {
  AppearanceSettings,
  NativeAppearanceResult,
  ResolvedAppearance,
} from "./appearance.types";

type AppearanceContextValue = {
  settings: AppearanceSettings;
  resolvedMode: ResolvedAppearance;
  accent: string;
  /** @deprecated Use the document theme and accent variables for rendering. */
  fluentTheme: Readonly<{ mode: ResolvedAppearance; accent: string }>;
  nativeResult: NativeAppearanceResult;
  backgroundUnavailable: boolean;
  persistenceError?: string;
  persistenceState: "loading" | "idle" | "saving" | "saved";
  retryPersistence: () => void;
  flushPersistence: () => Promise<void>;
  update: (patch: Partial<AppearanceSettings>) => void;
};

const AppearanceContext = createContext<AppearanceContextValue | null>(null);

const getSystemMode = (): ResolvedAppearance =>
  window.matchMedia?.("(prefers-color-scheme: dark)").matches ? "dark" : "light";

const clamp = (value: number, minimum: number, maximum: number) =>
  Math.min(maximum, Math.max(minimum, Number.isFinite(value) ? value : minimum));

const migrateAppearance = (value: Partial<AppearanceSettings>): Partial<AppearanceSettings> => {
  // In schema v2, 10px was the fixed default. Preserve explicitly chosen radii.
  const radius = (value.schemaVersion ?? 0) < 3 && value.radius === 10 ? 8 : value.radius;
  return { ...value, localBackgroundUrl: localPhotoURL(value.localBackgroundUrl),
    ...(radius === undefined ? {} : { radius }), schemaVersion: 3 };
};

const normaliseAppearance = (value: AppearanceSettings): AppearanceSettings => ({
  ...value,
  schemaVersion: 3,
  mode: ["light", "dark", "system"].includes(value.mode) ? value.mode : defaultAppearance.mode,
  backgroundSource: (value.backgroundSource === "local" && typeof value.localBackgroundUrl === "string" && value.localBackgroundUrl) ||
    ["builtin", "gradient", "solid"].includes(value.backgroundSource) ? value.backgroundSource : "system",
  backgroundScale: ["cover", "contain", "fill"].includes(value.backgroundScale) ? value.backgroundScale : "cover",
  backgroundAlignment: ["center", "top", "bottom", "left", "right"].includes(value.backgroundAlignment) ? value.backgroundAlignment : "center",
  gradientBackground: typeof value.gradientBackground === "string" && /^linear-gradient\(\s*\d{1,3}deg(?:,\s*#[a-f\d]{6}(?:\s+\d{1,3}%)?){2,3}\)$/i.test(value.gradientBackground)
    ? value.gradientBackground : defaultAppearance.gradientBackground,
  builtinBackground: value.builtinBackground === "soft-bloom" ? "soft-bloom" : "soft-dots",
  material: value.material === "solid" ? "solid" : "mica",
  motion: ["standard", "reduced", "off"].includes(value.motion) ? value.motion : defaultAppearance.motion,
  density: ["standard", "compact", "comfortable"].includes(value.density) ? value.density : defaultAppearance.density,
  accentPreset: value.accentPreset === "custom" ||
    (typeof value.accentPreset === "string" && Object.prototype.hasOwnProperty.call(accentColours, value.accentPreset))
    ? value.accentPreset : defaultAppearance.accentPreset,
  cardGlow: typeof value.cardGlow === "boolean" ? value.cardGlow : defaultAppearance.cardGlow,
  fieldOutline: typeof value.fieldOutline === "boolean" ? value.fieldOutline : defaultAppearance.fieldOutline,
  monospaceNumbers: typeof value.monospaceNumbers === "boolean" ? value.monospaceNumbers : defaultAppearance.monospaceNumbers,
  presetId: typeof value.presetId === "string" ? value.presetId : defaultAppearance.presetId,
  panelOpacity: clamp(value.panelOpacity, 0, 100),
  panelBlur: clamp(value.panelBlur, 0, 40),
  radius: clamp(value.radius, 0, 24),
  backgroundBlur: clamp(value.backgroundBlur, 0, 36),
  backgroundBrightness: clamp(value.backgroundBrightness, 30, 170),
  backgroundContrast: clamp(value.backgroundContrast, 30, 170),
  backgroundSaturation: clamp(value.backgroundSaturation, 0, 200),
  backgroundOverlay: clamp(value.backgroundOverlay, 0, 90),
  chartFill: clamp(value.chartFill, 0, 100),
  baseChroma: clamp(value.baseChroma, 0, 100),
  formRadius: clamp(value.formRadius, 0, 20),
  workspaceSurface: ["default", "secondary", "tertiary", "transparent"].includes(value.workspaceSurface) ? value.workspaceSurface : "default",
  cardSurface: ["default", "secondary", "tertiary", "transparent"].includes(value.cardSurface) ? value.cardSurface : "default",
  dialogBackdrop: ["opaque", "blur", "transparent"].includes(value.dialogBackdrop) ? value.dialogBackdrop : "blur",
  fontFamily: ["inter", "system", "deng", "serif"].includes(value.fontFamily) ? value.fontFamily : "inter",
  solidBackground: validHex(value.solidBackground) ? value.solidBackground : defaultAppearance.solidBackground,
  uploadColor: validHex(value.uploadColor) ? value.uploadColor : defaultAppearance.uploadColor,
  customAccent: validHex(value.customAccent) ? value.customAccent : defaultAppearance.customAccent,
});

function resolveAppearance(saved: AppearanceSettings | null, edits: Partial<AppearanceSettings> = {}): AppearanceSettings {
  const initial = { ...defaultAppearance, ...(saved && migrateAppearance(saved)) };
  if (import.meta.env.DEV) {
    const query = new URLSearchParams(window.location.search);
    const preset = themeOptions.find(theme => theme.id === query.get("preset"));
    if (preset) Object.assign(initial, themePatch(preset));
    const mode = query.get("mode");
    if (mode === "light" || mode === "dark" || mode === "system") initial.mode = mode;
  }
  return normaliseAppearance({ ...initial, ...edits });
}

const applyDocumentTokens = (settings: AppearanceSettings, resolvedMode: ResolvedAppearance, accent: string) => {
  const root = document.documentElement;
  root.dataset.appearance = resolvedMode;
  root.dataset.theme = resolvedMode;
  root.dataset.material = settings.material;
  root.dataset.backgroundSource = settings.backgroundSource;
  root.dataset.builtinBackground = settings.builtinBackground;
  root.dataset.density = settings.density;
  root.dataset.motion = settings.motion;
  root.dataset.typeface = settings.fontFamily;
  root.dataset.numbers = settings.monospaceNumbers ? "mono" : "normal";
  root.dataset.glow = String(settings.cardGlow);
  root.dataset.fieldOutline = String(settings.fieldOutline);
  root.dataset.workspace = settings.workspaceSurface;
  root.style.setProperty("--workspace-strength", workspaceTint(settings, resolvedMode) + "%");
  const colors = appearanceColors(settings, resolvedMode);
  root.style.setProperty("--accent-foreground", colors.foreground);
  root.style.setProperty("--focus-blue", colors.highlight);
  root.style.setProperty("--down", colors.download);
  root.style.setProperty("--up", colors.upload);
  root.style.setProperty("--hm-chart-fill", String(settings.chartFill / 100));
  root.style.setProperty("--hm-base-chroma", String(settings.baseChroma / 100));
  root.style.setProperty("--field-radius", settings.formRadius + "px");
  root.style.setProperty("--hm-accent", accent);
  root.style.setProperty("--hm-panel-opacity", `${settings.panelOpacity / 100}`);
  root.style.setProperty("--hm-panel-blur", `${settings.panelBlur}px`);
  root.style.setProperty("--hm-radius", `${settings.radius}px`);
  root.style.setProperty("--hm-bg-brightness", `${settings.backgroundBrightness}%`);
  root.style.setProperty("--hm-bg-saturation", `${settings.backgroundSaturation}%`);
  root.style.setProperty("--hm-bg-contrast", `${settings.backgroundContrast}%`);
  root.style.setProperty("--hm-bg-overlay", `${settings.backgroundOverlay / 100}`);
  root.style.setProperty("--wallpaper-bleed", String(1 + settings.backgroundBlur / 270));
  root.style.setProperty("--hm-bg-blur", `${settings.backgroundBlur}px`);
  const scale = settings.backgroundScale === "fill" ? "100% 100%" : settings.backgroundScale;
  root.style.setProperty("--hm-bg-scale", scale);
  root.style.setProperty("--hm-wallpaper-size", settings.backgroundSource === "builtin"
    ? builtinBackgroundSizes[settings.builtinBackground] ?? scale
    : scale);
  root.style.setProperty("--hm-bg-position", settings.backgroundSource === "local" ? settings.backgroundAlignment : "center");
  root.style.setProperty("--hm-solid-background", settings.solidBackground);
  root.style.setProperty("--hm-gradient-background", settings.gradientBackground);
};

export function AppearanceProvider({ children }: PropsWithChildren) {
  const [settings, setSettings] = useState<AppearanceSettings>(() => {
    const saved = loadLegacyBrowserAppearance();
    if (saved) return resolveAppearance(saved);
    const bootMode = document.documentElement.dataset.theme === "dark" ? "dark" : defaultAppearance.mode;
    return resolveAppearance({ ...defaultAppearance, mode: bootMode });
  });
  const [hydrated, setHydrated] = useState(false);
  const [loadRevision, setLoadRevision] = useState(0);
  const [persistenceState, setPersistenceState] = useState<AppearanceContextValue["persistenceState"]>("loading");
  const editsWhileLoading = useRef<Partial<AppearanceSettings>>({});
  const loadedSettings = useRef<AppearanceSettings>(undefined);
  const initialRead = useRef<Promise<void>>(undefined);
  const pendingSave = useRef<AppearanceSettings>(undefined);
  const [systemMode, setSystemMode] = useState<ResolvedAppearance>(getSystemMode);
  const [nativeResult, setNativeResult] = useState<NativeAppearanceResult>({ applied: false, fallback: true });
  const [backgroundUnavailable, setBackgroundUnavailable] = useState(false);
  const [persistenceError, setPersistenceError] = useState<string>();
  const resolvedMode = settings.mode === "system" ? systemMode : settings.mode;
  const accent = resolveAccent(settings);

  useEffect(() => {
    let active = true;
    initialRead.current = appearancePersistence.load()
      .then((saved) => {
        if (!active) return;

        const profile = saved && { ...saved };
        delete profile?.localBackgroundUnavailable;
        setBackgroundUnavailable(saved?.localBackgroundUnavailable === true && !editsWhileLoading.current.backgroundSource);
        const next = resolveAppearance(profile, editsWhileLoading.current);
        const edited = Object.keys(editsWhileLoading.current).length > 0;
        loadedSettings.current = next;
        if (edited) pendingSave.current = next;
        setSettings(next);
        setPersistenceState(edited ? "saving" : "idle");
        setPersistenceError(undefined);
        editsWhileLoading.current = {};
        setHydrated(true);
      })
      .catch((error) => {
        if (!active) return;
        console.error("Unable to load appearance settings", error);
        setPersistenceState("idle");
        setPersistenceError(error instanceof Error ? error.message : String(error));
        // Do not enable automatic persistence after a failed load. Otherwise
        // the in-memory defaults overwrite a valid appearance document (and
        // delete its background) before the user can recover or retry.
      });
    return () => {
      active = false;
    };
  }, [loadRevision]);

  useEffect(() => {
    const query = window.matchMedia("(prefers-color-scheme: dark)");
    const onChange = () => setSystemMode(query.matches ? "dark" : "light");
    query.addEventListener("change", onChange);
    return () => query.removeEventListener("change", onChange);
  }, []);

  const palette = useMemo(() => ({ mode: resolvedMode, accent }), [resolvedMode, accent]);
  const saveRevision = useRef(0);
  const lastWrite = useRef<Promise<void>>(Promise.resolve());
  const flushAppearance = useRef(() => lastWrite.current);
  flushAppearance.current = () => {
    // A close may overtake startup or React's next effect. Wait for the
    // original profile before saving edits, never write defaults over it.
    if (!loadedSettings.current && initialRead.current && Object.keys(editsWhileLoading.current).length) {
      return initialRead.current.then(() => loadedSettings.current ? flushAppearance.current() : lastWrite.current);
    }
    const next = pendingSave.current;
    if (!next) return lastWrite.current;
    pendingSave.current = undefined;
    const revision = ++saveRevision.current;
    lastWrite.current = appearancePersistence.save(next).then(() => {
      if (revision !== saveRevision.current) return;
      setPersistenceState("saved");
      setPersistenceError(undefined);
    }).catch(error => {
      if (revision !== saveRevision.current) return;
      setPersistenceState("idle");
      setPersistenceError(error instanceof Error ? error.message : String(error));
    });
    return lastWrite.current;
  };
  useLayoutEffect(() => {
    applyDocumentTokens(settings, resolvedMode, accent);
  }, [settings, resolvedMode, accent]);

  useEffect(() => {
    if (!hydrated) return;
    try {
      localStorage.setItem("hypomux.appearance.mode", settings.mode);
    } catch {
      // Only the early paint hint depends on WebView storage.
    }
  }, [settings.mode, hydrated]);
  useEffect(() => {
    if (!hydrated || persistenceState !== "saving") return;
    const timer = window.setTimeout(() => flushAppearance.current(), 300);
    return () => window.clearTimeout(timer);
  }, [settings, hydrated, persistenceState]);
  useEffect(() => {
    const flush = () => flushAppearance.current();
    const hide = () => { if (document.hidden) flush(); };
    window.addEventListener("pagehide", flush);
    document.addEventListener("visibilitychange", hide);
    return () => { window.removeEventListener("pagehide", flush); document.removeEventListener("visibilitychange", hide); flush(); };
  }, []);
  useEffect(() => {
    if (!hydrated) return;
    let active = true;
    void desktopPlatform.setWindowAppearance({ material: settings.material, mode: resolvedMode, accent })
      .then(result => { if (active) setNativeResult(result); })
      .catch(() => { if (active) setNativeResult({ applied: false, fallback: true }); });
    return () => { active = false; };
  }, [settings.material, resolvedMode, accent, hydrated]);

  const value = useMemo<AppearanceContextValue>(
    () => ({
      settings,
      resolvedMode,
      accent,
      fluentTheme: palette,
      nativeResult,
      backgroundUnavailable,
      persistenceError,
      persistenceState,
      flushPersistence: () => flushAppearance.current(),
      retryPersistence: () => {
        setPersistenceError(undefined);
        if (loadedSettings.current) {
          ++saveRevision.current;
          pendingSave.current = loadedSettings.current;
          setPersistenceState("saving");
        } else {
          setPersistenceState("loading");
          setLoadRevision(value => value + 1);
        }
      },
      update: (patch) => {
        if (patch.backgroundSource) setBackgroundUnavailable(false);
        // Keep edits made during a slow native load without saving over the rest of the profile.
        if (!loadedSettings.current) {
          Object.assign(editsWhileLoading.current, patch);
          setSettings(current => normaliseAppearance({ ...current, ...patch }));
          return;
        }
        const next = normaliseAppearance({ ...loadedSettings.current, ...patch });
        ++saveRevision.current;
        loadedSettings.current = next;
        pendingSave.current = next;
        setPersistenceError(undefined);
        setPersistenceState("saving");
        setSettings(next);
      },
    }),
    [accent, backgroundUnavailable, palette, nativeResult, persistenceError, persistenceState, resolvedMode, settings],
  );

  return <AppearanceContext.Provider value={value}>{children}</AppearanceContext.Provider>;
}

export const useAppearance = () => {
  const context = useContext(AppearanceContext);
  if (!context) {
    throw new Error("useAppearance must be used inside AppearanceProvider");
  }
  return context;
};

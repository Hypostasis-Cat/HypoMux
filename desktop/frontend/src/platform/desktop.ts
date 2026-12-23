import { Browser, Call, Window } from "@wailsio/runtime";
import type { NativeAppearanceResult, ResolvedAppearance, WindowMaterial } from "../theme/appearance.types";
import { isDesktopRuntime } from "./runtime";
import { motionTiming, prefersReducedMotion } from "../theme/motion";

const ignoreOutsideWails = (error: unknown) => {
  if (import.meta.env.DEV) {
    console.debug("Native desktop action is unavailable in browser preview.", error);
  }
};

const windowCloseFlushLimitMS = 2500;
let windowCloseRequest: Promise<void> | undefined;

const closeWithAnimation = (flush?: () => Promise<void>) => {
  if (windowCloseRequest) return windowCloseRequest;
  const root = document.documentElement;
  const reduceMotion = prefersReducedMotion();
  root.style.setProperty("--hm-window-exit", `${motionTiming.windowExit}ms`);
  root.classList.add("window-closing");
  // Notify the host as soon as the caption is pressed. Its WindowClosing
  // hook can then remember activations during both the animation and save.
  let deadline: number | undefined;
  const pending = flush && Promise.race([
    Promise.resolve().then(flush).catch(ignoreOutsideWails),
    new Promise<void>(resolve => { deadline = window.setTimeout(resolve, windowCloseFlushLimitMS); }),
  ]);
  windowCloseRequest = Promise.all([
    Promise.resolve().then(() => Window.Close()).catch(ignoreOutsideWails),
    pending,
    new Promise<void>(resolve => window.setTimeout(resolve, reduceMotion ? 0 : motionTiming.windowExit)),
  ])
    .then(() => undefined)
    .finally(() => {
      window.clearTimeout(deadline);
      root.classList.remove("window-closing");
      root.style.removeProperty("--hm-window-exit");
      windowCloseRequest = undefined;
    });
  return windowCloseRequest;
};

const host = <T = void>(method: string, ...args: (string | number)[]) =>
  Call.ByName("github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform/wails.DesktopHost." + method, ...args) as Promise<T>;

const callAppearance = async (method: string, ...args: (string | number)[]): Promise<NativeAppearanceResult> => {
  try {
    return await host<NativeAppearanceResult>(method, ...args);
  } catch (error) {
    ignoreOutsideWails(error);
    return { applied: false, fallback: true, reason: "系统窗口颜色不可用" };
  }
};

// Wails bindings may finish out of order. Serialize backdrop changes and
// avoid reapplying the same DWM material on each color-picker update.
let currentMaterial: WindowMaterial | undefined = "solid";
let currentBlur = 0;
let materialChange = Promise.resolve<NativeAppearanceResult>({ applied: true, fallback: false });
function applyMaterial(material: WindowMaterial, blur = 0) {
  if (currentMaterial !== material || currentBlur !== blur) {
    currentMaterial = material;
    currentBlur = blur;
    const request = materialChange.then(() => {
      // Drop intermediate values if the compositor is behind a slider drag.
      if (material === "acrylic" && (currentMaterial !== material || currentBlur !== blur)) {
        return { applied: false, fallback: true };
      }
      return callAppearance("SetWindowMaterial", material, blur);
    });
    materialChange = request;
    void request.then(result => {
      // A failed request during startup or a change in system preferences
      // must not permanently suppress later attempts to apply the material.
      if (materialChange === request && (!result.applied || result.fallback)) currentMaterial = undefined;
    });
  }
  return materialChange;
}

let lastCaption: { mode: ResolvedAppearance; accent: string; ready: Promise<NativeAppearanceResult[]> } | undefined;
function applyCaption(mode: ResolvedAppearance, accent: string) {
  if (lastCaption?.mode !== mode || lastCaption.accent !== accent) {
    const ready = Promise.all([callAppearance("SetWindowTheme", mode), callAppearance("SetWindowAccent", accent)]);
    lastCaption = { mode, accent, ready };
    void ready.then(results => {
      if (lastCaption?.ready === ready && results.some(result => !result.applied)) lastCaption = undefined;
    });
  }
  return lastCaption.ready;
}

// Keep native window actions outside the network command channel.
// Browser previews intentionally degrade to no-ops.
export const desktopPlatform = {
  supportsWindowDrag: isDesktopRuntime,
  async windowDragState() {
    const [position, maximised, fullscreen] = await Promise.all([
      Window.Position(), Window.IsMaximised(), Window.IsFullscreen(),
    ]);
    return { ...position, maximised, fullscreen };
  },
  async restoreWindowForDrag() {
    await Window.UnMaximise();
    return Window.Size();
  },
  // Wails positions are device-independent pixels, matching screenX/screenY.
  // Multiplying by devicePixelRatio would make touch drag overshoot at 125/150%.
  moveWindow: (x: number, y: number) => Window.SetPosition(Math.round(x), Math.round(y)),
  minimise: () => Window.Minimise().catch(ignoreOutsideWails),
  toggleMaximise: () => Window.ToggleMaximise().catch(ignoreOutsideWails),
  isMaximised: () => Window.IsMaximised().catch(() => false),
  close: closeWithAnimation,
  // Alt+F4 and Agent exit have no caption request to join.
  flushBeforeClose: (flush: () => Promise<void>) => windowCloseRequest ?? flush(),
  show: () => host("Show").catch(ignoreOutsideWails),
  showStartup: () => host("ShowStartup").catch(ignoreOutsideWails),
  openDirectory: (path: string) => host("OpenDirectory", path).catch(ignoreOutsideWails),
  openURL: (url: string) => Browser.OpenURL(url).catch(ignoreOutsideWails),
  setWindowTheme: (mode: ResolvedAppearance) => callAppearance("SetWindowTheme", mode),
  setWindowAccent: (accent: string) => callAppearance("SetWindowAccent", accent),
  async setWindowAppearance({
    mode,
    accent,
    material,
    acrylicBlur,
  }: {
    mode: ResolvedAppearance;
    accent: string;
    material: WindowMaterial;
    acrylicBlur?: number;
  }): Promise<NativeAppearanceResult> {
    const [, backdrop] = await Promise.all([
      applyCaption(mode, accent),
      applyMaterial(material, acrylicBlur),
    ]);
    // A missing caption or border attribute does not obscure an accepted backdrop.
    return backdrop;
  },
};

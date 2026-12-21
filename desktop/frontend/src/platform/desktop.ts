import { Browser, Call, Window } from "@wailsio/runtime";
import type { NativeAppearanceResult, ResolvedAppearance, WindowMaterial } from "../theme/appearance.types";
import { isDesktopRuntime } from "./runtime";

const ignoreOutsideWails = (error: unknown) => {
  if (import.meta.env.DEV) {
    console.debug("Native desktop action is unavailable in browser preview.", error);
  }
};

const windowCloseAnimationMS = 180;
const windowCloseFlushLimitMS = 2500;
let windowCloseRequest: Promise<void> | undefined;

const closeWithAnimation = (flush?: () => Promise<void>) => {
  if (windowCloseRequest) return windowCloseRequest;
  const root = document.documentElement;
  const reduceMotion = window.matchMedia("(prefers-reduced-motion: reduce)").matches ||
    root.dataset.motion === "off" || root.dataset.motion === "reduced";
  root.classList.add("window-closing");
  // The native host can destroy the WebView immediately after Window.Close.
  // Let the last debounced write finish, without trapping a stalled window.
  let deadline: number | undefined;
  const pending = flush && Promise.race([
    Promise.resolve().then(flush).catch(ignoreOutsideWails),
    new Promise<void>(resolve => { deadline = window.setTimeout(resolve, windowCloseFlushLimitMS); }),
  ]);
  windowCloseRequest = Promise.all([
    pending,
    new Promise<void>(resolve => window.setTimeout(resolve, reduceMotion ? 0 : windowCloseAnimationMS)),
  ])
    .then(() => Window.Close())
    .catch(ignoreOutsideWails)
    .finally(() => {
      window.clearTimeout(deadline);
      root.classList.remove("window-closing");
      windowCloseRequest = undefined;
    });
  return windowCloseRequest;
};

const host = <T = void>(method: string, ...args: string[]) =>
  Call.ByName("github.com/Hypostasis-Cat/HypoMux/desktop/internal/platform/wails.DesktopHost." + method, ...args) as Promise<T>;

const callAppearance = async (method: string, value: string): Promise<NativeAppearanceResult> => {
  try {
    return await host<NativeAppearanceResult>(method, value);
  } catch (error) {
    ignoreOutsideWails(error);
    return { applied: false, fallback: true, reason: "使用 Web/CSS 材质回退" };
  }
};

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
  show: () => host("Show").catch(ignoreOutsideWails),
  showStartup: () => host("ShowStartup").catch(ignoreOutsideWails),
  openDirectory: (path: string) => host("OpenDirectory", path).catch(ignoreOutsideWails),
  openURL: (url: string) => Browser.OpenURL(url).catch(ignoreOutsideWails),
  setWindowMaterial: (material: WindowMaterial) => callAppearance("SetWindowMaterial", material),
  setWindowTheme: (mode: ResolvedAppearance) => callAppearance("SetWindowTheme", mode),
  setWindowAccent: (accent: string) => callAppearance("SetWindowAccent", accent),
  async setWindowAppearance({
    material,
    mode,
    accent,
  }: {
    material: WindowMaterial;
    mode: ResolvedAppearance;
    accent: string;
  }): Promise<NativeAppearanceResult> {
    const results = await Promise.all([
      callAppearance("SetWindowMaterial", material),
      callAppearance("SetWindowTheme", mode),
      callAppearance("SetWindowAccent", accent),
    ]);
    const failed = results.find((result) => result.fallback);
    return failed ?? { applied: true, fallback: false };
  },
};

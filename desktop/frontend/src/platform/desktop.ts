import { Browser, Call, Window } from "@wailsio/runtime";
import type { NativeAppearanceResult, ResolvedAppearance } from "../theme/appearance.types";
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
  // The native host can destroy the WebView immediately after Window.Close.
  // Let the last debounced write finish, without trapping a stalled window.
  let deadline: number | undefined;
  const pending = flush && Promise.race([
    Promise.resolve().then(flush).catch(ignoreOutsideWails),
    new Promise<void>(resolve => { deadline = window.setTimeout(resolve, windowCloseFlushLimitMS); }),
  ]);
  windowCloseRequest = Promise.all([
    pending,
    new Promise<void>(resolve => window.setTimeout(resolve, reduceMotion ? 0 : motionTiming.windowExit)),
  ])
    .then(() => Window.Close())
    .catch(ignoreOutsideWails)
    .finally(() => {
      window.clearTimeout(deadline);
      root.classList.remove("window-closing");
      root.style.removeProperty("--hm-window-exit");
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
    return { applied: false, fallback: true, reason: "系统窗口颜色不可用" };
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
  setWindowTheme: (mode: ResolvedAppearance) => callAppearance("SetWindowTheme", mode),
  setWindowAccent: (accent: string) => callAppearance("SetWindowAccent", accent),
  async setWindowAppearance({
    mode,
    accent,
  }: {
    mode: ResolvedAppearance;
    accent: string;
  }): Promise<NativeAppearanceResult> {
    const results = await Promise.all([
      callAppearance("SetWindowTheme", mode),
      callAppearance("SetWindowAccent", accent),
    ]);
    const failed = results.find((result) => result.fallback);
    return failed ?? { applied: true, fallback: false };
  },
};

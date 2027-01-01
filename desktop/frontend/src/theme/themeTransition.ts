import { flushSync } from "react-dom";
import { prefersReducedMotion, subscribeToMotionPreference } from "./motion";

type Point = { x: number; y: number };

let lastPointer: (Point & { at: number }) | null = null;
let activeTransition: ViewTransition | undefined;

export function observeThemeTransitions() {
  const track = (event: PointerEvent) => {
    if (event.isPrimary) lastPointer = { x: event.clientX, y: event.clientY, at: performance.now() };
  };
  window.addEventListener("pointerdown", track, { capture: true, passive: true });
  const unsubscribe = subscribeToMotionPreference(cancelThemeTransition);
  return () => {
    window.removeEventListener("pointerdown", track, true);
    lastPointer = null;
    unsubscribe();
    cancelThemeTransition();
  };
}

function resolveOrigin(): Point {
  const now = performance.now();
  if (lastPointer && now - lastPointer.at < 500) {
    return { x: lastPointer.x, y: lastPointer.y };
  }
  const active = document.activeElement instanceof Element ? document.activeElement : null;
  const target = active?.closest(".nav-theme, .nav-theme-toggle, .hm-segment, button, [role='radio']")
    ?? document.querySelector(".nav-theme-slot");
  if (target) {
    const rect = target.getBoundingClientRect();
    if (rect.width > 0 && rect.height > 0) {
      return { x: rect.left + rect.width / 2, y: rect.top + rect.height / 2 };
    }
  }
  return { x: window.innerWidth / 2, y: window.innerHeight / 2 };
}

function clearThemeTransition() {
  activeTransition = undefined;
  const root = document.documentElement;
  delete root.dataset.themeTransition;
  for (const property of ["--hm-theme-x", "--hm-theme-y", "--hm-theme-r"]) root.style.removeProperty(property);
}

export function cancelThemeTransition() {
  if (!activeTransition) return;
  activeTransition.skipTransition();
  clearThemeTransition();
}

// CSS animates the new frame from the pointer or keyboard focus.
export function runThemeTransition(apply: () => void) {
  if (typeof document.startViewTransition !== "function" || prefersReducedMotion()) {
    apply();
    return;
  }

  const { x, y } = resolveOrigin();
  const maxRadius = Math.ceil(
    Math.hypot(
      Math.max(x, window.innerWidth - x),
      Math.max(y, window.innerHeight - y),
    ),
  );

  const root = document.documentElement;
  root.style.setProperty("--hm-theme-x", `${x}px`);
  root.style.setProperty("--hm-theme-y", `${y}px`);
  root.style.setProperty("--hm-theme-r", `${maxRadius}px`);
  root.dataset.themeTransition = "true";

  try {
    const transition = document.startViewTransition(() => flushSync(apply));
    activeTransition = transition;
    const finish = () => {
      if (activeTransition === transition) clearThemeTransition();
    };
    // Skipping a pending capture rejects ready but still invokes the update.
    void transition.ready.catch(() => undefined);
    void transition.finished.then(finish, finish);
  } catch {
    clearThemeTransition();
    apply();
  }
}

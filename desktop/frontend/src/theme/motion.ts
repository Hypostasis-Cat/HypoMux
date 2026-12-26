import { createContext, useContext } from "react";
import type { Transition } from "motion/react";
import type { MotionMode } from "./appearance.types";

// Visual durations are in seconds for Motion. Native and DOM animations use ms.
export const springs = {
  snappy: { type: "spring", visualDuration: 0.16, bounce: 0 },
  smooth: { type: "spring", visualDuration: 0.24, bounce: 0.04 },
} as const satisfies Record<string, Transition>;

export const motionTiming = {
  launch: 380,
  fade: 100,
  content: 200,
  noticeExit: 160,
  detailsExit: 140,
  windowExit: 180,
} as const;

// Keep moving ports, their connectors and changing content on one curve.
export const contentTween = {
  type: "tween", duration: motionTiming.content / 1000, ease: [.22, .8, .22, 1],
} as const satisfies Transition;

const query = "(prefers-reduced-motion: reduce)";
export const systemReducesMotion = () => typeof window !== "undefined" && !!window.matchMedia?.(query).matches;
export function subscribeToMotionPreference(refresh: () => void) {
  const media = window.matchMedia?.(query);
  media?.addEventListener?.("change", refresh);
  return () => media?.removeEventListener?.("change", refresh);
}

export function effectiveMotion(mode: string | undefined, systemReduced: boolean): MotionMode {
  if (mode === "off") return "off";
  return mode === "reduced" || systemReduced ? "reduced" : "standard";
}

export const MotionModeContext = createContext<MotionMode | null>(null);

function documentMotion() {
  return effectiveMotion(typeof document === "undefined" ? undefined : document.documentElement.dataset.motion, systemReducesMotion());
}

// One OS subscription for the entire window. Standalone controls and the
// native close path can also read the current preference outside the provider.
export const useMotionMode = () => useContext(MotionModeContext) ?? documentMotion();
export const prefersReducedMotion = () => documentMotion() !== "standard";

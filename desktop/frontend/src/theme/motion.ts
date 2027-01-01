import { createContext, useContext } from "react";
import type { Transition } from "motion/react";
import type { MotionMode } from "./appearance.types";

// Visual durations are in seconds for Motion. Native and DOM animations use ms.
export const springs = {
  snappy: { type: "spring", visualDuration: 0.22, bounce: 0.16 },
  pill: { type: "spring", visualDuration: 0.28, bounce: 0.20 },
  smooth: { type: "spring", visualDuration: 0.30, bounce: 0.12 },
  metric: { type: "spring", visualDuration: 0.32, bounce: 0.06 },
} as const satisfies Record<string, Transition>;

export const motionTiming = {
  launch: 400,
  fade: 110,
  content: 240,
  noticeExit: 160,
  detailsExit: 140,
  windowExit: 180,
} as const;

// Fluid spring-like ease for layout-coupled content (route ports, connectors, drawers).
export const contentTween = {
  type: "spring", visualDuration: 0.28, bounce: 0.12,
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

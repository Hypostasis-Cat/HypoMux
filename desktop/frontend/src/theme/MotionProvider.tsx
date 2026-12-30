import { useSyncExternalStore, type ReactNode } from "react";
import { LazyMotion, MotionConfig, domLayout } from "motion/react";
import { useAppearance } from "./appearance.store";
import { effectiveMotion, MotionModeContext, springs, subscribeToMotionPreference, systemReducesMotion } from "./motion";

export function MotionProvider({ children }: { children: ReactNode }) {
  const { settings } = useAppearance();
  const systemReduced = useSyncExternalStore(subscribeToMotionPreference, systemReducesMotion);
  const mode = effectiveMotion(settings.motion, systemReduced);
  // Keep the subtree mounted when preferences change. Reduced mode uses
  // only short opacity cues in CSS, with no spatial or layout animations.
  return (
    <MotionModeContext.Provider value={mode}>
      <LazyMotion features={domLayout} strict>
        <MotionConfig skipAnimations={mode !== "standard"} reducedMotion={mode === "standard" ? "never" : "always"} transition={springs.smooth}>
          {children}
        </MotionConfig>
      </LazyMotion>
    </MotionModeContext.Provider>
  );
}

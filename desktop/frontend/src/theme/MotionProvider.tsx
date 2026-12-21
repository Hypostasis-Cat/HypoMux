import type { ReactNode } from "react";
import { LazyMotion, MotionConfig, domMax } from "motion/react";
import { useAppearance } from "./appearance.store";
import { springs } from "./motion";

/**
 * Loads Motion's DOM animation features once and applies the user's motion
 * preference. Reduced motion keeps fades, while off skips animations. Components use `m.*` elements under this provider.
 */
export function MotionProvider({ children }: { children: ReactNode }) {
  const { settings } = useAppearance();
  return (
    <LazyMotion features={domMax} strict>
      <MotionConfig skipAnimations={settings.motion === "off"} reducedMotion={settings.motion === "standard" ? "user" : "always"} transition={springs.smooth}>
        {children}
      </MotionConfig>
    </LazyMotion>
  );
}

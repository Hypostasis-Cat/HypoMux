import { m } from "motion/react";
import { springs, useMotionMode } from "../../theme/motion";

/** Only move the selection background. HeroUI keeps its trigger and focus
 * target even if the system preference changes mid-transition. */
export function SelectionHighlight({ id, className }: {
  id: string;
  className: string;
}) {
  const animate = useMotionMode() === "standard";
  if (!animate) return <span className={className} aria-hidden="true" />;
  return (
    <m.span aria-hidden="true" className={className} layoutId={id} layout transition={springs.snappy} />
  );
}

import { animate } from "motion/react";
import { useLayoutEffect, useRef } from "react";
import { contentTween, motionTiming, useMotionMode } from "../../theme/motion";
import { usePageActive } from "../shell/PageActivity";

// Animate only the incoming content. HeroUI owns the tab, indicator, scroll
// container and focus. The outgoing controls disappear on the same commit.
export function useTabReveal(index: number) {
  const content = useRef<HTMLDivElement>(null);
  const last = useRef(index);
  const active = usePageActive();
  const mode = useMotionMode();

  useLayoutEffect(() => {
    const node = content.current;
    const direction = Math.sign(index - last.current);
    last.current = index;
    if (!node || !active || !direction || mode === "off") return;

    const full = mode === "standard";
    const animation = animate(node, {
      opacity: [full ? .68 : .84, 1],
      ...(full ? { x: [direction * 8, 0] } : {}),
    }, full ? contentTween : { duration: motionTiming.fade / 1000 });
    return () => {
      animation.cancel();
      node.style.removeProperty("opacity");
      node.style.removeProperty("transform");
    };
  }, [index, active, mode]);

  return content;
}

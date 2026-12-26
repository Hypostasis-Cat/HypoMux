import { useLayoutEffect, useRef } from "react";
import { motionTiming, useMotionMode } from "../../theme/motion";
import { usePageActive } from "../shell/PageActivity";

// HeroUI owns the indicator, focus and scroll position. Animate just the new
// panel, never a second copy of the old inputs or credentials.
export function useTabReveal<T extends HTMLElement = HTMLDivElement>(index: number, panelSelector?: string) {
  const content = useRef<T>(null);
  const active = usePageActive();
  const last = useRef({ index, active });
  const mode = useMotionMode();

  useLayoutEffect(() => {
    const previous = last.current;
    last.current = { index, active };
    const direction = Math.sign(index - previous.index);
    if (!active || !previous.active || !direction || mode === "off") return;
    const node = panelSelector ? content.current?.querySelector<HTMLElement>(panelSelector) : content.current;
    if (!node?.animate) return;

    // Stay inside the scroll gutter, even on the smallest desktop window.
    // A fixed vertical origin avoids a large jump on long settings panels.
    const offset = `calc(${direction} * min(14px, var(--scroll-gutter, 8px)))`;
    const animation = mode === "standard" ? node.animate([
      { opacity: .38, transformOrigin: "50% 36px", transform: `translate(${offset}, 8px) scale(.984)`,
        easing: "cubic-bezier(.22,.65,.22,1)" },
      { opacity: 1, transformOrigin: "50% 36px", transform: `translate(${direction * .5}px, -1px) scale(1)`,
        offset: .64, easing: "ease-out" },
      { opacity: 1, transformOrigin: "50% 36px", transform: "none" },
    ], { duration: 285 }) : node.animate({ opacity: [.8, 1] }, { duration: motionTiming.fade });
    return () => animation.cancel();
  }, [index, active, mode, panelSelector]);

  return content;
}

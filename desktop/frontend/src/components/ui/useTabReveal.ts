import { useLayoutEffect, useRef } from "react";
import { motionTiming, useMotionMode } from "../../theme/motion";
import { usePageActive } from "../shell/PageActivity";

// HeroUI owns the indicator, focus and scroll position. Animate just the new
// panel with a nimble directional glide, never duplicating inputs or credentials.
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

    // Stay inside the scroll gutter even on compact desktop windows.
    const offset = `calc(${direction} * min(14px, var(--scroll-gutter, 14px)))`;
    const animation = mode === "standard" ? node.animate([
      { opacity: .52, transform: `translateX(${offset}) scale(.993)` },
      { opacity: 1, transform: "none" },
    ], { duration: motionTiming.content + 20, easing: "cubic-bezier(.19, 1.06, .32, 1)" })
      : node.animate({ opacity: [.8, 1] }, { duration: motionTiming.fade });
    return () => animation.cancel();
  }, [index, active, mode, panelSelector]);

  return content;
}

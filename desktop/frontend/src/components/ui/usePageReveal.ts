import { animate, stagger } from "motion/react";
import { useLayoutEffect, useRef } from "react";
import { motionTiming, useMotionMode } from "../../theme/motion";

// Move the outside of a section only. List items, live measurements and fields
// inside a card must not each get an animation on a busy workspace.
const surface = ":is(.card.hm-card, .pref-section, .toolbox-section)";
const sections = `${surface}:not(${surface} *, [hidden] *, [data-inert] *)`;

export function usePageReveal(page: string, entering: boolean, direction: "forward" | "backward") {
  const viewport = useRef<HTMLDivElement>(null);
  const mode = useMotionMode();
  const last = useRef<string | null>(null);
  useLayoutEffect(() => {
    const previous = last.current;
    last.current = entering ? page : null;
    const layer = viewport.current?.querySelector<HTMLElement>(":scope > .page-transition-layer:not([hidden])");
    if (!layer?.animate || !entering || previous === page || mode === "off") return;
    if (mode === "reduced") {
      const fade = layer.animate({ opacity: [.76, 1] }, { duration: motionTiming.fade });
      return () => fade.cancel();
    }

    // Keep the stagger bounded so the last card releases its transform
    // promptly, including on pages with five panels.
    const sign = direction === "forward" ? 1 : -1;
    const panels = Array.from(layer.querySelectorAll<HTMLElement>(sections)).slice(0, 5);
    const step = .04;
    const duration = .32;
    const intro = layer.animate([
      { opacity: .55, transform: `translateY(${sign * 6}px)` },
      { opacity: 1, transform: "none" },
    ], { duration: (duration + step * Math.min(panels.length, 3)) * 1000, easing: "cubic-bezier(.19, 1.06, .32, 1)" });
    if (!panels.length) return () => intro.cancel();
    // Prime the initial frame in this layout pass so cached panels never flash.
    const start = `translateY(${sign * 16}px) scale(.988)`;
    for (const panel of panels) {
      panel.style.opacity = ".38";
      panel.style.transform = start;
    }
    const cascade = animate(panels, {
      opacity: [.38, 1],
      transform: [start, "translateY(0px) scale(1)"],
    }, {
      type: "spring", duration, bounce: .14,
      delay: stagger(step, { startDelay: .02 }),
    });
    // Release compositing layers once settled, including on quick reversals.
    const clear = () => {
      for (const panel of panels) {
        panel.style.removeProperty("transform");
        panel.style.removeProperty("opacity");
      }
    };
    let current = true;
    void cascade.then(() => { if (current) clear(); });
    return () => {
      current = false;
      intro.cancel();
      cascade.cancel();
      clear();
    };
  }, [page, entering, direction, mode]);
  return viewport;
}

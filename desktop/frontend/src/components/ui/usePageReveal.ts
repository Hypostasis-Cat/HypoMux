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

    // Follow the vertical order of the rail. The heading leads, the first few
    // panels settle in sequence, and the rest of a long list appears together.
    const sign = direction === "forward" ? 1 : -1;
    const panels = Array.from(layer.querySelectorAll<HTMLElement>(sections)).slice(0, 4);
    const step = .024;
    const duration = .24;
    const intro = layer.animate([
      { opacity: .7, transform: `translateY(${sign * 4}px)` },
      { opacity: 1, transform: "none" },
    ], { duration: (duration + step * panels.length) * 1000, easing: "cubic-bezier(.18,.82,.22,1)" });
    if (!panels.length) return () => intro.cancel();
    // Motion resolves DOM keyframes on the next animation frame. Prime the
    // first one in this layout pass so a cached panel cannot flash at rest.
    const start = `translateY(${sign * 12}px)`;
    for (const panel of panels) {
      panel.style.opacity = ".55";
      panel.style.transform = start;
    }
    const cascade = animate(panels, {
      opacity: [.55, 1],
      transform: [start, "translateY(0px)"],
    }, {
      type: "spring", bounce: .06, duration,
      delay: stagger(step, { startDelay: step }),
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

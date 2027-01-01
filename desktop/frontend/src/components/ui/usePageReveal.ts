import { useLayoutEffect, useRef } from "react";
import { motionTiming, useMotionMode } from "../../theme/motion";

// Animate only top-level panels, never each item in a long list.
const surface = ":is(.card.hm-card, .pref-section, .toolbox-section)";
const sections = `${surface}:not(${surface} *, [hidden] *, [data-inert] *)`;

export function usePageReveal(page: string, entering: boolean) {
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

    // Keep text on its final pixel grid. Nested scale and translation cause
    // WebView2 to resample glyphs, then snap them into place on the last frame.
    const panels = Array.from(layer.querySelectorAll<HTMLElement>(sections)).slice(0, 5);
    const intro = layer.animate({ opacity: [.8, 1] }, { duration: motionTiming.content, easing: "ease-out" });
    const fades = panels.map((panel, index) => panel.animate({ opacity: [.6, 1] }, {
      duration: 160, delay: index * 20, easing: "ease-out", fill: "backwards",
    }));
    return () => {
      intro.cancel();
      fades.forEach(fade => fade.cancel());
    };
  }, [page, entering, mode]);
  return viewport;
}

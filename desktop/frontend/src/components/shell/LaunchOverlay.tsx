import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { motionTiming, useMotionMode } from "../../theme/motion";

// Fade the background independently. The moving mark stays opaque until the
// matching titlebar icon is revealed in the same frame.
export function LaunchOverlay({ ready, onEnter }: { ready: boolean; onEnter: () => void }) {
  const [shown, setShown] = useState(true);
  const entered = useRef(false);
  const mark = useRef<HTMLImageElement>(null);
  const backdrop = useRef<HTMLDivElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  const motion = useMotionMode();

  useLayoutEffect(() => {
    if (!shown) return;
    document.documentElement.dataset.launching = "true";
    return () => { delete document.documentElement.dataset.launching; };
  }, [shown]);

  useEffect(() => {
    if (!ready || !shown) return;
    if (!entered.current) { entered.current = true; onEnter(); }
    const icon = mark.current;
    if (motion === "off" || !layer.current?.animate || !icon || !backdrop.current) {
      setShown(false);
      return;
    }
    const target = document.querySelector(".product-mark")?.getBoundingClientRect();
    const from = icon.getBoundingClientRect();
    const animations: Animation[] = [];
    if (motion === "standard" && target?.width && from.width) {
      animations.push(icon.animate([
        { transform: "translate(0, 0) scale(1)" },
        { transform: `translate(${target.x - from.x}px, ${target.y - from.y}px) scale(${target.width / from.width})` },
      ], { duration: motionTiming.launch, easing: "cubic-bezier(.22, 1.04, .26, 1)", fill: "forwards" }));
      animations.push(backdrop.current.animate([{ opacity: 1 }, { opacity: 0 }], {
        delay: 40, duration: motionTiming.launch - 90, fill: "forwards", easing: "ease-out",
      }));
    } else {
      animations.push(layer.current.animate([{ opacity: 1 }, { opacity: 0 }], {
        duration: motionTiming.fade, fill: "forwards", easing: "ease-out",
      }));
    }
    let active = true;
    const finish = () => { if (active) setShown(false); };
    // A minimized WebView may suspend its animation timeline.
    const fallback = window.setTimeout(finish, motionTiming.launch + 150);
    void Promise.all(animations.map(animation => animation.finished)).then(finish, finish);
    return () => {
      active = false;
      window.clearTimeout(fallback);
      animations.forEach(animation => animation.cancel());
    };
  }, [ready, shown, onEnter, motion]);
  if (!shown) return null;
  return <div ref={layer} className="launch-overlay" aria-hidden="true">
    <div ref={backdrop} className="launch-backdrop" />
    <img src="/brand.svg" ref={mark} className="launch-mark" alt="" />
  </div>;
}

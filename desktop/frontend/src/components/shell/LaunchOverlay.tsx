import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { prefersReducedMotion } from "../../theme/motion";

// The first frame already contains the active workspace. Hand the mark to the
// titlebar as soon as the WebView is visible, without a fixed splash delay.
export function LaunchOverlay({ ready, onEnter }: { ready: boolean; onEnter: () => void }) {
  const [shown, setShown] = useState(true);
  const entered = useRef(false);
  const mark = useRef<HTMLImageElement>(null);
  const layer = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    document.documentElement.dataset.launching = "true";
    return () => { delete document.documentElement.dataset.launching; };
  }, []);
  useEffect(() => {
    if (!ready || !shown) return;
    if (!entered.current) { entered.current = true; onEnter(); }
    if (document.documentElement.dataset.motion === "off") {
      delete document.documentElement.dataset.launching;
      setShown(false);
      return;
    }
    const icon = mark.current;
    const target = document.querySelector(".product-mark")?.getBoundingClientRect();
    const fly = !!(icon && target?.width && !prefersReducedMotion() && typeof icon.animate === "function");
    const animations: Animation[] = [];
    if (fly && icon && target) {
      const from = icon.getBoundingClientRect();
      animations.push(icon.animate([
        { transform: "translate(0, 0) scale(1)", opacity: 1 },
        { transform: `translate(${target.x - from.x}px, ${target.y - from.y}px) scale(${target.width / from.width})`, opacity: 0.9 },
      ], { duration: 420, easing: "cubic-bezier(.25,.8,.25,1)", fill: "forwards" }));
    }
    if (layer.current?.animate) animations.push(layer.current.animate([{ opacity: 1 }, { opacity: 0 }], {
      delay: fly ? 80 : 0, duration: fly ? 310 : 100, fill: "forwards", easing: "ease-out",
    }));
    const timer = window.setTimeout(() => {
      delete document.documentElement.dataset.launching;
      setShown(false);
    }, fly ? 400 : 110);
    return () => {
      window.clearTimeout(timer);
      animations.forEach(animation => animation.cancel());
    };
  }, [ready, shown, onEnter]);
  if (!shown) return null;
  return <div ref={layer} className="launch-overlay" aria-hidden="true">
    <img src="/brand.svg" ref={mark} className="launch-mark" alt="" />
  </div>;
}

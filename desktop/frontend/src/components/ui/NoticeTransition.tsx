import { AnimatePresence, usePresence } from "motion/react";
import { Children, isValidElement, useEffect, useLayoutEffect, useRef, type ReactNode } from "react";
import { usePageActive } from "../shell/PageActivity";
import { motionTiming, systemReducesMotion, useMotionMode } from "../../theme/motion";
import "./notice-transition.css";

// Keep the boundary mounted when its children disappear. Each keyed message
// can then leave independently, even during a fast disconnect/reconnect.
export function NoticeTransition({ children }: { children: ReactNode }) {
  const mounted = useRef(false);
  useLayoutEffect(() => { mounted.current = true; }, []);
  return (
    <AnimatePresence>
      {Children.map(children, child => isValidElement(child)
        ? <NoticeRow enter={mounted.current}>{child}</NoticeRow>
        : null)}
    </AnimatePresence>
  );
}

function NoticeRow({ enter, children }: { enter: boolean; children: ReactNode }) {
  const [present, remove] = usePresence();
  const mode = useMotionMode();
  const active = usePageActive();
  const row = useRef<HTMLDivElement>(null);
  const animation = useRef<Animation | null>(null);
  const visible = useRef(!enter);

  useLayoutEffect(() => () => {
    animation.current?.cancel();
    animation.current = null;
    visible.current = !enter;
  }, []);
  // Presence records departing children during layout. Even an immediate
  // removal must wait until that registration has completed.
  useEffect(() => {
    if (!present && !animation.current) remove?.();
  }, [present, remove, mode, active]);
  useLayoutEffect(() => {
    const node = row.current;
    const skip = !active || mode === "off" || !node?.animate || systemReducesMotion();
    if (skip) {
      animation.current?.cancel();
      animation.current = null;
      visible.current = present;
      return;
    }
    if (visible.current === present) return;
    visible.current = present;
    let effect = animation.current;
    if (effect) {
      effect.reverse();
    } else {
      const frames: Keyframe[] = [{ opacity: 0 }, { opacity: 1 }];
      if (mode === "standard") {
        // A column inserts a gap with the row. Cancel it at zero height so
        // the panel below stays in place through both mount and unmount.
        const parent = node.parentElement;
        const gap = parent && parent.childElementCount > 1 ? parseFloat(getComputedStyle(parent).rowGap) || 0 : 0;
        frames[0].gridTemplateRows = "0fr";
        frames[0].marginBottom = `${-gap}px`;
        frames[1].gridTemplateRows = "1fr";
        frames[1].marginBottom = "0px";
      }
      effect = node.animate(present ? frames : frames.reverse(), {
        duration: mode === "reduced" ? motionTiming.fade : present ? motionTiming.content : motionTiming.detailsExit,
        easing: "cubic-bezier(.35, 0, .2, 1)",
        fill: "both",
      });
      animation.current = effect;
    }
    effect.onfinish = () => {
      if (effect !== animation.current) return;
      if (present) {
        animation.current = null;
        effect.cancel();
      } else {
        remove?.();
      }
    };
  }, [active, mode, present, remove]);

  return (
    <div ref={row} className="notice-transition" inert={!present} aria-hidden={present ? undefined : true}>
      <div>{children}</div>
    </div>
  );
}

import { useEffect } from "react";
import { useAppearance } from "../../theme/appearance.store";
import { useMotionMode } from "../../theme/motion";
import { cardLightRadius, createCardLight } from "./cardLight";

const FADE_CLEANUP_DELAY = 320;
type Light = NonNullable<ReturnType<typeof createCardLight>> & { fadeTimer?: number };

/** One small canvas per illuminated card, retained only through its exit fade. */
export function useCardGlowField(page?: string) {
  const motion = useMotionMode();
  const { settings, accent, resolvedMode } = useAppearance();
  useEffect(() => {
    if (motion !== "standard" || settings.cardGlow === false) return;
    const finePointer = window.matchMedia("(hover: hover) and (pointer: fine)");
    const forcedColors = window.matchMedia("(forced-colors: active)");
    if (!finePointer.matches) return;

    let frame = 0;
    let pointerX = 0;
    let pointerY = 0;
    let sourceCard: HTMLElement | null = null;
    const lights = new Map<HTMLElement, Light>();
    const shared: { fill?: CanvasPattern } = {};

    const dispose = (light: Light, card: HTMLElement) => {
      window.clearTimeout(light.fadeTimer);
      resize.unobserve(card);
      light.dispose();
      lights.delete(card);
      if (!lights.size) shared.fill = undefined;
    };
    const fade = (light: Light, card: HTMLElement) => {
      if (light.fadeTimer !== undefined) return;
      light.fade();
      light.fadeTimer = window.setTimeout(() => dispose(light, card), FADE_CLEANUP_DELAY);
    };
    const clear = () => {
      cancelAnimationFrame(frame);
      frame = 0;
      sourceCard = null;
      lights.forEach(fade);
    };
    const reset = () => {
      cancelAnimationFrame(frame);
      frame = 0;
      sourceCard = null;
      lights.forEach(dispose);
    };

    const render = () => {
      frame = 0;
      if (!sourceCard?.isConnected || document.hidden || forcedColors.matches) {
        reset();
        return;
      }
      // Visited workspaces remain mounted. A pointer over the middle of a
      // large, flat card cannot light its neighbours, even in a long list.
      const source = sourceCard;
      const bounds = source.getBoundingClientRect();
      const measurements = [{ card: source, rect: bounds }];
      const toEdge = Math.min(pointerX - bounds.left, bounds.right - pointerX,
        pointerY - bounds.top, bounds.bottom - pointerY);
      if (toEdge < cardLightRadius || source.querySelector(".hm-card")) {
        const scope = source.closest('.page-transition-layer, [role="dialog"], [role="alertdialog"]') ?? document;
        for (const card of scope.querySelectorAll<HTMLElement>(".hm-card:not([inert] *, [hidden] *)")) {
          if (card === source || card.contains(source)) continue;
          const rect = card.getBoundingClientRect();
          if (rect.right < pointerX - cardLightRadius || rect.left > pointerX + cardLightRadius ||
              rect.bottom < pointerY - cardLightRadius || rect.top > pointerY + cardLightRadius) continue;
          measurements.push({ card, rect });
        }
      }
      const lit = new Set<HTMLElement>();
      for (const { card, rect } of measurements) {
        if (!rect.width || !rect.height || rect.bottom < 0 || rect.top > window.innerHeight) continue;

        const dx = Math.max(rect.left - pointerX, 0, pointerX - rect.right);
        const dy = Math.max(rect.top - pointerY, 0, pointerY - rect.bottom);
        const distance = Math.hypot(dx, dy);
        if (distance >= cardLightRadius) continue;
        const strength = card === source ? 1 : .46 * (1 - distance / cardLightRadius) ** 2;
        let light = lights.get(card);
        if (!light) {
          light = createCardLight(card, shared);
          if (!light) continue;
          lights.set(card, light);
          resize.observe(card, { box: "border-box" });
        }
        if (light.fadeTimer !== undefined) {
          window.clearTimeout(light.fadeTimer);
          light.fadeTimer = undefined;
        }
        light.draw(pointerX - rect.left, pointerY - rect.top, rect.width, rect.height, strength);
        lit.add(card);
      }
      lights.forEach((light, card) => { if (!lit.has(card)) fade(light, card); });
    };

    const schedule = () => {
      if (!frame) frame = requestAnimationFrame(render);
    };

    const onPointerMove = (event: PointerEvent) => {
      if (event.pointerType && event.pointerType !== "mouse" && event.pointerType !== "pen") return;
      pointerX = event.clientX;
      pointerY = event.clientY;
      sourceCard = (event.target as Element | null)?.closest<HTMLElement>(".hm-card") ?? null;
      if (sourceCard) schedule();
      else if (frame || lights.size) clear();
    };

    const onLayoutChange = () => {
      if (!sourceCard) return;
      sourceCard = document.elementFromPoint(pointerX, pointerY)?.closest<HTMLElement>(".hm-card") ?? null;
      if (sourceCard) schedule();
      else clear();
    };
    // A disclosure or an optional field can move the lit border under a stationary pointer.
    const resize = new ResizeObserver(onLayoutChange);

    forcedColors.addEventListener?.("change", reset);
    document.addEventListener("pointermove", onPointerMove, { passive: true });
    document.addEventListener("pointerleave", clear);
    document.addEventListener("visibilitychange", reset);
    window.addEventListener("blur", reset);
    window.addEventListener("resize", reset);
    window.addEventListener("scroll", onLayoutChange, { capture: true, passive: true });

    return () => {
      forcedColors.removeEventListener?.("change", reset);
      document.removeEventListener("pointermove", onPointerMove);
      document.removeEventListener("pointerleave", clear);
      document.removeEventListener("visibilitychange", reset);
      window.removeEventListener("blur", reset);
      window.removeEventListener("resize", reset);
      window.removeEventListener("scroll", onLayoutChange, true);
      resize.disconnect();
      reset();
    };
  }, [motion, settings.cardGlow, settings.radius, accent, resolvedMode, page]);
}

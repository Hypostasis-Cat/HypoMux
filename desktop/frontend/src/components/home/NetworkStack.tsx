import { useI18n } from "../../i18n/i18n";
import { AnimatePresence, m } from "motion/react";
import { Globe, Network } from "lucide-react";
import { InterfaceGlyph, interfaceKind, type Interface } from "./InterfaceGlyph";
import { motionTiming, useMotionMode } from "../../theme/motion";

// Match .route-connector's path interpolation. Leaving ports clear the row
// before the neighbouring port finishes settling into place.
const portTransition = {
  type: "tween", duration: motionTiming.content / 1000, ease: [.22, .8, .22, 1],
} as const;

// The 34px rows have a 6px gap. Each curve starts at the centre of a
// visible adapter, meeting the core at the centre of the stack.
function RouteLines({ inputs }: { inputs?: readonly Interface[] }) {
  const lines = inputs?.length ? inputs.slice(0, 3) : [null];
  return (
    <div className="route-connector" data-output={!inputs}>
      <svg viewBox="0 0 100 80" preserveAspectRatio="none" fill="none">
        {lines.map((link, index) => {
          const y = 40 + (index - (lines.length - 1) / 2) * 40;
          const curve = `M 0 ${y} C 44 ${y} 54 40 100 40`;
          return (
            <g key={link?.id ?? index} data-kind={link ? interfaceKind(link) : undefined}>
              <path className="route-track" d={curve} />
              <path className="route-pulse" pathLength={100} d={curve} />
            </g>
          );
        })}
      </svg>
    </div>
  );
}

export function NetworkStack({ links }: { links: readonly Interface[] }) {
  const en = useI18n().locale === "en";
  const animate = useMotionMode() === "standard";
  const ports = links.slice(0, 3).map((link, index) => {
    const props = { className: "stack-port", title: link.name, "data-kind": interfaceKind(link) };
    const label = <><InterfaceGlyph adapter={link} />{link.name && <span>{link.name}</span>}</>;
    if (!animate) return <span key={link.id ?? index} {...props}>{label}</span>;
    return (
      <m.span key={link.id ?? index} {...props} layout="position" transition={portTransition}
        initial={{ opacity: 0, scale: .94 }} animate={{ opacity: 1, scale: 1 }}
        exit={{ opacity: 0, scale: .96, transition: { duration: .1 } }}>
        {label}
      </m.span>
    );
  });
  return (
    <div className="route-preview" aria-hidden="true">
      <div className="route-ports">
        {animate ? <AnimatePresence initial={false} mode="popLayout">{ports}</AnimatePresence> : ports}
        {!links.length && <span className="stack-port"><Network size={22} /><span>{en ? "No links" : "未选链路"}</span></span>}
        {links.length > 3 && <span className="stack-extra">+{links.length - 3}</span>}
      </div>
      <RouteLines inputs={links} />
      <span className="route-core"><img src="/brand.svg" alt="" /></span>
      <RouteLines />
      <div className="route-exit"><span className="stack-port"><Globe size={22} /><span>{en ? "Internet" : "互联网"}</span></span></div>
    </div>
  );
}

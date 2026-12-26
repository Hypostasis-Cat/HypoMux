import { useI18n } from "../../i18n/i18n";
import { AnimatePresence, m } from "motion/react";
import { Globe, Network } from "lucide-react";
import { InterfaceGlyph, interfaceKind, type Interface } from "./InterfaceGlyph";
import { contentTween, useMotionMode } from "../../theme/motion";

// The 34px rows have a 6px gap. Each curve starts at the centre of a
// visible adapter, meeting the core at the centre of the stack.
function RouteLines({ inputs }: { inputs?: readonly Interface[] }) {
  const animate = useMotionMode() === "standard";
  const lines = inputs?.length ? inputs.slice(0, 3) : [null];
  const paths = lines.map((link, index) => {
    const y = 40 + (index - (lines.length - 1) / 2) * 40;
    const curve = `M 0 ${y} C 44 ${y} 54 40 100 40`;
    const kind = link ? interfaceKind(link) : undefined;
    const strokes = <>
      {animate && link ? (
        <m.path className="route-track" d={curve} initial={{ pathLength: 0 }}
          animate={{ pathLength: 1 }} transition={contentTween} />
      ) : <path className="route-track" d={curve} />}
      <path className="route-pulse" pathLength={100} d={curve} />
    </>;
    if (!animate) return <g key={link?.id ?? index} data-kind={kind}>{strokes}</g>;
    return <m.g key={link?.id ?? index} data-kind={kind}
      initial={{ opacity: 0 }} animate={{ opacity: 1 }} exit={{ opacity: 0, transition: { duration: .1 } }}
      transition={contentTween}>{strokes}</m.g>;
  });
  return (
    <div className="route-connector" data-output={!inputs}>
      <svg viewBox="0 0 100 80" preserveAspectRatio="none" fill="none">
        {animate ? <AnimatePresence initial={false}>{paths}</AnimatePresence> : paths}
      </svg>
    </div>
  );
}

export function NetworkStack({ links }: { links: readonly Interface[] }) {
  const en = useI18n().locale === "en";
  const animate = useMotionMode() === "standard";
  const ports = (links.length ? links.slice(0, 3) : [null]).map((link, index) => {
    const props = { className: "stack-port", title: link?.name, "data-kind": link ? interfaceKind(link) : undefined };
    const label = link
      ? <><InterfaceGlyph adapter={link} />{link.name && <span>{link.name}</span>}</>
      : <><Network size={22} /><span>{en ? "No links" : "未选链路"}</span></>;
    if (!animate) return <span key={link?.id ?? index} {...props}>{label}</span>;
    return (
      <m.span key={link?.id ?? index} {...props} layout="position" transition={contentTween}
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
        {links.length > 3 && <span className="stack-extra">+{links.length - 3}</span>}
      </div>
      <RouteLines inputs={links} />
      <span className="route-core"><img src="/brand.svg" alt="" /></span>
      <RouteLines />
      <div className="route-exit"><span className="stack-port"><Globe size={22} /><span>{en ? "Internet" : "互联网"}</span></span></div>
    </div>
  );
}

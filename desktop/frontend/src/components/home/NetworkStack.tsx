import { useI18n } from "../../i18n/i18n";
import { AnimatePresence, m } from "motion/react";
import { Globe, Network } from "lucide-react";
import { InterfaceGlyph, interfaceKind, type Interface } from "./InterfaceGlyph";
import { springs } from "../../theme/motion";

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
  return (
    <div className="route-preview" aria-hidden="true">
      <div className="route-ports">
        <AnimatePresence initial={false} mode="popLayout">
          {links.slice(0, 3).map((link, index) => (
            <m.span layout="position" className="stack-port" key={link.id ?? index} title={link.name}
              data-kind={interfaceKind(link)} transition={springs.release}
              initial={{ opacity: 0, scale: .65, y: 6 }} animate={{ opacity: 1, scale: 1, y: 0 }}
              exit={{ opacity: 0, scale: .75, y: -5 }}>
              <InterfaceGlyph adapter={link} />
              {link.name && <span>{link.name}</span>}
            </m.span>
          ))}
        </AnimatePresence>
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

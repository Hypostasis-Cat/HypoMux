import { memo, useId } from "react";
import { InterfaceGlyph, type Interface } from "./InterfaceGlyph";

const lid = "M124 85Q111 77 124 69L193 29Q210 19 227 29L296 69Q309 77 296 85L227 125Q210 135 193 125Z";
const edge = "M117.5 77Q117.5 81 124 85L193 125Q210 135 227 125L296 85Q302.5 81 302.5 77V91Q302.5 96 296 100L227 140Q210 150 193 140L124 100Q117.5 96 117.5 91Z";
function plugY(n: number, count: number) {
  return 124 + (n - (count - 1) / 2) * Math.min(106, 172 / Math.max(1, count - 1));
}

function wire(n: number, count: number) {
  const y = plugY(n, count);
  const end = 124 + (y - 124) * .31;
  return `M24 ${y}H47 C103 ${y} 97 ${end} 158 ${end}`;
}

// A small, decorative projection of the active pool. The paths indicate
// membership only. Rates and measured history use separate numeric views.
export const NetworkStack = memo(function NetworkStack({ links }: { links: readonly Interface[] }) {
  const prefix = useId().replace(/:/g, "");
  const id = (name: string) => prefix + name;
  const paint = (name: string) => `url(#${id(name)})`;
  const inputs = Math.min(4, links.length);
  return (
    <svg aria-hidden="true" viewBox="0 0 420 248" className="network-stack" fill="none">
      <defs>
        <linearGradient id={id("lid")} x2=".68" y2="1">
          <stop stopColor="#c7d8f1" /><stop offset=".29" stopColor="white" />
          <stop offset=".59" stopColor="#f4f9ff"/><stop offset=".93" stopColor="#c8d9ef" />
          <stop offset="1" stopColor="#ecf2ff" />
        </linearGradient>
        <linearGradient id={id("metal")}>
          <stop stopColor="#9facbf" /><stop offset=".04" stopColor="#d4def1" /><stop offset=".12" stopColor="#f5faff" />
          <stop offset=".37" stopColor="#cadbec" /><stop offset=".49" stopColor="#b2c3db" />
          <stop offset=".54" stopColor="#8d9db4" /><stop offset=".84" stopColor="#adc0d6" />
          <stop offset=".935" stopColor="#c7d9e9" /><stop offset="1" stopColor="#8191aa"/>
        </linearGradient>
        <linearGradient id={id("core")} x2=".92" y2=".35">
          <stop stopColor="#2ad7ff"/><stop offset=".3" stopColor="#00bdff"/>
          <stop offset=".55" stopColor="#147bff"/><stop offset=".85" stopColor="#4c5aff"/><stop offset="1" stopColor="#9476ff"/>
        </linearGradient>
        <linearGradient id={id("glass")} x2="1" y2=".06">
          <stop stopColor="#008cff"/><stop offset=".06" stopColor="#02ceff"/><stop offset=".26" stopColor="#3decff"/>
          <stop offset=".44" stopColor="#00afff"/><stop offset=".505" stopColor="#abf6ff"/>
          <stop offset=".58" stopColor="#2a73ff"/><stop offset=".76" stopColor="#2441fc"/>
          <stop offset=".94" stopColor="#b08bff"/><stop offset="1" stopColor="#504ef3"/>
        </linearGradient>
        <linearGradient id={id("logo")} x2="1" y2=".4">
          <stop stopColor="#08bcff"/><stop offset=".65" stopColor="#1475f4"/><stop offset="1" stopColor="#4a5ff1"/>
        </linearGradient>
        <filter id={id("bloom")} x="-50%" y="-80%" width="200%" height="260%" colorInterpolationFilters="sRGB">
          <feGaussianBlur stdDeviation="8" />
        </filter>
        <filter id={id("soft")} x="-50%" y="-80%" width="200%" height="260%">
          <feGaussianBlur stdDeviation="3.5" />
        </filter>
      </defs>
      {links.slice(0, inputs).map((adapter, i) => {
        const remaining = i === inputs - 1 && inputs < links.length ? links.length - inputs + 1 : 0;
        const color = remaining ? "#696f88" : adapter.kind === "wifi" ? "#00acb2" : adapter.is_virtual ? "#8659ff" : "#0a83ff";
        const d = wire(i, inputs);
        return (
          <g key={i} color={color}>
            <g stroke={color} className="stack-traces">
              <path d={d} strokeWidth="8" opacity=".22" filter={paint("soft")} />
              <path d={d} strokeWidth="2.3" />
              <path className="stack-signal" pathLength="100" d={d} style={{ animationDelay: `${-i * .84}s` }} />
            </g>
            <g className="stack-port" transform={`translate(35 ${plugY(i, inputs)})`}>
              <circle cy="3" r="23" fill="#38558a" opacity=".14" filter={paint("soft")} />
              <circle r="24" fill="var(--frost)" stroke="var(--rim)" strokeWidth="1.5" />
              {remaining ? <text y="5" textAnchor="middle" fontSize={15} fontWeight="600" fill="currentColor">+{remaining}</text>
                : <g transform="translate(-14 -14)"><svg width="28" height="28"><InterfaceGlyph adapter={adapter} /></svg></g>}
            </g>
          </g>
        );
      })}
      <g transform="translate(42 0)">
        <ellipse cx="210" cy="198" rx="77" ry="20" fill="#193155" filter={paint("bloom")} opacity=".15"/>
        <g transform="translate(0 62)">
          <path d={edge} fill={paint("metal")} />
          <path d={lid} fill={paint("lid")} stroke="#fff" strokeWidth="1.5"/>
          <path d={lid} fill="#3560af" opacity=".33" transform="scale(.83) translate(43 4)" filter={paint("bloom")}/>
          <path d="m135 101 10 5.75m6 3.5 10 5.75" stroke="#61728d" strokeWidth="2.2" strokeLinecap="round" />
          <circle cx="280" cy="99" r="2.3" className="stack-led" />
        </g>
        <g className="stack-glass">
          <path d={edge} fill={paint("glass")} filter={paint("bloom")}/>
          <path d={edge} fill={paint("glass")} stroke="#83eaff" strokeWidth=".9"/>
          <path d={lid} fill={paint("core")} stroke="white" strokeOpacity=".94" strokeWidth="1.2" />
          <path d={lid} fill={paint("core")} transform="translate(0 -8)" filter={paint("bloom")} opacity=".76" />
          <path d="M119 82q0 4 6 7l72 42q13 7 26 0l72-42q6-3 6-7" stroke="#e0fcff" opacity=".62" />
        </g>
        <g className="stack-lid">
          <path d={lid} transform="translate(0 21)" fill="#142c76" filter={paint("soft")} opacity=".36"/>
          <path d={edge} fill={paint("metal")}/>
          <path d={lid} fill={paint("lid")} stroke="white" strokeWidth="1.5"/>
          <g transform="matrix(.602 .218 -.408 .402 197 37)" stroke={paint("logo")} strokeLinecap="round">
            <path d="M53 33 34 95m60-62L75 95" strokeWidth="16" />
            <path d="M16 85C41 53 87 78 112 42" strokeWidth="13" />
          </g>
          <path d="m263 113 16-9.2" stroke="#4c5a72" strokeLinecap="round" strokeWidth="3"/>
          <path d="m263 112.4 16-9.2" stroke="#c7efff" strokeLinecap="round" strokeWidth=".9"/>
        </g>
      </g>
    </svg>
  );
});

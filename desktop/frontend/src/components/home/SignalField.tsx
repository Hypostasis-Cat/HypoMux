import { memo, useId } from "react";

type Direction = "down" | "up";

// The strands follow one continuous curve into the power control. Their
// envelope responds to measured throughput on a logarithmic scale, so a small
// transfer remains visible without turning a gigabit link into a strobe.
const threads = Array.from({ length: 11 }, (_, i) => {
  const d = i - 5;
  return `M 0 ${75 + 5 * d} C 125 ${-14 + 5 * d}, 183 ${58 + d * 7}, 254 ${93 + d * 5} S 373 ${110 - d * 4}, 460 ${108 + 3 * d}`;
});

const Stem = memo(function Stem({ direction, rate, active }: { direction: Direction; rate: number; active: boolean }) {
  const id = useId().replace(/:/g, "");
  const down = direction === "down";
  const color = down ? "#008aff" : "#855bff";
  const light = down ? "#33e3ff" : "#edaaff";
  const load = active && Number.isFinite(rate) ? Math.min(1, Math.log2(1 + Math.max(0, rate) * 6) / 9) : 0;
  return (
    <svg viewBox="0 0 460 216" preserveAspectRatio="none" aria-hidden="true" className={`signal-stem is-${direction}`}>
      <defs>
        <linearGradient id={id + "stroke"}>
          <stop stopColor={color} stopOpacity="0" />
          <stop offset=".25" stopColor={color} stopOpacity=".13" />
          <stop offset=".56" stopColor={light} stopOpacity=".8" />
          <stop offset=".84" stopColor={color} />
          <stop offset="1" stopColor="white" />
        </linearGradient>
        <linearGradient id={id + "silk"}>
          <stop stopColor={color} stopOpacity="0" />
          <stop offset=".45" stopColor={light} stopOpacity=".15" />
          <stop offset=".83" stopColor={color} stopOpacity=".32" />
          <stop offset="1" stopColor={light} stopOpacity="0" />
        </linearGradient>
        <radialGradient id={id + "haze"}>
          <stop stopColor={light} stopOpacity=".58" /><stop offset="1" stopColor={color} stopOpacity="0" />
        </radialGradient>
      </defs>
      <g className="signal-envelope" style={{ transform: `scaleY(${.72 + .31 * load})` }}>
        <ellipse cx="374" cy="107" rx="199" ry="62" fill={`url(#${id}haze)`} opacity=".46" />
        <g className="signal-wake">
          <path fill={`url(#${id}silk)`} d="M0 75C157 -27 188 77 270 95S375 99 460 108C270 94 318 146 220 122S108 49 0 75Z" />
          <path fill={`url(#${id}silk)`} d="M0 140C112 241 253 76 345 105T460 112C305 68 302 152 185 165S32 140 0 140Z" opacity=".66" />
          <g fill="none" stroke={`url(#${id}stroke)`}>
            {threads.map((d, i) => <path key={d} d={d} strokeWidth={i === 5 ? 1.6 : .82} opacity={i === 5 ? 1 : .26} />)}
            <path d="M0 154C165 234 253 70 340 107S408 113 460 108" strokeWidth="1.2" opacity=".57" />
          </g>
          <g fill="none" stroke="white" strokeLinecap="round">
            <path d={threads[5]} strokeWidth="1.4" opacity=".8" />
            <path d={threads[2]} className="signal-pulse" pathLength="100" strokeWidth="3" />
            <path d={threads[6]} className="signal-pulse is-trailing" pathLength="100" strokeWidth="2.5" />
          </g>
        </g>
      </g>
    </svg>
  );
});

export function SignalField({ download, upload, live }: { download: number; upload: number; live: boolean }) {
  return <div className="signal-field" aria-hidden="true">
    <Stem direction="down" rate={download} active={live} />
    <Stem direction="up" rate={upload} active={live} />
  </div>;
}

import { memo, useId } from "react";
import type { TrafficPoint } from "../../platform/contracts";
import { baseline, chartWidth, timeline, trace } from "./timeline";

type Props = { samples?: TrafficPoint[]; id: string; hidden: boolean };

export const LinkHistory = memo(function LinkHistory({ samples, id, hidden }: Props) {
  const gradient = useId().replace(/:/g, "");
  const graph = !hidden && samples?.length ? timeline(samples, 30, id) : null;
  return (
    <svg aria-hidden="true" className="link-history" viewBox={`0 0 ${chartWidth} ${baseline}`} preserveAspectRatio="none">
      <defs>
        <linearGradient id={gradient} x2="0" y2="1">
          <stop stopColor="currentColor" stopOpacity=".25" /><stop offset="1" stopColor="currentColor" stopOpacity="0" />
        </linearGradient>
      </defs>
      {graph?.groups.map((group, i) => {
        const path = trace(group, "down", graph.y);
        return path && <g key={i}>
          <path d={path.fill} fill={`url(#${gradient})`} className="throughput-fill" />
          <path d={path.line} fill="none" stroke="currentColor" vectorEffect="non-scaling-stroke" className="throughput-line" />
        </g>;
      })}
    </svg>
  );
});

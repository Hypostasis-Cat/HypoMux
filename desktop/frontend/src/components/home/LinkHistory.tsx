import { memo, useId } from "react";
import type { TrafficPoint } from "../../platform/contracts";
import { baseline, chartWidth, timeline, trace } from "./timeline";

type Props = { samples?: TrafficPoint[]; id: string; name: string; hidden: boolean };

export const LinkHistory = memo(function LinkHistory({ samples, id, name, hidden }: Props) {
  const gradient = useId().replace(/:/g, "");
  const readings = hidden ? [] : samples?.map(sample => ({
    ...sample, download_bps: sample.links?.[id] ?? sample.links?.[name] ?? NaN, upload_bps: 0,
  })) ?? [];
  const { groups, y } = timeline(readings, 30);
  return (
    <svg aria-hidden="true" className="link-history" viewBox={`0 0 ${chartWidth} ${baseline}`} preserveAspectRatio="none">
      <defs>
        <linearGradient id={gradient} x2="0" y2="1">
          <stop stopColor="currentColor" stopOpacity=".25" /><stop offset="1" stopColor="currentColor" stopOpacity="0" />
        </linearGradient>
      </defs>
      {groups.map((group, i) => {
        const path = trace(group, "down", y);
        return path && <g key={i}>
          <path d={path.fill} fill={`url(#${gradient})`} className="throughput-fill" />
          <path d={path.line} fill="none" stroke="currentColor" vectorEffect="non-scaling-stroke" className="throughput-line" />
        </g>;
      })}
    </svg>
  );
});

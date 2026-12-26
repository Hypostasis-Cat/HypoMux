import { ArrowUpRight, Ban, EthernetPort, Layers, Shuffle, Split } from "lucide-react";
import { isRemoteExit } from "../state/multipath";

/** Shared egress vocabulary across the live inspector and routing editor. */
export function EgressIcon({ outbound }: { outbound: string }) {
  const kind = outbound === "aggregation" || outbound === "direct" || outbound === "reject" || outbound === "mixed"
    ? outbound : isRemoteExit(outbound) ? "multipath" : "adapter";
  const Icon = { aggregation: Layers, direct: ArrowUpRight, reject: Ban, mixed: Shuffle, adapter: EthernetPort, multipath: Split }[kind];
  return <Icon className="egress-icon" data-kind={kind} size={18} strokeWidth={1.8} aria-hidden="true" />;
}

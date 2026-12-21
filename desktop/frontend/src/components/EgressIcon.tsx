import { ArrowUpRight, Ban, EthernetPort, Layers, Shuffle } from "lucide-react";

/** Shared egress vocabulary across the live inspector and routing editor. */
export function EgressIcon({ outbound }: { outbound: string }) {
  const kind = outbound === "aggregation" || outbound === "direct" || outbound === "reject" || outbound === "mixed"
    ? outbound : "adapter";
  const Icon = { aggregation: Layers, direct: ArrowUpRight, reject: Ban, mixed: Shuffle, adapter: EthernetPort }[kind];
  return <Icon className="egress-icon" data-kind={kind} size={18} strokeWidth={1.8} aria-hidden="true" />;
}

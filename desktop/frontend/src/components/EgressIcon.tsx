/** Shared egress vocabulary across the live inspector and routing editor. */
export function EgressIcon({ outbound }: { outbound: string }) {
  const kind = outbound === "aggregation" || outbound === "direct" || outbound === "reject" || outbound === "mixed"
    ? outbound : "adapter";
  return (
    <svg className="egress-icon" data-kind={kind} width="18" height="18" viewBox="0 0 20 20"
      fill="none" stroke="currentColor" strokeWidth="1.6" strokeLinecap="round" strokeLinejoin="round" aria-hidden="true">
      {kind === "aggregation" && <path d="M2 6l8-4 8 4-8 4z M2 10l8 4 8-4 M2 14l8 4 8-4" />}
      {kind === "direct" && <path d="M4 16 16 4 M6 4h10v10" />}
      {kind === "reject" && <><circle cx="10" cy="10" r="7.4" /><path d="M5 5l10 10" /></>}
      {kind === "adapter" && <path d="M3 4h14v10h-4v3H7v-3H3z M7 4v4 M10 4v4 M13 4v4" />}
      {kind === "mixed" && <path d="M3 15h3c4 0 4-10 8-10h3m-3-3 3 3-3 3M3 5h3c4 0 4 10 8 10h3m-3-3 3 3-3 3" />}
    </svg>
  );
}

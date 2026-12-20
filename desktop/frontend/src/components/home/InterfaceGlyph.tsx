import type { AdapterView } from "../../platform/contracts";

export type Interface = Pick<AdapterView, "kind" | "is_virtual">;
export function InterfaceGlyph({ adapter }: { adapter: Interface }) {
  return (
    <svg viewBox="0 0 28 28" aria-hidden="true" stroke="currentColor" fill="none" strokeWidth="2.35" strokeLinejoin="round" strokeLinecap="round">
      {adapter.kind === "wifi"
        ? <><path d="M2 10a17 17 0 0 1 24 0M6.4 14.4a10.8 10.8 0 0 1 15.2 0M10.6 18.6a4.9 4.9 0 0 1 6.8 0" /><circle cx="14" cy="22" r="1.4" fill="currentColor" /></>
        : adapter.is_virtual ? <path d="M6 10a4.5 4.5 0 1 0 0 9h16a5 5 0 0 0-1-10A7.5 7.5 0 0 0 6 10Z" />
        : <path d="M3 5h22v14h-5v4H8v-4H3zM8 5v6m4-6v6m4-6v6m4-6v6" />}
    </svg>
  );
}

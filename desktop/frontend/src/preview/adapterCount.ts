export function previewAdapterCount(fallback: number) {
  const raw = new URLSearchParams(location.search).get("adapters");
  if (raw === null || !/^\d+$/.test(raw)) return fallback;
  const count = Number(raw);
  return count <= 32 ? count : fallback;
}

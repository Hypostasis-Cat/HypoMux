import { useEffect, useMemo, useReducer } from "react";
import type { AdapterView, DiagnosticCheck, DiagnosticResult } from "../platform/services";

const validity = 60_000;

export const isFamilyCheck = (check: DiagnosticCheck) =>
  check.key === "ipv4_connectivity" || check.key === "ipv6_connectivity";

export function diagnosticStatus(result: DiagnosticResult) {
  if (result.checks?.some(check => check.key === "environment")) return "changed";
  const paths = result.checks?.filter(isFamilyCheck) ?? [];
  if (paths.some(path => path.level === "pass") && paths.some(path => path.level !== "pass")) return "mixed";
  return result.status;
}

// Expire badges and idle Home metrics even without another telemetry event.
// The report itself stays available until the next run.
export function useDiagnosticIndex(results: readonly DiagnosticResult[] | null) {
  const [revision, expire] = useReducer(value => value + 1, 0);
  const index = useMemo(() => {
    const now = Date.now();
    const byID = new Map<string, DiagnosticResult>();
    let until = Infinity;
    for (const result of results ?? []) {
      const measured = Date.parse(result.completed_at);
      if (!(measured <= now && measured + validity > now)) continue;
      byID.set(result.adapter_id, result);
      until = Math.min(until, measured + validity);
    }
    return { byID, until };
  }, [results, revision]);
  useEffect(() => {
    if (!Number.isFinite(index.until)) return;
    const timer = window.setTimeout(expire, Math.max(0, index.until - Date.now()));
    return () => window.clearTimeout(timer);
  }, [index]);
  return index.byID;
}

// A saved probe is a short-lived sample, never an override of Core health.
export function currentDiagnostic(adapter: AdapterView, result: DiagnosticResult | undefined, now = Date.now()) {
  if (!result || !adapter.operational || result.status === "unverified") return undefined;
  const age = now - Date.parse(String(result.completed_at));
  if (!Number.isFinite(age) || age < 0 || age >= validity) return undefined;
  if (!result.address || result.address !== (adapter.address || adapter.source_ipv6)) return undefined;
  if (result.if_index !== undefined && result.if_index !== adapter.if_index) return undefined;
  if (result.ipv6_if_index !== undefined && result.ipv6_if_index !== adapter.ipv6_if_index) return undefined;
  const ipv6 = result.source_ipv6 ?? (result.address.includes(":") ? result.address : "");
  if (ipv6 !== (adapter.source_ipv6 ?? "") || diagnosticStatus(result) === "changed") return undefined;
  return result;
}

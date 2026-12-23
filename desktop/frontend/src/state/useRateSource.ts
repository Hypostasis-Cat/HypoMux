import { useEffect, useRef, useState } from "react";
import { isDesktopRuntime } from "../platform/runtime";
import { appServices, type CompleteAppSettings, type RateSource } from "../platform/services";
import type { EngineMode } from "./useEngineState";

const localKey = (mode: EngineMode) => "hypomux.home.rateSource." + mode;

function sourceFor(mode: EngineMode, value?: string | null): RateSource {
  if (value === "nic" || (mode === "tun" && value === "tun")) return value;
  return "aggregate";
}

function localSource(mode: EngineMode) {
  try {
    return sourceFor(mode, localStorage.getItem(localKey(mode)));
  } catch {
    return "aggregate" as const;
  }
}

async function save(patch: Partial<CompleteAppSettings>) {
  await appServices.settings.update(patch, Object.keys(patch));
}

// Import choices from the older WebView-only build once. A saved Agent
// preference, including an explicit "aggregate", always wins.
async function migrateLocalSources() {
  const proxy = localSource("proxy"), tun = localSource("tun");
  if (proxy === "nic" || tun !== "aggregate") {
    const current = await appServices.settings.get();
    const patch: Partial<CompleteAppSettings> = {};
    if (!current.proxy_rate_source && proxy === "nic") patch.proxy_rate_source = proxy;
    if (!current.tun_rate_source && tun !== "aggregate") patch.tun_rate_source = tun;
    if (Object.keys(patch).length) await save(patch);
  }
  try {
    localStorage.removeItem(localKey("proxy"));
    localStorage.removeItem(localKey("tun"));
  } catch { /* The Agent owns the selection even with WebView storage disabled. */ }
}

export function useRateSource(mode: EngineMode, committed: RateSource | undefined, onError: (error: unknown) => void) {
  const desktop = isDesktopRuntime();
  const [preview, setPreview] = useState(() => ({ proxy: localSource("proxy"), tun: localSource("tun") }));
  const writes = useRef<Promise<void> | null>(null);
  useEffect(() => {
    if (desktop && !writes.current) writes.current = migrateLocalSources().catch(onError);
  }, [desktop, onError]);

  const select = (source: RateSource) => {
    if (mode !== "tun" && source === "tun") return;
    if (desktop) {
      // Serialize fast clicks. Both Home and the tray switch on the Agent's
      // publication, so a failed write never leaves a local-only selection.
      const patch = { [mode + "_rate_source"]: source };
      writes.current = (writes.current ?? Promise.resolve()).then(() => save(patch)).catch(onError);
      return;
    }
    setPreview(previous => ({ ...previous, [mode]: source }));
    try {
      localStorage.setItem(localKey(mode), source);
    } catch { /* Browsers can disable storage. */ }
  };
  return [desktop ? sourceFor(mode, committed) : preview[mode], select] as const;
}

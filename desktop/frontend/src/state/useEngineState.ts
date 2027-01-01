import { designPreviewEnabled } from "../preview/enabled";
import { previewAdapterCount } from "../preview/adapterCount";
import { previewNIC } from "../preview/nicRates";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { currentDiagnostic, useDiagnosticIndex } from "./diagnosticEvidence";
import {
  appServices,
  type AdapterView,
  type AgentView,
  type DiagnosticResult,
  type EngineSnapshot,
  type TrafficPoint,
  type TunPreflightSnapshot,
  withServiceTimeout,
} from "../platform/services";
import { isDesktopRuntime } from "../platform/runtime";
import { adapterSaveInput, adapterSaveQueue } from "../platform/adapterSaveQueue";
import { startSerialPoll } from "../platform/serialPoll";
import { adapterListKey, lastLinkNotice, type HealthUpdate } from "./adapterRuntime";
import { PROXY_PREFERENCES_EVENT } from "./systemProxyTakeover";
import type { ProxySettings, TCPPathStatus } from "../platform/contracts";
import { ADAPTER_VISIBILITY_EVENT, selectVisibleAdapters, visibleHomeAdapters } from "./adapterVisibility";
import { emptyHistory, readHistory, sameIdleSnapshot } from "./telemetry";

export type EnginePhase = "stopped" | "waiting_network" | "starting" | "running" | "degraded" | "stopping" | "failed";
export type EngineMode = "proxy" | "tun";
export type AdapterHealth = "idle" | "healthy" | "unstable" | "cooldown" | "probing" | "failed";
export type AdapterFeedback = {
  status: "pending" | "success" | "error";
  changes: { id: string; name: string; selected?: boolean; weight?: number }[];
};

type AdapterEdit = {
  mode?: EngineMode;
  strategy?: string;
  selection?: Extract<HealthUpdate, { kind: "selection" }>["handle"];
};

function changesApplied(changes: AdapterFeedback["changes"], adapters: AdapterView[]) {
  const byID = new Map(adapters.map(item => [item.id, item]));
  return changes.every(change => {
    const item = byID.get(change.id);
    return item !== undefined &&
      (change.selected === undefined || item.selected === change.selected) &&
      (change.weight === undefined || item.weight === change.weight);
  });
}
export const HOME_TELEMETRY_POLL_MS = 800;
// The desktop bridge owns a 200 s budget for start, cancellation and
// rollback. Only guard a bridge that never settles, then re-read the Agent.
const OPERATION_GUARD_MS = 210_000;

export const shouldPollEngineSnapshot = (
  _transitioning: boolean,
  localOperationActive: boolean,
  preview: boolean,
  adapterSavePending: boolean,
) => !localOperationActive && !preview && !adapterSavePending;

export type HomeAdapter = AdapterView & {
  downloadBPS: number;
  uploadBPS: number;
  connections: number;
  bytesDown: number;
  bytesUp: number;
  health: AdapterHealth;
  latencyMS?: number;
  jitterMS?: number;
  lossRate?: number;
  ipv4Health?: string;
  ipv6Health?: string;
  ipv4TCP?: TCPPathStatus;
  ipv6TCP?: TCPPathStatus;
  ipv4RetryAt?: string;
  ipv6RetryAt?: string;
  retryAt?: string;
};

const emptySnapshot = (mode: EngineMode = "proxy"): EngineSnapshot => ({
  phase: "stopped",
  mode,
  weighted: false,
  core_connected: false,
  core_elevated: false,
  download_bps: 0,
  upload_bps: 0,
  connections: 0,
  session_bytes: 0,
  adapters: [],
  sampled_at: new Date().toISOString(),
});

const previewAdapter = (index: number): AdapterView => {
  const sharedGatewayFixture =
    new URLSearchParams(window.location.search).get("fixture") === "visual-qa" && index < 2;
  const subnet = sharedGatewayFixture ? 10 : index + 1;
  return {
    id: index === 0 ? "Ethernet" : index === 1 ? "WLAN" : `Adapter ${index + 1}`,
    name: index === 0 ? "以太网" : index === 1 ? "WLAN" : `虚拟链路 ${index + 1}`,
    description: index === 0 ? "Realtek PCIe 2.5GbE" : index === 1 ? "Intel Wi-Fi 6E AX211" : "浏览器容量验证数据",
    address: `192.168.${subnet}.${100 + index}`,
    prefix_length: 24,
    if_index: 10 + index,
    dns_servers: [],
    gateway: `192.168.${subnet}.1`,
    metric: 25 + index,
    automatic_metric: true,
    selected: index < 2,
    allowed: index < 2,
    weight: index === 0 ? 3 : index === 1 ? 2 : 1,
    kind: index % 2 === 0 ? "ethernet" : "wifi",
    operational: true,
  };
};

function browserFixtureCount() {
  return previewAdapterCount(2);
}

function browserFixturePhase(): EnginePhase {
  const value = new URLSearchParams(window.location.search).get("engine");
  return value === "waiting_network" || value === "starting" || value === "running" || value === "degraded" || value === "stopping" || value === "failed"
    ? value
    : "stopped";
}

function browserThroughputFixture() {
  if (new URLSearchParams(window.location.search).get("throughput") !== "demo") return undefined;
  return [
    23, 32, 51, 63, 56, 46, 43, 40, 55, 53, 61, 57, 74, 93, 104,
    91, 73, 84, 87, 73, 57, 51, 34, 38, 41, 34, 24, 21, 36, 50,
    42, 47, 61, 78, 85, 72, 76, 89, 108, 103, 90, 77, 78, 91, 80,
    72, 64, 60, 68, 84, 88, 86, 105, 119, 114, 118, 110, 119, 133, 128.6,
  ];
}

const isBrowserPreview = () => {
  const explicitVisualQA = new URLSearchParams(window.location.search).get("fixture") === "visual-qa";
  return !isDesktopRuntime() && !designPreviewEnabled() && (import.meta.env.DEV || explicitVisualQA);
};

const previewTunPreflight = (selected: AdapterView[]): TunPreflightSnapshot => {
  const foreign = new URLSearchParams(window.location.search).get("tun_preflight") === "foreign";
  const issues = [
    ...(foreign ? [{
      code: "foreign_tun",
      level: "warning",
      title: "第三方虚拟隧道正在接管默认路由",
      detail: "检测到 Clash。路由重叠不代表一定无法共存，仍可继续启动；若实际无法联网，请停止 HypoMux 或调整隧道路由。",
    }] : []),
    ...(selected.length > 1 ? [{
      code: "shared_lan_gateway",
      level: "warning",
      title: "所选网卡共用子网和默认网关",
      detail: "以太网与 WLAN 同属 192.168.10.0/24，且共用网关 192.168.10.1；允许继续，但无法保证独立出口。",
    }] : []),
  ];
  return {
    ready: true,
    checked_at: new Date().toISOString(),
    selected_adapter_ids: selected.map((adapter) => adapter.id),
    host_elevated: false,
    privilege_broker_available: true,
    engine_available: true,
    sing_box_available: true,
    wfp_ready: true,
    wfp_detail: "FwpmEngineOpen0 succeeded",
    strict_route_requested: true,
    effective_strict_route: true,
    shared_gateway_risks: selected.length > 1 ? ["以太网与 WLAN 共用网关 192.168.10.1"] : [],
    network_risks: [],
    issues,
  };
};

export const phaseText: Record<EnginePhase, string> = {
  stopped: "核心待命",
  waiting_network: "等待网络",
  starting: "正在建立聚合通道",
  running: "聚合引擎运行中",
  degraded: "聚合引擎降级运行",
  stopping: "正在安全停止",
  failed: "聚合核心异常",
};

const healthValue = (value: string | undefined): AdapterHealth => {
  if (
    value === "healthy" || value === "unstable" || value === "cooldown" ||
    value === "probing" || value === "failed"
  ) {
    return value;
  }
  return "idle";
};

export function useEngineState(
  onError: (message: string, retry?: () => void) => void,
  onTunPreflight?: (snapshot: TunPreflightSnapshot) => boolean | Promise<boolean>,
) {
  const [mode, setModeState] = useState<EngineMode>("proxy");
  const [weighted, setWeightedState] = useState(false);
  const [strategy, setStrategyState] = useState("round-robin");
  const strategyRef = useRef(strategy);
  const [phase, setPhase] = useState<EnginePhase>("stopped");
  const [snapshot, setSnapshot] = useState<EngineSnapshot>(() => emptySnapshot());
  const [telemetryError, setTelemetryError] = useState("");
  const [adapters, setAdapters] = useState<AdapterView[]>([]);
  const [loading, setLoading] = useState(true);
  const [rescanStatus, setRescanStatus] = useState<"idle" | "pending" | "success">("idle");
  const [changingEgress, setChangingEgress] = useState(false);
  const egressPending = useRef(false);
  const [adapterFeedback, setAdapterFeedback] = useState<AdapterFeedback | null>(null);
  const pendingEdits = useRef<AdapterFeedback["changes"]>([]);
  const [preview, setPreview] = useState(false);
  const [ports, setPorts] = useState({ socks: 10800, http: 10801 });
  const [systemProxyTakeover, setSystemProxyTakeover] = useState(true);
  const [hideVirtualAdapters, setHideVirtualAdapters] = useState(true);
  const [history, setHistory] = useState<TrafficPoint[]>(emptyHistory);
  const lastView = useRef<AgentView | undefined>(undefined);
  const [diagnostics, setDiagnostics] = useState<DiagnosticResult[]>([]);
  const mounted = useRef(true);
  const modeRef = useRef<EngineMode>(mode);
  const weightedRef = useRef(weighted);
  const adaptersRef = useRef<AdapterView[]>(adapters);
  const lastRuntimeFailure = useRef("");
  const operationActive = useRef<{ stopping: boolean; submitted: boolean } | null>(null);
  const snapshotEpoch = useRef(0);
  const telemetryRequest = useRef(0);
  const agentID = useRef<string | undefined>(undefined);
  const missedFirstView = useRef(false);
  const schedulingRevision = useRef(0);
  const inventoryRead = useRef(0);
  const latestLoad = useRef(0);
  const retryInventory = useRef(false);
  const diagnosticRead = useRef(0);
  const preferencesRevision = useRef(0);
  const rescan = useRef(false);
  const cleanupPending = phase === "failed" && snapshot.cleanup_pending === true;
  const transition = phase === "waiting_network" || phase === "starting" || phase === "stopping";
  const transitionRef = useRef(transition);
  const previewRef = useRef(preview);
  const onErrorRef = useRef(onError);
  modeRef.current = mode;
  weightedRef.current = weighted;
  strategyRef.current = strategy;
  adaptersRef.current = adapters;
  transitionRef.current = transition;
  previewRef.current = preview;
  onErrorRef.current = onError;

  useEffect(() => {
    if (rescanStatus !== "success") return;
    const timer = window.setTimeout(() => setRescanStatus("idle"), 1800);
    return () => window.clearTimeout(timer);
  }, [rescanStatus]);

  useEffect(() => {
    // A later refresh or external selection change must not leave a stale
    // success message beside a different authoritative selection.
    if (adapterFeedback?.status === "success" && !changesApplied(adapterFeedback.changes, adapters)) {
      setAdapterFeedback(null);
    }
  }, [adapters, adapterFeedback]);

  useEffect(() => {
    if (transition) {
      setAdapterFeedback((current) => current?.status === "pending" ? current : null);
    }
  }, [transition]);

  const applySnapshot = useCallback((
    next: EngineSnapshot,
    acceptDuringOperation = false,
    requestEpoch = snapshotEpoch.current,
    samples: TrafficPoint[] = emptyHistory,
  ) => {
    if (
      !mounted.current ||
      requestEpoch !== snapshotEpoch.current ||
      (operationActive.current && !acceptDuringOperation)
    ) return;
    const nextPhase = (Object.prototype.hasOwnProperty.call(phaseText, next.phase)
      ? next.phase
      : "failed") as EnginePhase;
    setSnapshot(previous => sameIdleSnapshot(previous, next) ? previous : next);
    setTelemetryError(next.stale ? next.reason || "Agent sample is stale" : "");
    setPhase(nextPhase);
    // A failed idle sample can be older than an acknowledged settings save.
    // While running, the last known active session still owns its mode.
    if (!next.stale || nextPhase === "running" || nextPhase === "degraded") {
      if (next.mode === "proxy" || next.mode === "tun") {
        modeRef.current = next.mode;
        setModeState(next.mode);
      }
      ++schedulingRevision.current;
      weightedRef.current = next.weighted;
      setWeightedState(next.weighted);
      const nextStrategy = next.strategy ?? (next.weighted ? "weighted" : "round-robin");
      setStrategyState(nextStrategy); strategyRef.current = nextStrategy;
    }
    setHistory(samples);
    const compatibilityNotice = next.reason?.startsWith("提示：") === true;
    if ((nextPhase === "failed" || nextPhase === "degraded" || compatibilityNotice) && next.reason && next.reason !== lastRuntimeFailure.current) {
      lastRuntimeFailure.current = next.reason;
      onErrorRef.current(next.reason);
    } else if (nextPhase === "running" && !compatibilityNotice) {
      lastRuntimeFailure.current = "";
    }
  }, []);

  const refreshTelemetry = useCallback(async (wait = false) => {
    const requestEpoch = snapshotEpoch.current;
    const requestID = ++telemetryRequest.current;
    try {
      const base = wait ? lastView.current : undefined;
      const request = base?.sequence
        ? appServices.engine.wait(base.sequence, base.history_keep === undefined ? undefined : base.agent_id)
        : appServices.engine.view();
      const view = await withServiceTimeout(request, 8_000, "读取聚合遥测 / Loading engine telemetry");
      if (requestID === telemetryRequest.current && requestEpoch === snapshotEpoch.current && mounted.current &&
          !operationActive.current && !adapterSaveQueue.isPending()) {
        const samples = readHistory(view, base);
        const reattached = missedFirstView.current || (view.agent_id && agentID.current && agentID.current !== view.agent_id);
        missedFirstView.current = false;
        agentID.current = view.agent_id;
        lastView.current = { ...view, history: samples };
        applySnapshot(view.snapshot, false, requestEpoch, samples);
        if (reattached) {
          // Refresh saved ports, inventory and subscribed pages once. Pending
          // routing drafts keep their existing conflict handling.
          setAdapterFeedback(null);
          setDiagnostics([]);
          window.dispatchEvent(new CustomEvent("hypomux:config-changed"));
        }
      }
    } catch (error) {
      if (mounted.current && requestID === telemetryRequest.current && requestEpoch === snapshotEpoch.current && !operationActive.current) {
        if (!agentID.current) missedFirstView.current = true;
        lastView.current = undefined;
        setTelemetryError(error instanceof Error ? error.message : String(error));
      }
    }
  }, [applySnapshot]);

  const load = useCallback(async (showError = true) => {
    if (isBrowserPreview()) {
      const fixtures = Array.from({ length: browserFixtureCount() }, (_, index) => previewAdapter(index));
      if (!mounted.current) return;
      adaptersRef.current = fixtures;
      setAdapters(fixtures);
      setPreview(true);
      setSystemProxyTakeover(new URLSearchParams(window.location.search).get("system_proxy") !== "manual");
      const throughputFixture = browserThroughputFixture();
      const phase = browserFixturePhase();
      const traffic = throughputFixture && (phase === "running" || phase === "degraded");
      const unit = 1024 ** 2;
      const history = traffic ? throughputFixture.map((rate, i) => ({
        at: new Date(Date.now() - (throughputFixture.length - 1 - i) * 1000).toISOString(),
        download_bps: rate * unit, upload_bps: (i === throughputFixture.length - 1 ? 4.6 : (6 + 3 * Math.sin(i / 1.45) + (i > 26 && i < 40 ? 12 * Math.sin((i - 26) / 14 * Math.PI) : 0))) * unit,
        links: { Ethernet: rate * unit * (0.66 + Math.sin(i / 2) * .07), WLAN: rate * unit * (0.34 - Math.sin(i / 2) * .07) },
      })).map((point, i) => ({
        ...point, nic: previewNIC(point.links, point.upload_bps, i),
        tun: { download_bps: point.download_bps, upload_bps: point.upload_bps },
      })) : [];
      const latest = history[history.length - 1];
      applySnapshot({
        ...emptySnapshot(new URLSearchParams(location.search).get("modeType") === "proxy" ? "proxy" : "tun"),
        phase,
        cleanup_pending: phase === "failed" && new URLSearchParams(location.search).get("cleanup") === "pending",
        strategy: "adaptive-throughput",
        started_at: traffic ? new Date(Date.now() - 1578000).toISOString() : undefined,
        download_bps: latest?.download_bps ?? 0,
        upload_bps: latest?.upload_bps ?? 0,
        nic: latest?.nic,
        tun: latest?.tun,
        connections: traffic ? 36 : 0,
        session_bytes: traffic ? 18.6 * 1024 ** 3 : 0,
        adapters: traffic ? Object.entries(latest.links).map(([id, rate], index) => ({
          id, download_bps: rate, upload_bps: (index ? 1.8 : 2.8) * unit, connections: index ? 13 : 23,
          bytes_down: 0, bytes_up: 0, health_state: "healthy",
        })) : [],
      }, false, snapshotEpoch.current, history);
      setLoading(false);
      return;
    }

    // Adapter/settings data is enough to paint the usable home page. Core
    // negotiation and diagnostics continue independently so a cold Core
    // process cannot hold the entire adapter list behind one spinner.
    const requestEpoch = snapshotEpoch.current;
    const inventory = ++inventoryRead.current;
    latestLoad.current = inventory;
    retryInventory.current = false;
    const evidence = ++diagnosticRead.current;
    const revision = adapterSaveQueue.currentRevision;
    const preferences = preferencesRevision.current;
    const scheduling = schedulingRevision.current;
    // Diagnostics are optional evidence: their failure must not discard a
    // successful telemetry sample or leave the live throughput at zero.
    void refreshTelemetry();
    const runtimeTask = appServices.diagnostics.latest().then((latestDiagnostics) => {
      if (!mounted.current || evidence !== diagnosticRead.current) return;
      setDiagnostics(latestDiagnostics.results ?? []);
    }).catch((error) => {
      if (showError && mounted.current && evidence === diagnosticRead.current) {
        onErrorRef.current(error instanceof Error ? error.message : String(error), () => void load());
      }
    });

    try {
      const [nextAdapters, settings] = await Promise.all([
        appServices.adapters.list(),
        appServices.settings.get(),
      ]);
      if (!mounted.current || requestEpoch !== snapshotEpoch.current || inventory !== inventoryRead.current ||
        !adapterSaveQueue.isCurrent(revision) || adapterSaveQueue.isPending()) return;
      adapterSaveQueue.acknowledgeReload(revision);
      setAdapters(nextAdapters ?? []);
      adaptersRef.current = nextAdapters ?? [];
      // The independent view request can already reflect a later CLI change
      // or a running session while the inventory is still being enumerated.
      if (scheduling === schedulingRevision.current) {
        if (settings.mode === "tun" || settings.mode === "proxy") {
          modeRef.current = settings.mode;
          setModeState(settings.mode);
        }
        setWeightedState(settings.weighted);
        const savedStrategy = settings.strategy ?? (settings.weighted ? "weighted" : "round-robin");
        setStrategyState(savedStrategy); strategyRef.current = savedStrategy;
        weightedRef.current = settings.weighted;
      }
      if (preferences === preferencesRevision.current) {
        setPorts({ socks: settings.socks_port, http: settings.http_port });
        setSystemProxyTakeover(settings.system_proxy_takeover);
      }
      setHideVirtualAdapters(settings.hide_virtual_adapters ?? true);
      setPreview(false);
    } catch (error) {
      if (mounted.current && requestEpoch === snapshotEpoch.current && inventory === inventoryRead.current) {
        retryInventory.current = true;
        if (showError) onErrorRef.current(error instanceof Error ? error.message : String(error), () => void load());
      }
    } finally {
      if (mounted.current && latestLoad.current === inventory) setLoading(false);
    }
    void runtimeTask;
  }, [applySnapshot, refreshTelemetry]);

  useEffect(() => {
    mounted.current = true;
    void load();
    let nextPoll = HOME_TELEMETRY_POLL_MS;
    const stopSnapshotPoll = startSerialPoll(async () => {
      nextPoll = HOME_TELEMETRY_POLL_MS;
      if (shouldPollEngineSnapshot(
        transitionRef.current,
        operationActive.current !== null,
        previewRef.current,
        adapterSaveQueue.isPending(),
      )) {
        await refreshTelemetry(true);
        // state.wait blocks at the Agent. Back off locally only while disconnected.
        if (lastView.current?.sequence) nextPoll = 48;
      }
    }, () => nextPoll);
    const stopAdapterPoll = startSerialPoll(async () => {
      if (transitionRef.current || previewRef.current || egressPending.current || rescan.current || adapterSaveQueue.isPending()) return;
      if (retryInventory.current) {
        // Retry all failed startup reads at the inventory cadence, never on
        // each telemetry tick and without repeating the first error notice.
        await load(false);
        return;
      }
      const requestEpoch = snapshotEpoch.current;
      const inventory = inventoryRead.current;
      const next = await appServices.adapters.list();
      if (mounted.current && requestEpoch === snapshotEpoch.current && inventory === inventoryRead.current &&
        !egressPending.current && !rescan.current && !adapterSaveQueue.isPending()) {
        setAdapters((current) => {
          const currentKey = adapterListKey(current);
          const nextKey = adapterListKey(next ?? []);
          if (currentKey === nextKey) return current;
          adaptersRef.current = next ?? [];
          return adaptersRef.current;
        });
      }
    }, 5000);
    return () => {
      mounted.current = false;
      stopSnapshotPoll();
      stopAdapterPoll();
    };
  }, [load, refreshTelemetry]);

  useEffect(() => {
    const applyPreferences = (event: Event) => {
      const saved = (event as CustomEvent<ProxySettings>).detail;
      ++preferencesRevision.current;
      setSystemProxyTakeover(saved.system_proxy_takeover);
      setPorts({ socks: saved.socks_port, http: saved.http_port });
    };
    window.addEventListener(PROXY_PREFERENCES_EVENT, applyPreferences);
    return () => window.removeEventListener(PROXY_PREFERENCES_EVENT, applyPreferences);
  }, []);

  useEffect(() => {
    const changed = () => {
      if (!operationActive.current && !adapterSaveQueue.isPending()) void load();
    };
    window.addEventListener("hypomux:config-changed", changed);
    return () => window.removeEventListener("hypomux:config-changed", changed);
  }, [load]);

  useEffect(() => {
    const onVisibilityChange = (event: Event) => {
      const enabled = (event as CustomEvent<boolean>).detail;
      if (typeof enabled === "boolean") setHideVirtualAdapters(enabled);
    };
    window.addEventListener(ADAPTER_VISIBILITY_EVENT, onVisibilityChange);
    return () => window.removeEventListener(ADAPTER_VISIBILITY_EVENT, onVisibilityChange);
  }, []);

  const persistAdapters = useCallback((next: AdapterView[], edit: AdapterEdit = {}) => {
    const { mode: nextMode = modeRef.current, strategy: nextStrategy = strategyRef.current, selection } = edit;
    if (!selection && (phase === "running" || phase === "degraded") && !next.some((adapter) => adapter.selected)) {
      onErrorRef.current(lastLinkNotice);
      return Promise.resolve(adaptersRef.current);
    }
    ++snapshotEpoch.current;
    const previous = new Map(adaptersRef.current.map(item => [item.id, item]));
    const pending = new Map(pendingEdits.current.map(change => [change.id, change]));
    for (const { id, name, selected, weight } of next) {
      const prior = previous.get(id);
      const membershipChanged = prior?.selected !== selected;
      const weightChanged = !selection && prior !== undefined && prior.weight !== weight;
      if (!membershipChanged && !weightChanged) continue;
      const change = { ...pending.get(id), id, name };
      if (membershipChanged) change.selected = selected;
      if (weightChanged) change.weight = weight;
      pending.set(id, change);
    }
    const feedbackChanges = [...pending.values()];
    pendingEdits.current = feedbackChanges;
    if (feedbackChanges.length) setAdapterFeedback({ status: "pending", changes: feedbackChanges });
    adaptersRef.current = next;
    setAdapters(next);
    if (preview) {
      if (feedbackChanges.length) setAdapterFeedback({ status: "success", changes: feedbackChanges });
      pendingEdits.current = [];
      return Promise.resolve(next);
    }
    const handle = selection ?? adapterSaveQueue.enqueue(adapterSaveInput(nextMode, nextStrategy === "weighted", next, nextStrategy));
    void handle.done.then((saved) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      const authoritative = saved ?? next;
      adaptersRef.current = authoritative;
      setAdapters(authoritative);
      if (feedbackChanges.length) {
        const applied = changesApplied(feedbackChanges, authoritative);
        setAdapterFeedback({ status: applied ? "success" : "error", changes: feedbackChanges });
      }
      pendingEdits.current = [];
    }).catch((error) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      if (feedbackChanges.length) setAdapterFeedback({ status: "error", changes: feedbackChanges });
      pendingEdits.current = [];
      if (!selection) onErrorRef.current(error instanceof Error ? error.message : String(error), () => {
        if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision) || operationActive.current) return;
        pendingEdits.current = feedbackChanges;
        void persistAdapters(next, { mode: nextMode, strategy: nextStrategy });
      });
      void load(false);
    });
    return handle.done;
  }, [load, preview, phase]);

  const applyHealthUpdate = useCallback((update: HealthUpdate) => {
    if (update.kind === "diagnostics") {
      ++diagnosticRead.current;
      setDiagnostics(update.results);
    } else if (update.kind === "selection") {
      // Share the already enqueued selection, including pending/error feedback.
      void persistAdapters(update.adapters, { selection: update.handle });
    } else {
      ++inventoryRead.current;
      adaptersRef.current = update.adapters;
      setAdapters(update.adapters);
    }
  }, [persistAdapters]);

  const setMode = useCallback((nextMode: EngineMode) => {
    setModeState(nextMode);
    modeRef.current = nextMode;
    void persistAdapters(adaptersRef.current, { mode: nextMode });
  }, [persistAdapters]);

  const setStrategy = useCallback((value: string) => {
    setStrategyState(value); strategyRef.current = value;
    const weighted = value === "weighted";
    setWeightedState(weighted); weightedRef.current = weighted;
    void persistAdapters(adaptersRef.current, { strategy: value });
  }, [persistAdapters]);
  const setWeighted = useCallback((value: boolean) => setStrategy(value ? "weighted" : "round-robin"), [setStrategy]);

  const toggleAdapter = useCallback((id: string, checked: boolean) => {
    void persistAdapters(adaptersRef.current.map((adapter) => adapter.id === id ? { ...adapter, selected: checked } : adapter));
  }, [persistAdapters]);

  const updateWeight = useCallback((id: string, value: number) => {
    if (!Number.isInteger(value) || value < 1 || value > 100) return;
    if (!adaptersRef.current.some(adapter => adapter.id === id && adapter.weight !== value)) return;
    void persistAdapters(adaptersRef.current.map((adapter) => adapter.id === id ? { ...adapter, weight: value } : adapter));
  }, [persistAdapters]);

  const selectAll = useCallback((checked: boolean) => {
    void persistAdapters(selectVisibleAdapters(adaptersRef.current, hideVirtualAdapters, checked));
  }, [persistAdapters, hideVirtualAdapters]);

  const refreshAdapters = useCallback(async () => {
    if (rescan.current || adapterSaveQueue.isPending() || operationActive.current || egressPending.current) return;
    rescan.current = true;
    const epoch = snapshotEpoch.current;
    const inventory = ++inventoryRead.current;
    setRescanStatus("pending");
    let applied = false;
    try {
      const refreshed = preview ? adaptersRef.current : await appServices.adapters.refresh() ?? [];
      if (mounted.current && inventory === inventoryRead.current && epoch === snapshotEpoch.current) {
        adaptersRef.current = refreshed;
        setAdapters(refreshed);
        applied = true;
      }
    } catch (error) {
      if (mounted.current && inventory === inventoryRead.current && epoch === snapshotEpoch.current) {
        onErrorRef.current(error instanceof Error ? error.message : String(error), () => void refreshAdapters());
      }
    } finally {
      rescan.current = false;
      if (mounted.current) setRescanStatus(applied ? "success" : "idle");
    }
  }, [preview]);

  const setEgressAllowed = useCallback(async (id: string, allowed: boolean) => {
    if (egressPending.current || transitionRef.current || operationActive.current) return;
    egressPending.current = true;
    setChangingEgress(true);
    ++snapshotEpoch.current;
    try {
      await adapterSaveQueue.flush();
      const next = preview
        ? adaptersRef.current.map(a => a.id === id ? { ...a, allowed } : a)
        : await appServices.adapters.allow(id, allowed);
      if (!mounted.current) return;
      adaptersRef.current = next ?? [];
      setAdapters(adaptersRef.current);
    } catch (error) {
      onErrorRef.current(error instanceof Error ? error.message : String(error));
    } finally {
      egressPending.current = false;
      if (mounted.current) setChangingEgress(false);
    }
  }, [preview]);

  const toggleEngine = useCallback(async () => {
    if (egressPending.current) return;
    const previous = operationActive.current;
    const cancelStart = phase === "waiting_network" || phase === "starting";
    if (phase === "stopping" || (previous && (!cancelStart || previous.stopping))) return;
    const operationEpoch = ++snapshotEpoch.current;
    const stopping = cancelStart || cleanupPending || phase === "running" || phase === "degraded";
    // During a local save or TUN preflight no start has reached the Agent yet.
    // Invalidating the ticket here keeps a late completion from starting it.
    if (cancelStart && previous && !previous.submitted) {
      operationActive.current = null;
      setPhase("stopped");
      return;
    }
    const ticket = { stopping, submitted: false };
    operationActive.current = ticket;
    const current = () => mounted.current && operationActive.current === ticket;
    let operationFailed = false;
    setPhase(stopping ? "stopping" : "starting");
    try {
      if (!stopping && !preview) {
        await adapterSaveQueue.flush();
        if (!current()) return;
      }
      let confirmationID: string | undefined;
      if (!stopping && mode === "tun") {
        let preflight: TunPreflightSnapshot;
        const selectedAdapters = adapters.filter((adapter) => adapter.selected);
        if (isBrowserPreview()) {
          preflight = previewTunPreflight(selectedAdapters);
        } else {
          preflight = await appServices.tun.preflight(selectedAdapters.map((adapter) => adapter.id));
        }
        if (!current()) return;
        const hasRisks = (preflight.issues ?? []).some((issue) => issue.level !== "info");
        const confirmed = hasRisks && onTunPreflight
          ? await onTunPreflight(preflight)
          : preflight.ready;
        if (!current()) return;
        if (!preflight.ready || !confirmed) {
          setPhase("stopped");
          return;
        }
        confirmationID = preflight.confirmation_id;
        if (!preview && !confirmationID) {
          throw new Error("TUN 预检结果无效，请重新检查 / Please run the TUN checks again");
        }
        if (
          isBrowserPreview() &&
          new URLSearchParams(window.location.search).get("uac") === "cancel"
        ) {
          throw new Error("用户取消了管理员权限请求");
        }
      }
      ticket.submitted = true;
      if (preview) {
        // Browser-only previews never issue a native network command.
        await new Promise(resolve => window.setTimeout(resolve, 620));
        applySnapshot({ ...emptySnapshot(mode), phase: stopping ? "stopped" : "running",
          weighted: weightedRef.current, strategy: strategyRef.current,
          started_at: stopping ? undefined : new Date().toISOString() }, true, operationEpoch);
        return;
      }
      if (!stopping && mode === "proxy") {
        // The Steam notice is advisory and must never sit on the engine's
        // critical startup path. Process discovery continues independently.
        void appServices.routing.listProcesses().then((processes) => {
          if (mounted.current && operationEpoch === snapshotEpoch.current && (processes ?? []).some((name) => name.toLowerCase() === "steam.exe")) {
            onError("检测到 Steam 正在运行，请重启 Steam 客户端以使多链路加速完全生效。");
          }
        }).catch(() => undefined);
      }
      const next = await withServiceTimeout(
        stopping ? appServices.engine.stop() : appServices.engine.start(mode, confirmationID),
        OPERATION_GUARD_MS,
        stopping ? "Stopping aggregation" : "Starting aggregation",
      );
      if (!current()) return;
      applySnapshot(next, true, operationEpoch);
      lastView.current = undefined;
      operationActive.current = null;
      void load(false);
    } catch (error) {
      if (!current()) return;
      operationFailed = true;
      // A transport error says nothing about the state of an accepted
      // command. Only a local failure before submission is reversible here.
      if (!ticket.submitted || preview) setPhase(phase);
      const message = error instanceof Error ? error.message : String(error);
      const elevationCancelled =
        message.includes("用户取消了管理员权限请求") ||
        message.includes("ERROR_CANCELLED") ||
        message.includes("operation was canceled by the user");
      if (!stopping && mode === "tun" && elevationCancelled) {
        onError("未获得管理员权限，聚合未启动");
      } else {
        onError(message);
      }
    } finally {
      if (operationActive.current === ticket) operationActive.current = null;
      if (operationFailed && mounted.current && !preview && operationEpoch === snapshotEpoch.current) {
        ++snapshotEpoch.current;
        lastView.current = undefined;
        await refreshTelemetry();
      }
    }
  }, [adapters, applySnapshot, cleanupPending, load, mode, onError, onTunPreflight, phase, preview, refreshTelemetry]);

  const selected = useMemo(() => adapters.filter((adapter) => adapter.selected), [adapters]);
  const diagnosticByID = useDiagnosticIndex(diagnostics);
  // Keep configuration and diagnostic results stable across traffic samples.
  // Links absent from the running session can reuse the complete idle row.
  const idleAdapters = useMemo<HomeAdapter[]>(
    () => adapters.map((adapter, index) => {
      const metricFixture = isBrowserPreview() && new URLSearchParams(window.location.search).get("metrics") === "demo";
      const diagnostic = metricFixture ? {
        status: "available", received: 4, sent: 4,
        avg_latency_ms: [8, 128.45, 999.99, 1234.56][index % 4],
        jitter_ms: 0, loss_rate: [0, 2.5, 33.333333333, 100][index % 4],
      } : currentDiagnostic(adapter, diagnosticByID.get(adapter.id));
      return {
        ...adapter,
        downloadBPS: 0, uploadBPS: 0, connections: 0, bytesDown: 0, bytesUp: 0, health: "idle",
        latencyMS: diagnostic && diagnostic.received > 0 ? diagnostic.avg_latency_ms : undefined,
        jitterMS: diagnostic && diagnostic.received > 1 ? diagnostic.jitter_ms : undefined,
        lossRate: diagnostic && diagnostic.sent > 0 && diagnostic.loss_rate >= 0 ? diagnostic.loss_rate : undefined,
      };
    }),
    [adapters, diagnosticByID],
  );
  const homeAdapters = useMemo(() => {
    if (!snapshot.adapters?.length) return idleAdapters;
    const runtimeByID = new Map(snapshot.adapters.map(link => [link.id, link]));
    return idleAdapters.map(adapter => {
      const runtime = runtimeByID.get(adapter.id);
      if (!runtime) return adapter;
      return {
        ...adapter,
        downloadBPS: runtime.download_bps ?? 0,
        uploadBPS: runtime.upload_bps ?? 0,
        connections: runtime.connections ?? 0,
        bytesDown: runtime.bytes_down ?? 0,
        bytesUp: runtime.bytes_up ?? 0,
        health: healthValue(runtime.health_state),
        ipv4Health: runtime.ipv4_health?.state,
        ipv6Health: runtime.ipv6_health?.state,
        ipv4TCP: runtime.ipv4_health?.tcp,
        ipv6TCP: runtime.ipv6_health?.tcp,
        ipv4RetryAt: runtime.ipv4_health?.cooldown_until,
        ipv6RetryAt: runtime.ipv6_health?.cooldown_until,
        retryAt: runtime.cooldown_until,
      };
    });
  }, [idleAdapters, snapshot.adapters]);
  const totalWeight = selected.reduce((sum, adapter) => sum + adapter.weight, 0);
  const activeProxy = (phase === "running" || phase === "degraded") && snapshot.mode === "proxy"
    ? snapshot.active_proxy : undefined;
  const visibleAdapters = useMemo(() => visibleHomeAdapters(homeAdapters, hideVirtualAdapters), [homeAdapters, hideVirtualAdapters]);

  return {
    visibleAdapters,
    applyHealthUpdate,
    adapterFeedback,
    hiddenAdapterCount: homeAdapters.length - visibleAdapters.length,
    hiddenSelectedCount: hideVirtualAdapters ? selected.filter((adapter) => adapter.is_virtual).length : 0,
    phase, cleanupPending, bindingRefresh: phase === "starting" ? snapshot.binding_refresh : undefined,
    mode, weighted, strategy, adapters: homeAdapters, selected, totalWeight, startedAt: snapshot.started_at,
    loading, refreshing: rescanStatus === "pending", refreshed: rescanStatus === "success", preview, transitioning: transition,
    coreConnected: snapshot.core_connected, coreVersion: snapshot.core_version ?? "—",
    coreElevated: snapshot.core_elevated,
    ports: activeProxy ? { http: activeProxy.http_port, socks: activeProxy.socks_port } : ports,
    systemProxyTakeover: activeProxy?.system_proxy_takeover ?? systemProxyTakeover,
    snapshot,
    nic: snapshot.nic,
    tun: snapshot.tun,
    rateSource: snapshot.rate_source,
    history,
    totalDownload: snapshot.download_bps,
    telemetryError, refreshTelemetry,
    totalUpload: snapshot.upload_bps,
    totalConnections: snapshot.connections,
    sessionBytes: snapshot.session_bytes,
    setMode, setWeighted, setStrategy, toggleEngine, toggleAdapter, setEgressAllowed, changingEgress, updateWeight, selectAll, refreshAdapters,
  };
}

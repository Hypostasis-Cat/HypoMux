import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import { currentDiagnostic } from "./diagnosticEvidence";
import {
  appServices,
  type AdapterView,
  type DiagnosticResult,
  type EngineSnapshot,
  type TrafficPoint,
  type TunPreflightSnapshot,
  withServiceTimeout,
} from "../platform/services";
import { isDesktopRuntime } from "../platform/runtime";
import { adapterSaveInput, adapterSaveQueue } from "../platform/adapterSaveQueue";
import { startSerialPoll } from "../platform/serialPoll";
import { adapterListKey } from "./adapterRuntime";
import { SYSTEM_PROXY_TAKEOVER_EVENT } from "./systemProxyTakeover";
import { ADAPTER_VISIBILITY_EVENT, selectVisibleAdapters, visibleHomeAdapters } from "./adapterVisibility";

export type EnginePhase = "stopped" | "starting" | "running" | "degraded" | "stopping" | "failed";
export type EngineMode = "proxy" | "tun";
export type AdapterHealth = "idle" | "healthy" | "unstable" | "cooldown" | "probing" | "failed";
export type AdapterFeedback = {
  status: "pending" | "success" | "error";
  changes: { id: string; name: string; selected: boolean }[];
};
export const HOME_TELEMETRY_POLL_MS = 800;

export const shouldPollEngineSnapshot = (
  transitioning: boolean,
  localOperationActive: boolean,
  preview: boolean,
  adapterSavePending: boolean,
) => (!transitioning || !localOperationActive) && !preview && !adapterSavePending;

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
  const value = Number(new URLSearchParams(window.location.search).get("adapters") ?? 2);
  return [0, 1, 2, 4, 8, 16, 32].includes(value) ? value : 2;
}

function browserFixturePhase(): EnginePhase {
  const value = new URLSearchParams(window.location.search).get("engine");
  return value === "starting" || value === "running" || value === "degraded" || value === "stopping" || value === "failed"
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
  return !isDesktopRuntime() && (import.meta.env.DEV || explicitVisualQA);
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
  const [snapshot, setSnapshot] = useState<EngineSnapshot>(emptySnapshot());
  const [telemetryError, setTelemetryError] = useState("");
  const [adapters, setAdapters] = useState<AdapterView[]>([]);
  const [loading, setLoading] = useState(true);
  const [refreshing, setRefreshing] = useState(false);
  const [changingEgress, setChangingEgress] = useState(false);
  const egressPending = useRef(false);
  const [adapterFeedback, setAdapterFeedback] = useState<AdapterFeedback | null>(null);
  const selectionChanges = useRef<AdapterFeedback["changes"]>([]);
  const [preview, setPreview] = useState(false);
  const [ports, setPorts] = useState({ socks: 10800, http: 10801 });
  const [systemProxyTakeover, setSystemProxyTakeover] = useState(true);
  const [hideVirtualAdapters, setHideVirtualAdapters] = useState(true);
  const [history, setHistory] = useState<TrafficPoint[]>([]);
  const sequence = useRef(0);
  const [diagnostics, setDiagnostics] = useState<DiagnosticResult[]>([]);
  const mounted = useRef(true);
  const modeRef = useRef<EngineMode>(mode);
  const weightedRef = useRef(weighted);
  const adaptersRef = useRef<AdapterView[]>(adapters);
  const lastRuntimeFailure = useRef("");
  const operationActive = useRef<{ stopping: boolean; submitted: boolean } | null>(null);
  const snapshotEpoch = useRef(0);
  const telemetryRequest = useRef(0);
  const transition = phase === "starting" || phase === "stopping";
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
    // A later refresh or external selection change must not leave a stale
    // success message beside a different authoritative selection.
    if (adapterFeedback?.status === "success" && adapterFeedback.changes.some((change) =>
      !adapters.some((adapter) => adapter.id === change.id && adapter.selected === change.selected),
    )) setAdapterFeedback(null);
  }, [adapters, adapterFeedback]);

  useEffect(() => {
    if (phase === "starting" || phase === "stopping") {
      setAdapterFeedback((current) => current?.status === "pending" ? current : null);
    }
  }, [phase]);

  const applySnapshot = useCallback((
    next: EngineSnapshot,
    acceptDuringOperation = false,
    requestEpoch = snapshotEpoch.current,
    samples: TrafficPoint[] = [],
  ) => {
    if (
      !mounted.current ||
      requestEpoch !== snapshotEpoch.current ||
      (operationActive.current && !acceptDuringOperation)
    ) return;
    const nextPhase = (["stopped", "starting", "running", "degraded", "stopping", "failed"].includes(next.phase)
      ? next.phase
      : "failed") as EnginePhase;
    setSnapshot(next);
    setTelemetryError(next.stale ? next.reason || "Agent sample is stale" : "");
    setPhase(nextPhase);
    if (next.mode === "proxy" || next.mode === "tun") {
      setModeState(next.mode);
    }
    setWeightedState(next.weighted);
    const nextStrategy = next.strategy ?? (next.weighted ? "weighted" : "round-robin");
    setStrategyState(nextStrategy); strategyRef.current = nextStrategy;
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
      const request = wait && sequence.current ? appServices.engine.wait(sequence.current) : appServices.engine.view();
      const view = await withServiceTimeout(request, 8_000, "读取聚合遥测 / Loading engine telemetry");
      if (requestID === telemetryRequest.current && requestEpoch === snapshotEpoch.current && mounted.current && !operationActive.current) {
        sequence.current = view.sequence;
        applySnapshot(view.snapshot, false, requestEpoch, view.history);
      }
    } catch (error) {
      if (mounted.current && requestID === telemetryRequest.current && requestEpoch === snapshotEpoch.current && !operationActive.current) {
        sequence.current = 0;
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
      })) : [];
      const latest = history[history.length - 1];
      applySnapshot({
        ...emptySnapshot(new URLSearchParams(location.search).get("modeType") === "proxy" ? "proxy" : "tun"),
        phase,
        strategy: "adaptive-throughput",
        started_at: traffic ? new Date(Date.now() - 1578000).toISOString() : undefined,
        download_bps: latest?.download_bps ?? 0,
        upload_bps: latest?.upload_bps ?? 0,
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
    // Diagnostics are optional evidence: their failure must not discard a
    // successful telemetry sample or leave the live throughput at zero.
    void refreshTelemetry();
    const runtimeTask = appServices.diagnostics.latest().then((latestDiagnostics) => {
      if (!mounted.current || requestEpoch !== snapshotEpoch.current) return;
      setDiagnostics(latestDiagnostics.results ?? []);
    }).catch((error) => {
      if (showError) {
        onErrorRef.current(error instanceof Error ? error.message : String(error), () => void load());
      }
    });

    try {
      const [nextAdapters, settings] = await Promise.all([
        appServices.adapters.list(),
        appServices.settings.get(),
      ]);
      if (!mounted.current || requestEpoch !== snapshotEpoch.current) return;
      setAdapters(nextAdapters ?? []);
      adaptersRef.current = nextAdapters ?? [];
      if (settings.mode === "tun" || settings.mode === "proxy") setModeState(settings.mode);
      setWeightedState(settings.weighted);
      const savedStrategy = settings.strategy ?? (settings.weighted ? "weighted" : "round-robin");
      setStrategyState(savedStrategy); strategyRef.current = savedStrategy;
      weightedRef.current = settings.weighted;
      setPorts({ socks: settings.socks_port, http: settings.http_port });
      setSystemProxyTakeover(settings.system_proxy_takeover);
      setHideVirtualAdapters(settings.hide_virtual_adapters ?? true);
      setPreview(false);
    } catch (error) {
      if (showError) {
        onErrorRef.current(error instanceof Error ? error.message : String(error), () => void load());
      }
    } finally {
      if (mounted.current) setLoading(false);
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
        if (sequence.current) nextPoll = 48;
      }
    }, () => nextPoll);
    const stopAdapterPoll = startSerialPoll(async () => {
      if (transitionRef.current || previewRef.current || egressPending.current || adapterSaveQueue.isPending()) return;
      const requestEpoch = snapshotEpoch.current;
      const next = await appServices.adapters.list();
      if (mounted.current && requestEpoch === snapshotEpoch.current && !egressPending.current && !adapterSaveQueue.isPending()) {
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
    const handleTakeoverChange = (event: Event) => {
      const enabled = (event as CustomEvent<boolean>).detail;
      if (typeof enabled === "boolean") setSystemProxyTakeover(enabled);
    };
    window.addEventListener(SYSTEM_PROXY_TAKEOVER_EVENT, handleTakeoverChange);
    return () => window.removeEventListener(SYSTEM_PROXY_TAKEOVER_EVENT, handleTakeoverChange);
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

  const persistAdapters = useCallback((next: AdapterView[], nextMode = modeRef.current, nextWeighted = weightedRef.current, nextStrategy = strategyRef.current) => {
    if ((phase === "running" || phase === "degraded") && !next.some((adapter) => adapter.selected)) {
      onErrorRef.current("聚合运行时至少需要保留一张参与网卡 / Keep at least one adapter enabled while aggregation is running.");
      return Promise.resolve(adaptersRef.current);
    }
    ++snapshotEpoch.current;
    const changes = next.filter((adapter) =>
      adaptersRef.current.find((previous) => previous.id === adapter.id)?.selected !== adapter.selected,
    );
    const pendingChanges = new Map(selectionChanges.current.map((change) => [change.id, change]));
    changes.forEach(({ id, name, selected }) => pendingChanges.set(id, { id, name, selected }));
    selectionChanges.current = [...pendingChanges.values()];
    const feedbackChanges = selectionChanges.current;
    if (feedbackChanges.length) setAdapterFeedback({ status: "pending", changes: feedbackChanges });
    adaptersRef.current = next;
    setAdapters(next);
    if (preview) {
      if (feedbackChanges.length) setAdapterFeedback({ status: "success", changes: feedbackChanges });
      selectionChanges.current = [];
      return Promise.resolve(next);
    }
    const handle = adapterSaveQueue.enqueue(adapterSaveInput(nextMode, nextWeighted, next, nextStrategy));
    void handle.done.then((saved) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      const authoritative = saved ?? next;
      adaptersRef.current = authoritative;
      setAdapters(authoritative);
      if (feedbackChanges.length) {
        const applied = feedbackChanges.every((change) =>
          authoritative.some((adapter) => adapter.id === change.id && adapter.selected === change.selected),
        );
        setAdapterFeedback({ status: applied ? "success" : "error", changes: feedbackChanges });
      }
      selectionChanges.current = [];
    }).catch((error) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      if (feedbackChanges.length) setAdapterFeedback({ status: "error", changes: feedbackChanges });
      selectionChanges.current = [];
      onErrorRef.current(error instanceof Error ? error.message : String(error), () => {
        selectionChanges.current = feedbackChanges;
        void persistAdapters(next, nextMode, nextWeighted, nextStrategy);
      });
      void load(false);
    });
    return handle.done;
  }, [load, preview, phase]);

  const setMode = useCallback((nextMode: EngineMode) => {
    setModeState(nextMode);
    modeRef.current = nextMode;
    void persistAdapters(adaptersRef.current, nextMode, weightedRef.current);
  }, [persistAdapters]);

  const setStrategy = useCallback((value: string) => {
    setStrategyState(value); strategyRef.current = value;
    const weighted = value === "weighted";
    setWeightedState(weighted); weightedRef.current = weighted;
    void persistAdapters(adaptersRef.current, modeRef.current, weighted, value);
  }, [persistAdapters]);
  const setWeighted = useCallback((value: boolean) => setStrategy(value ? "weighted" : "round-robin"), [setStrategy]);

  const toggleAdapter = useCallback((id: string, checked: boolean) => {
    void persistAdapters(adaptersRef.current.map((adapter) => adapter.id === id ? { ...adapter, selected: checked } : adapter));
  }, [persistAdapters]);

  const updateWeight = useCallback((id: string, value: number) => {
    if (!Number.isInteger(value) || value < 1 || value > 100) return;
    void persistAdapters(adaptersRef.current.map((adapter) => adapter.id === id ? { ...adapter, weight: value } : adapter));
  }, [persistAdapters]);

  const selectAll = useCallback((checked: boolean) => {
    void persistAdapters(selectVisibleAdapters(adaptersRef.current, hideVirtualAdapters, checked));
  }, [persistAdapters, hideVirtualAdapters]);

  const refreshAdapters = useCallback(async () => {
    setRefreshing(true);
    try {
      if (preview) {
        const refreshed = Array.from({ length: browserFixtureCount() }, (_, index) => previewAdapter(index));
        adaptersRef.current = refreshed;
        setAdapters(refreshed);
      } else {
        const refreshed = await appServices.adapters.refresh();
        if (mounted.current) {
          adaptersRef.current = refreshed ?? [];
          setAdapters(refreshed ?? []);
        }
      }
    } catch (error) {
      onErrorRef.current(error instanceof Error ? error.message : String(error), () => void refreshAdapters());
    } finally {
      if (mounted.current) setRefreshing(false);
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
    const cancelStart = phase === "starting";
    if (phase === "stopping" || (previous && (!cancelStart || previous.stopping))) return;
    const operationEpoch = ++snapshotEpoch.current;
    const stopping = cancelStart || phase === "running" || phase === "degraded";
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
        stopping ? appServices.engine.stop() : appServices.engine.start(mode),
        stopping ? 40_000 : 55_000,
        stopping ? "Stopping aggregation" : "Starting aggregation",
      );
      if (!current()) return;
      applySnapshot(next, true, operationEpoch);
      sequence.current = 0;
      operationActive.current = null;
      void load(false);
    } catch (error) {
      if (!current()) return;
      operationFailed = true;
      setPhase(stopping ? "running" : "stopped");
      const message = error instanceof Error ? error.message : String(error);
      const elevationCancelled =
        message.includes("用户取消了管理员权限请求") ||
        message.includes("ERROR_CANCELLED") ||
        message.includes("operation was canceled by the user");
      if (!stopping && mode === "tun" && elevationCancelled) {
        onError("未获得管理员权限，聚合未启动");
      } else {
        onError(message, () => void toggleEngine());
      }
    } finally {
      if (operationActive.current === ticket) operationActive.current = null;
      if (operationFailed && mounted.current && !preview) {
        const recoveryEpoch = ++snapshotEpoch.current;
        try {
          const recovered = await withServiceTimeout(
            appServices.engine.snapshot(),
            8_000,
            "Refreshing aggregation state",
          );
          applySnapshot(recovered, true, recoveryEpoch);
        } catch {
          if (mounted.current && recoveryEpoch === snapshotEpoch.current) {
            setTelemetryError("无法确认当前运行状态 / Unable to confirm current state");
          }
        }
      }
    }
  }, [adapters, applySnapshot, load, mode, onError, onTunPreflight, phase, preview]);

  const selected = useMemo(() => adapters.filter((adapter) => adapter.selected), [adapters]);
  const runtimeByID = useMemo(
    () => new Map((snapshot.adapters ?? []).map((adapter) => [adapter.id, adapter])),
    [snapshot.adapters],
  );
  const diagnosticByID = useMemo(
    () => new Map(diagnostics.map((result) => [result.adapter_id, result])),
    [diagnostics],
  );
  const homeAdapters: HomeAdapter[] = useMemo(
    () => adapters.map((adapter, index) => {
      const runtime = runtimeByID.get(adapter.id) ?? runtimeByID.get(adapter.name);
      const metricFixture = isBrowserPreview() && new URLSearchParams(window.location.search).get("metrics") === "demo";
      const diagnostic = metricFixture ? {
        status: "available", received: 4, sent: 4,
        avg_latency_ms: [8, 128.45, 999.99, 1234.56][index % 4],
        jitter_ms: 0, loss_rate: [0, 2.5, 33.333333333, 100][index % 4],
      } : currentDiagnostic(adapter, diagnosticByID.get(adapter.id));
      return {
        ...adapter,
        downloadBPS: runtime?.download_bps ?? 0,
        uploadBPS: runtime?.upload_bps ?? 0,
        connections: runtime?.connections ?? 0,
        bytesDown: runtime?.bytes_down ?? 0,
        bytesUp: runtime?.bytes_up ?? 0,
        health: healthValue(runtime?.health_state),
        ipv4Health: runtime?.ipv4_health?.state,
        ipv6Health: runtime?.ipv6_health?.state,
        latencyMS: diagnostic && diagnostic.received > 0 ? diagnostic.avg_latency_ms : undefined,
        jitterMS: diagnostic && diagnostic.received > 1 ? diagnostic.jitter_ms : undefined,
        lossRate: diagnostic && diagnostic.sent > 0 && diagnostic.loss_rate >= 0 ? diagnostic.loss_rate : undefined,
      };
    }),
    [adapters, diagnosticByID, runtimeByID],
  );
  const totalWeight = selected.reduce((sum, adapter) => sum + adapter.weight, 0);
  const visibleAdapters = useMemo(() => visibleHomeAdapters(homeAdapters, hideVirtualAdapters), [homeAdapters, hideVirtualAdapters]);

  return {
    visibleAdapters,
    adapterFeedback,
    hiddenAdapterCount: homeAdapters.length - visibleAdapters.length,
    hiddenSelectedCount: hideVirtualAdapters ? selected.filter((adapter) => adapter.is_virtual).length : 0,
    phase, mode, weighted, strategy, adapters: homeAdapters, selected, totalWeight, startedAt: snapshot.started_at,
    loading, refreshing, preview, transitioning: transition,
    coreConnected: snapshot.core_connected, coreVersion: snapshot.core_version ?? "—",
    coreElevated: snapshot.core_elevated,
    ports, systemProxyTakeover,
    history,
    totalDownload: snapshot.download_bps,
    telemetryError, refreshTelemetry,
    totalUpload: snapshot.upload_bps,
    totalConnections: snapshot.connections,
    sessionBytes: snapshot.session_bytes,
    setMode, setWeighted, setStrategy, toggleEngine, toggleAdapter, setEgressAllowed, changingEgress, updateWeight, selectAll, refreshAdapters,
  };
}

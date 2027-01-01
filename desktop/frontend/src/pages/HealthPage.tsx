import "./diagnostics.css";
import { Notice } from "../components/ui/Notice";
import { ServiceMessage } from "../components/ui/ServiceMessage";
import { designPreviewEnabled } from "../preview/enabled";
import { LocalTransfer } from "../components/aggregation/LocalTransfer";
import { CardLight, Panel } from "../components/ui/Surfaces";
import { Accordion, Button, Checkbox, Chip, ProgressBar, Spinner, Tabs, Tooltip } from "@heroui/react";
import { ArrowLeft, CircleAlert, CircleCheck, CircleMinus, CircleX, Activity, RefreshCw, Square, X } from "lucide-react";
import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { PageHeader } from "../components/shell/PageHeader";
import { PageActivity, usePageActive } from "../components/shell/PageActivity";
import { IconAction } from "../components/ui/IconAction";
import { useTabReveal } from "../components/ui/useTabReveal";
import {
  appServices,
  type AdapterView,
  type DiagnosticCheck,
  type DiagnosticResult,
  type DiagnosticSnapshot,
  withServiceTimeout,
} from "../platform/services";
import { useI18n } from "../i18n/i18n";
import { isDesktopRuntime } from "../platform/runtime";
import { adapterSaveQueue } from "../platform/adapterSaveQueue";
import { startSerialPoll } from "../platform/serialPoll";
import type { EnginePhase } from "../state/useEngineState";
import { adapterListKey, type HealthUpdate } from "../state/adapterRuntime";
import { currentDiagnostic, diagnosticStatus, isFamilyCheck, useDiagnosticIndex } from "../state/diagnosticEvidence";
import { MTUDetectionPage } from "./MTUDetectionPage";
import { NATDetectionPage } from "./NATDetectionPage";
import { isNATDetectionBlocked } from "./natDetectionPolicy";
import { diagnosticLabels, diagnosticViews, type DiagnosticView } from "./diagnosticViews";
import type { HealthNoticeIntent } from "./healthNotice";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { ServiceAlert } from "../components/notifications/ServiceAlert";

const isBrowserPreview = () => import.meta.env.DEV && !isDesktopRuntime();

const emptySnapshot = (): DiagnosticSnapshot => ({
  state: "idle",
  target_ip: "223.5.5.5",
  total: 0,
  completed: 0,
  results: [],
});

const previewAdapters = (): AdapterView[] => [
  {
    id: "Ethernet", name: "以太网", description: "Realtek PCIe 2.5GbE",
    address: "192.168.10.24", prefix_length: 24, if_index: 12, gateway: "192.168.10.1",
    dns_servers: ["223.5.5.5", "1.1.1.1"], metric: 25, automatic_metric: true,
    selected: true, weight: 3, kind: "ethernet", operational: true,
  },
  {
    id: "WLAN", name: "WLAN", description: "Intel Wi-Fi 6E AX211",
    address: "192.168.31.108", prefix_length: 24, if_index: 18, gateway: "192.168.31.1",
    dns_servers: ["192.168.31.1"], metric: 35, automatic_metric: true,
    selected: true, weight: 2, kind: "wifi", operational: true,
  },
];

const previewResult = (adapter: AdapterView, index: number): DiagnosticResult => ({
  adapter_id: adapter.id,
  name: adapter.name,
  address: adapter.address,
  source_ipv6: adapter.source_ipv6,
  status: index === 0 ? "available" : "unstable",
  loss_rate: index === 0 ? 0 : 10,
  avg_latency_ms: index === 0 ? 18 : 64,
  jitter_ms: index === 0 ? 7 : 126,
  sent: 10,
  received: index === 0 ? 10 : 9,
  target_ip: "223.5.5.5",
  bound_tcp_ok: true,
  bound_tcp_detail: `TCP 223.5.5.5:443 via ${adapter.address} (ifIndex ${adapter.if_index})`,
  checks: [
    { key: "source_binding", level: "pass", detail: adapter.address },
    { key: "gateway", level: "pass", detail: adapter.gateway ?? "" },
    { key: "dns", level: "pass", detail: (adapter.dns_servers ?? []).join(", ") },
    { key: "metric", level: "pass", detail: String(adapter.metric), mode: "auto" },
  ],
  completed_at: new Date().toISOString(),
});

function pathSummary(check: DiagnosticCheck, text: (zh: string, en: string) => string) {
  if (check.level === "pass") return text("TLS 已验证", "TLS verified");
  switch (check.reason) {
    case "local_ipv6_denied": return text("本机回环也被拒绝 (10013)", "Local loopback also denied (10013)");
    case "access_denied": return text("连接被拒绝 (10013)", "Access denied (10013)");
    case "address_unavailable": return text("源地址已失效，请重新扫描", "Source address unavailable. Rescan adapters.");
    case "no_route": return text("没有可用路由", "No route available");
    case "tls_timeout": return text("TLS 握手超时", "TLS handshake timed out");
    case "tls_certificate": return text("证书验证失败", "Certificate verification failed");
    case "timeout": return text("连接超时", "Connection timed out");
    default: return text("TLS 未验证", "TLS not verified");
  }
}

export function HealthPage({
  adapterRuntime,
  enginePhase,
  navigation,
  onBack,
  onHealthUpdate,
}: {
  adapterRuntime?: readonly AdapterView[];
  enginePhase?: EnginePhase;
  navigation?: { view: DiagnosticView };
  onBack?: () => void;
  onHealthUpdate?: (update: HealthUpdate) => void;
}) {
  const { locale } = useI18n();
  const active = usePageActive();
  const text = useCallback((zh: string, en: string) => locale === "en" ? en : zh, [locale]);
  const statusMeta = useMemo(() => ({
    available: {
      label: text("探测通过", "Probe passed"),
      color: "success" as const,
      description: text("至少一个绑定出口 TLS 探测通过；不代表所有网站、DNS 或聚合通道均正常。", "At least one bound TLS probe passed; this does not verify every site, DNS, or aggregation."),
    },
    mixed: {
      label: text("部分通过", "Mixed results"),
      color: "warning" as const,
      description: text("仅部分出口通过 TLS 验证。", "Only some paths passed TLS verification."),
    },
    changed: {
      label: text("请重测", "Retest"),
      color: "warning" as const,
      description: text("网卡信息已变化或无法复查，请重新体检。", "Adapter details changed or could not be checked. Run diagnostics again."),
    },
    unstable: {
      label: text("不稳定", "Unstable"),
      color: "warning" as const,
      description: text("ICMP 丢包或抖动偏高，使用时可能波动。", "ICMP loss or jitter is high and may cause fluctuations."),
    },
    unavailable: {
      label: text("未确认", "Unverified"),
      color: "warning" as const,
      description: text("旧版探测未通过，请重新体检以获取分层结果。", "An older probe failed. Run diagnostics again for layered results."),
    },
    limited: {
      label: text("部分连通", "Partial connectivity"),
      color: "warning" as const,
      description: text("收到 TCP 或 ICMP 响应，但 TLS 未通过；还不能确认应用可正常联网。", "TCP or ICMP responded, but TLS was not verified. Application connectivity remains unconfirmed."),
    },
    unverified: {
      label: text("未确认", "Unverified"),
      color: "warning" as const,
      description: text("本次未能确认出口可用；目标受限、网络变化或 TUN/VPN 干扰均可能影响结果，不能据此断定网卡断网。", "Egress could not be verified. Target restrictions, network changes, or TUN/VPN interference may affect the result; this does not prove an outage."),
    },
  }), [text]);
  const statusFor = (result: DiagnosticResult) =>
    statusMeta[diagnosticStatus(result) as keyof typeof statusMeta] ?? statusMeta.unverified;
  const checkLabels = useMemo<Record<string, string>>(() => ({
    source_binding: text("源地址与接口绑定", "Source address and interface binding"),
    ipv6_tcp: text("IPv6 出口连通性", "IPv6 egress connectivity"),
    gateway: text("默认网关", "Default gateway"),
    ipv4_connectivity: text("IPv4 TCP / TLS", "IPv4 TCP / TLS"),
    ipv6_connectivity: text("IPv6 TCP / TLS", "IPv6 TCP / TLS"),
    scope: text("结果适用范围", "Scope of results"),
    environment: text("网络环境变化", "Network environment changes"),
    dns: text("DNS 配置", "DNS configuration"),
    metric: text("路由跃点", "Route metric"),
  }), [text]);
  const [adapters, setAdapters] = useState<AdapterView[]>([]);
  const [snapshot, setSnapshot] = useState<DiagnosticSnapshot>(emptySnapshot);
  const [loading, setLoading] = useState(true);
  const [loadError, setLoadError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [syncing, setSyncing] = useState(false);
  const [preparing, setPreparing] = useState(false);
  const [canceling, setCanceling] = useState(false);
  const [preview, setPreview] = useState(false);
  const [engineRunning, setEngineRunning] = useState(false);
  const [healthView, setHealthView] = useState<DiagnosticView>(navigation?.view ?? "link");
  const tabNames = diagnosticLabels(text);
  const page = useTabReveal<HTMLElement>(diagnosticViews.indexOf(healthView), ".health-view-enter:not([hidden])");
  const heading = useRef<HTMLHeadingElement>(null);
  const lastRequest = useRef<typeof navigation>(undefined);
  useLayoutEffect(() => {
    if (!active || !navigation || lastRequest.current === navigation) return;
    lastRequest.current = navigation;
    setHealthView(navigation.view);
    heading.current?.focus({ preventScroll: true });
    if (page.current) page.current.scrollTop = 0;
  }, [active, navigation]);
  useLayoutEffect(() => {
    if (page.current) page.current.scrollTop = 0;
  }, [healthView]);
  const adaptersRef = useRef<AdapterView[]>([]);
  const adapterRuntimeRef = useRef(adapterRuntime);
  const adapterRuntimeKeyRef = useRef<string>(undefined);
  const enginePhaseRef = useRef(enginePhase);
  const diagnosticEpoch = useRef(0);
  const inventoryRead = useRef(0);
  const mounted = useRef(true);
  adapterRuntimeRef.current = adapterRuntime;
  enginePhaseRef.current = enginePhase;

  const { notify: pushNotification } = useAppNotifications();
  const notify = useCallback((title: string, message: string, intent: HealthNoticeIntent = "error") => {
    pushNotification({
      title,
      message,
      intent,
      dedupeKey: `health:${intent}:${title}`,
    });
  }, [pushNotification]);

  const load = useCallback(async () => {
    const epoch = diagnosticEpoch.current;
    const inventory = ++inventoryRead.current;
    const runtimeTask = enginePhaseRef.current === undefined
      ? withServiceTimeout(
        appServices.engine.snapshot(),
        10_000,
        text("读取 Core 状态", "Loading Core status"),
      ).then((engine) => {
        if (mounted.current && enginePhaseRef.current === undefined) setEngineRunning(isNATDetectionBlocked(engine.phase as EnginePhase));
      }).catch((error) => {
        if (mounted.current && !isBrowserPreview()) {
          notify(
            text("Core 状态暂不可用", "Core status is temporarily unavailable"),
            error instanceof Error ? error.message : String(error),
            "warning",
          );
        }
      })
      : Promise.resolve();
    try {
      const [nextAdapters, latest] = await withServiceTimeout(Promise.all([
        adapterRuntimeRef.current !== undefined
          ? Promise.resolve([...adapterRuntimeRef.current])
          : appServices.adapters.list(),
        appServices.diagnostics.latest(),
      ]), 10_000, text("读取网络体检数据", "Loading network diagnostics"));
      if (!mounted.current || epoch !== diagnosticEpoch.current) return;
      const authoritativeAdapters = adapterRuntimeRef.current !== undefined
        ? [...adapterRuntimeRef.current]
        : nextAdapters ?? [];
      if (inventoryRead.current === inventory && !adapterSaveQueue.isPending()) {
        setAdapters(authoritativeAdapters);
        adaptersRef.current = authoritativeAdapters;
      }
      setSnapshot(latest);
      setLoadError("");
      setPreview(false);
    } catch (error) {
      if (!mounted.current || epoch !== diagnosticEpoch.current) return;
      if (isBrowserPreview()) {
        const fixtures = previewAdapters();
        adaptersRef.current = fixtures;
        const showResults = new URLSearchParams(window.location.search).get("diagnostic") !== "empty";
        setAdapters(fixtures);
        setSnapshot(showResults ? {
          state: "completed",
          run_id: "browser-fixture",
          target_ip: "223.5.5.5",
          total: fixtures.length,
          completed: fixtures.length,
          results: fixtures.map(previewResult),
          started_at: new Date(Date.now() - 18_000).toISOString(),
          completed_at: new Date().toISOString(),
        } : emptySnapshot());
        setPreview(true);
      } else {
        setLoadError((error instanceof Error ? error.message : String(error)) || text("读取失败", "Read failed"));
      }
    } finally {
      if (mounted.current && epoch === diagnosticEpoch.current) setLoading(false);
    }
    void runtimeTask;
  }, [notify, text]);

  useEffect(() => {
    if (adapterRuntime === undefined) return;
    const nextKey = adapterListKey(adapterRuntime);
    if (adapterRuntimeKeyRef.current === nextKey) return;
    adapterRuntimeKeyRef.current = nextKey;
    const next = [...adapterRuntime];
    adaptersRef.current = next;
    setAdapters(next);
  }, [adapterRuntime]);

  useEffect(() => {
    if (enginePhase === undefined) return;
    setEngineRunning(isNATDetectionBlocked(enginePhase));
  }, [enginePhase]);

  const loadRef = useRef(load);
  loadRef.current = load;

  useEffect(() => {
    mounted.current = true;
    // 通过 ref 调用最新的 load，使语言切换重建回调时不会重新触发整页加载。
    void loadRef.current();
    return () => {
      mounted.current = false;
      diagnosticEpoch.current += 1;
    };
  }, []);

  // A run may have started in a previous UI process. Follow the Agent's
  // snapshot regardless of whether this page initiated the operation.
  // Transfers also depend on this state to unlock after a running link check.
  const followRun = active && (healthView === "link" || healthView === "transfer");
  useEffect(() => {
    if (preview || !followRun || snapshot.state !== "running") return;
    const epoch = diagnosticEpoch.current;
    let attached = true;
    const stop = startSerialPoll(async () => {
      const latest = await appServices.diagnostics.latest();
      if (!attached || !mounted.current || diagnosticEpoch.current !== epoch) return;
      setSnapshot(latest);
      setLoadError("");
    }, 400);
    return () => { attached = false; stop(); };
  }, [followRun, preview, snapshot.state]);

  useEffect(() => {
    if (snapshot.state === "running") return;
    setCanceling(false);
    if (!preview && snapshot.state === "completed") {
      onHealthUpdate?.({ kind: "diagnostics", results: snapshot.results ?? [] });
    }
  }, [onHealthUpdate, preview, snapshot]);

  const persistAdapters = useCallback((next: AdapterView[]) => {
    const read = ++inventoryRead.current;
    adaptersRef.current = next;
    setAdapters(next);
    if (preview) return Promise.resolve(next);
    const handle = adapterSaveQueue.enqueue({ selectedIDs: next.filter(adapter => adapter.selected).map(adapter => adapter.id) });
    setSyncing(true);
    onHealthUpdate?.({ kind: "selection", adapters: next, handle });
    void handle.done.then((saved) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      const authoritative = saved ?? next;
      adaptersRef.current = authoritative;
      setAdapters(authoritative);
    }).catch((error) => {
      if (!mounted.current || !adapterSaveQueue.isCurrent(handle.revision)) return;
      notify(text("未能同步网卡选择", "Unable to sync adapter selection"), error instanceof Error ? error.message : String(error));
      if (!onHealthUpdate) void load();
    }).finally(() => {
      if (mounted.current && read === inventoryRead.current) setSyncing(false);
    });
    return handle.done;
  }, [load, notify, onHealthUpdate, preview, text]);

  const setAll = useCallback((checked: boolean) => {
    void persistAdapters(adaptersRef.current.map((adapter) => ({ ...adapter, selected: checked })));
  }, [persistAdapters]);

  const refresh = useCallback(async () => {
    const read = ++inventoryRead.current;
    const revision = adapterSaveQueue.currentRevision;
    setRefreshing(true);
    try {
      if (preview) {
        const next = previewAdapters();
        adaptersRef.current = next;
        setAdapters(next);
      } else {
        const next = await appServices.adapters.refresh() ?? [];
        if (!mounted.current || read !== inventoryRead.current || !adapterSaveQueue.isCurrent(revision)) return;
        adaptersRef.current = next;
        setAdapters(next);
        onHealthUpdate?.({ kind: "rescan", adapters: next });
      }
    } catch (error) {
      notify(text("重新扫描失败", "Rescan failed"), error instanceof Error ? error.message : String(error));
    } finally {
      setRefreshing(false);
    }
  }, [notify, onHealthUpdate, preview, text]);

  const start = useCallback(async () => {
    const selected = adaptersRef.current.filter((adapter) => adapter.selected);
    if (selected.length === 0) {
      notify(
        text("尚未选择网卡", "No adapter selected"),
        text("请至少选择一张拥有有效 IPv4 或 IPv6 的活动网卡。", "Select at least one active adapter with a valid IPv4 or IPv6 address."),
        "warning",
      );
      return;
    }
    if (preview) {
      const epoch = ++diagnosticEpoch.current;
      setSnapshot({
        state: "running", run_id: "browser-fixture", target_ip: "223.5.5.5",
        total: selected.length, completed: 0, results: [], started_at: new Date().toISOString(),
      });
      window.setTimeout(() => {
        if (!mounted.current || epoch !== diagnosticEpoch.current) return;
        const final = {
          state: "completed", run_id: "browser-fixture", target_ip: "223.5.5.5",
          total: selected.length, completed: selected.length,
          results: selected.map(previewResult), started_at: new Date(Date.now() - 1500).toISOString(),
          completed_at: new Date().toISOString(),
        } satisfies DiagnosticSnapshot;
        setSnapshot(final);
        notify(
          text("网络体检完成", "Network diagnostics complete"),
          text(
            `已完成 ${final.completed} 张网卡的绑定链路检查。`,
            `Bound-path checks completed for ${final.completed} adapters.`,
          ),
          "success",
        );
      }, 850);
      return;
    }
    setPreparing(true);
    try {
      await adapterSaveQueue.flush();
    } catch (error) {
      notify(
        text("网卡选择尚未保存", "Adapter selection is not saved"),
        error instanceof Error ? error.message : String(error),
      );
      return;
    } finally {
      if (mounted.current) setPreparing(false);
    }
    if (!mounted.current) return;
    const confirmed = adaptersRef.current.filter(adapter => adapter.selected);
    if (!confirmed.length) return;
    setLoadError("");
    setSnapshot({
      state: "running", target_ip: "223.5.5.5", total: confirmed.length,
      completed: 0, results: [], started_at: new Date().toISOString(),
    });
    const runEpoch = ++diagnosticEpoch.current;
    try {
      const final = await appServices.diagnostics.run(confirmed.map((adapter) => adapter.id));
      if (!mounted.current || diagnosticEpoch.current !== runEpoch) return;
      if (final.state !== "running") diagnosticEpoch.current += 1;
      setSnapshot(final);
      if (final.state === "completed") {
        notify(
          text("网络体检完成", "Network diagnostics complete"),
          text(
            `已完成 ${final.completed} 张网卡的绑定链路检查。`,
            `Bound-path checks completed for ${final.completed} adapters.`,
          ),
          "success",
        );
      }
    } catch (error) {
      if (!mounted.current || diagnosticEpoch.current !== runEpoch) return;
      notify(text("网络体检失败", "Network diagnostics failed"), error instanceof Error ? error.message : String(error));
      const latest = await appServices.diagnostics.latest().catch(() => undefined);
      if (latest && mounted.current && diagnosticEpoch.current === runEpoch) {
        if (latest.state !== "running") diagnosticEpoch.current += 1;
        setSnapshot(latest);
      }
    }
  }, [notify, preview, text]);

  const cancel = useCallback(async () => {
    if (preview) {
      ++diagnosticEpoch.current;
      setSnapshot((current) => ({ ...current, state: "cancelled", completed_at: new Date().toISOString() }));
      return;
    }
    setCanceling(true);
    const epoch = diagnosticEpoch.current;
    try {
      const next = await appServices.diagnostics.cancel();
      if (mounted.current && epoch === diagnosticEpoch.current && next.state !== "running") {
        ++diagnosticEpoch.current;
        setSnapshot(next);
      }
    } catch (error) {
      if (!mounted.current || epoch !== diagnosticEpoch.current) return;
      setCanceling(false);
      notify(text("取消失败", "Cancel failed"), error instanceof Error ? error.message : String(error));
    }
  }, [notify, preview, text]);

  const results = snapshot.results ?? [];
  const selectedCount = adapters.filter((adapter) => adapter.selected).length;
  const running = snapshot.state === "running";
  const progress = snapshot.total > 0 ? snapshot.completed / snapshot.total : 0;
  const resultByID = useDiagnosticIndex(snapshot.results);
  const startButton = (
    <Button isDisabled={loading || refreshing || preparing || selectedCount === 0} onPress={start} size="sm">
      {preparing ? <Spinner size="sm" /> : <Activity size={17} />}
      {text("开始体检", "Start diagnostics")}
    </Button>
  );

  return (
    <main className="health-page" ref={page}>
      <Tabs className="health-tabs" selectedKey={healthView} onSelectionChange={key => setHealthView(key as DiagnosticView)}>
      <PageHeader
        title={text("网络诊断", "Diagnostics")} titleRef={heading} titleFocusable
        leading={onBack && <IconAction label={text("返回工具箱", "Back to toolbox")} onPress={onBack}><ArrowLeft size={18} /></IconAction>}
        segments={<nav className="health-subnav page-tabs" aria-label={text("诊断项目", "Diagnostic view")}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={text("诊断项目", "Diagnostic view")}>
              {diagnosticViews.map(id => <Tabs.Tab key={id} id={id}>{tabNames[id]}<Tabs.Indicator /></Tabs.Tab>)}
            </Tabs.List>
          </Tabs.ListContainer>
        </nav>}
        description={healthView === "link"
          ? text("逐张网卡验证 TCP 与 TLS。ICMP 未回应率只针对探测目标，不能用来判断实际业务丢包。", "Verify TCP and TLS per adapter. ICMP non-response applies only to the probe target, not application traffic.")
          : healthView === "mtu"
          ? text("检测所选网卡到目标地址的推荐 MTU，并按需应用或恢复。", "Detect a recommended MTU for an adapter and target, then apply or restore it.")
          : healthView === "nat"
          ? text("使用 RFC 5780 分析所选出口的 UDP 映射与过滤行为，并给出经典 NAT 类型。", "Analyze UDP mapping and filtering behavior over the selected egress using RFC 5780.")
          : text("使用同一文件对比单卡与多卡下载速度，也可直接下载文件。", "Compare single and combined link speeds with the same file or download it directly.")}
        actions={healthView !== "transfer" && <div className="health-heading-actions">
          {healthView === "mtu" ? <span>IPv4 · ICMP DF</span> : healthView === "nat" ? <span>RFC 5780 · UDP</span> : <span>{text("目标", "Target")} {snapshot.target_ip || "223.5.5.5"}</span>}
          {healthView === "link" && (running ? (
            <Button onPress={cancel} variant="secondary" size="sm" isDisabled={canceling}>
              {canceling ? <Spinner size="sm" /> : <Square size={17} />}{canceling ? text("正在取消…", "Canceling…") : text("取消体检", "Cancel")}
            </Button>
          ) : startButton)}
        </div>}
      />

      <Tabs.Panel id="link">
        <div className="health-link-page health-view-enter">
          <ServiceAlert source="health:load" message={loadError} status="danger"
            title={text("无法读取网络体检数据", "Unable to load network diagnostics")}
            retry={() => { setLoading(true); void load(); }} pending={loading} />
          <Panel className="health-adapter-surface">
        <div className="health-adapter-toolbar">
          <div>
            <strong>{text("参与体检的网卡", "Adapters to diagnose")}</strong>
            <span role="status">{syncing ? text("正在同步网卡选择…", "Syncing selection…") : text(
              `${selectedCount} / ${adapters.length} 已选择，与首页保持同步`,
              `${selectedCount} / ${adapters.length} selected, synced with Home`,
            )}</span>
          </div>
          <Button
            size="sm"
            isDisabled={loading || running || refreshing || preparing || engineRunning || adapters.length === 0}
            onPress={() => setAll(true)}
            variant="ghost"><CircleCheck size={17} />
            {text("全选", "Select all")}
          </Button>
          <Button
            size="sm"
            isDisabled={loading || running || refreshing || preparing || engineRunning || selectedCount === 0}
            onPress={() => setAll(false)}
            variant="ghost"><X size={17} />
            {text("取消全选", "Clear selection")}
          </Button>
          <Button size="sm" isDisabled={loading || running || engineRunning || refreshing || syncing || preparing} onPress={refresh} variant="ghost">{refreshing ? <Spinner size="sm" /> : <RefreshCw size={17} />}
            {text("重新扫描", "Rescan")}
          </Button>
        </div>
        <div className="health-adapter-list">
          {loading ? <span className="hm-loading" role="status"><Spinner size="sm" />{text("正在读取活动网卡", "Loading active adapters")}</span> : adapters.length === 0 ? (
            <div className="health-empty-inline">{text("未发现拥有有效 IPv4 或 IPv6 的活动网卡。", "No active adapter with a valid IPv4 or IPv6 address was found.")}</div>
          ) : adapters.map((adapter) => {
            const result = currentDiagnostic(adapter, resultByID.get(adapter.id));
            const badge = result && statusFor(result);
            return (
              <Checkbox key={adapter.id}
                  isSelected={adapter.selected}
                  isDisabled={running || engineRunning || refreshing || preparing}
                  onChange={checked => void persistAdapters(adaptersRef.current.map((item) =>
                    item.id === adapter.id ? { ...item, selected: checked } : item))}
                  aria-label={text(
                    `${adapter.selected ? "取消" : "选择"} ${adapter.name}`,
                    `${adapter.selected ? "Deselect" : "Select"} ${adapter.name}`,
                  )}>
                <Checkbox.Content className={`health-adapter-choice hm-card${adapter.selected ? " is-selected" : ""}`}>
                  <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                  <span className="health-adapter-info">
                    <span className="health-adapter-name">
                      <strong>{adapter.name}</strong>
                      {badge && <Chip color={badge.color} variant="soft" size="sm">{badge.label}</Chip>}
                    </span>
                    <small>{adapter.address || adapter.source_ipv6} · IF {adapter.address ? adapter.if_index : adapter.ipv6_if_index}</small>
                  </span>
                  <CardLight />
                </Checkbox.Content>
              </Checkbox>
            );
          })}
        </div>
        <Notice visible={!!engineRunning} intent="warning">{enginePhase === "waiting_network"
            ? text("正在等待网卡就绪。要更改选择，请先在首页取消等待。", "Waiting for adapters. Cancel the wait on Home to change the selection.")
            : text(
              "聚合运行期间网卡选择已锁定，仍可对当前选择执行体检。",
              "Adapter selection is locked while aggregation is running. You can still test the selected adapters.",
            )}</Notice>
          </Panel>

          <section className={`health-results${results.length === 0 ? " is-empty" : ""}`} aria-live="polite">
        <div className="health-results-heading">
          <div>
            <strong>{text("链路体检报告", "Link diagnostic report")}</strong>
            <span key={`${snapshot.state}-${snapshot.completed}-${results.length}`} className="motion-inline-swap">{running
              ? text(`正在检查 ${Math.min(snapshot.completed + 1, snapshot.total)} / ${snapshot.total}`, `Checking ${Math.min(snapshot.completed + 1, snapshot.total)} / ${snapshot.total}`)
              : text(`${results.length} 项结果`, `${results.length} results`)}</span>
          </div>
          {running && <ProgressBar value={progress} maxValue={1} aria-label={text("体检进度", "Diagnostic progress")}>
            <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
          </ProgressBar>}
          {snapshot.state === "cancelled" && <Chip color="warning" variant="soft" size="sm">{text("体检已取消", "Diagnostics cancelled")}</Chip>}
        </div>
        <Panel className="health-result-list">
          {running && results.length === 0 ? (
            <div key="health-running-empty" className="health-empty-result motion-state-content">
              <Spinner size="md" />
              <strong>{text("正在建立第一条绑定探测", "Starting the first bound probe")}</strong>
              <span>{text(
                "并行检测 ICMP 和多个绑定 TLS 目标；未通过时重试一次，IPv4 与 IPv6 分别验证。",
                "ICMP and multiple bound TLS targets are probed concurrently. Failed verification is retried once, with IPv4 and IPv6 checked separately.",
              )}</span>
            </div>
          ) : results.length === 0 ? (
            <div key="health-idle-empty" className="health-empty-result motion-state-content">
              <Activity size={17} />
              <strong>{text("尚无体检结果", "No diagnostic results")}</strong>
              <span>{text(
                "选择网卡后开始体检；报告保留本次探测证据，首页实时状态由运行中的核心提供。",
                "Select adapters and start diagnostics. This report preserves probe evidence; live Home status comes from the running Core.",
              )}</span>
              {startButton}
            </div>
          ) : results.map((result) => {
            const meta = statusFor(result);
            const paths = result.checks?.filter(isFamilyCheck) ?? [];
            const missingFamily = paths.length === 1 && result.source_ipv6 !== undefined
              ? (paths[0].key === "ipv4_connectivity" ? "IPv6" : "IPv4")
              : undefined;
            return (
              <article className="health-result-row" key={result.adapter_id} aria-label={result.name}>
                <div className="health-result-identity">
                  <strong>{result.name}</strong>
                  <Chip color={meta.color} variant="soft" size="sm">{meta.label}</Chip>
                  <span>{result.address} → {result.target_ip}</span>
                </div>
                <div className="health-metrics">
                  <span><small>{text("ICMP 未回应", "ICMP non-response")}</small><strong>{result.sent > 0 && result.loss_rate >= 0 ? `${result.loss_rate}%` : "—"}</strong></span>
                  <span><small>{text("平均延迟", "Average latency")}</small><strong>{result.received > 0 ? `${result.avg_latency_ms} ms` : "—"}</strong></span>
                  <span><small>{text("抖动", "Jitter")}</small><strong>{result.received > 1 ? `${result.jitter_ms} ms` : "—"}</strong></span>
                </div>
                <div className="health-result-summary">
                  {paths.length === 0 || meta === statusMeta.changed ? <strong>{meta.description}</strong> : (
                    <div className="health-paths">
                      {paths.map(path => (
                        <span key={path.key} className={path.level === "pass" ? "is-verified" : ""}>
                          {path.level === "pass" ? <CircleCheck size={15} aria-hidden /> : <CircleAlert size={15} aria-hidden />}
                          <strong>{path.key === "ipv4_connectivity" ? "IPv4" : "IPv6"}</strong>
                          {pathSummary(path, text)}
                        </span>
                      ))}
                      {missingFamily && (
                        <span className="is-untested">
                          <CircleMinus size={15} aria-hidden />
                          <strong>{missingFamily}</strong>
                          {text("无可用源地址，未探测", "No source address. Not tested.")}
                        </span>
                      )}
                    </div>
                  )}
                  <span>{text("检测时间", "Checked at")} · {result.completed_at ? new Date(String(result.completed_at)).toLocaleString(locale) : "—"}</span>
                  {paths.length === 0 && result.bound_tcp_detail && <span>
                    <ServiceMessage message={result.bound_tcp_detail} fallback={meta.description} />
                  </span>}
                </div>
                <Accordion className="health-checks">
                  <Accordion.Item id={result.adapter_id}>
                    <Accordion.Heading><Accordion.Trigger>{text("配置检查与探测证据", "Configuration checks and probe evidence")}<Accordion.Indicator /></Accordion.Trigger></Accordion.Heading>
                    <Accordion.Panel><Accordion.Body>
                      {(result.checks ?? []).map((check) => (
                        <div className={`health-check health-check-${check.level}`} key={check.key}>
                          {check.level === "pass" ? <CircleCheck size={16} /> : check.level === "fail" ? <CircleX size={16} /> : <CircleAlert size={16} />}
                          <strong>{checkLabels[check.key] ?? check.key}</strong>
                          <span>
                            {!check.detail ? text("未配置或未读取到", "Not configured or unavailable")
                              : check.key === "scope" ? text(check.detail,
                                "Only TCP/TLS to the test target was checked. DNS, other sites and aggregation may behave differently. A VPN, tunnel or firewall can affect the result.")
                              : check.key === "environment" ? text(check.detail,
                                "Network settings changed or could not be verified. Run diagnostics again.")
                              : check.key.endsWith("_connectivity") ? <ServiceMessage message={check.detail} fallback={pathSummary(check, text)} />
                              : check.detail}
                            {check.key === "metric" && check.detail
                              ? ` · ${check.mode === "auto" ? text("自动跃点", "Automatic metric") : text("固定跃点", "Fixed metric")}`
                              : ""}
                          </span>
                        </div>
                      ))}
                      {result.note && <div className="health-probe-note">ICMP: <ServiceMessage message={result.note}
                        fallback={result.note.includes("11010") ? "The target did not reply in time (11010). Other traffic may still work." : "Review the ICMP probe details."} /></div>}
                    </Accordion.Body></Accordion.Panel>
                  </Accordion.Item>
                </Accordion>
              </article>
            );
          })}
        </Panel>
          </section>
        </div>
      </Tabs.Panel>
      <Tabs.Panel id="mtu">
        <MTUDetectionPage adapters={adapters} enginePhase={enginePhase} loading={loading} preview={preview} text={text} />
      </Tabs.Panel>
      <Tabs.Panel id="nat">
        <NATDetectionPage
          adapters={adapters}
          enginePhase={enginePhase}
          loading={loading}
          preview={preview}
          text={text}
          notify={notify}
        />
      </Tabs.Panel>
      <Tabs.Panel id="transfer" shouldForceMount>
        <PageActivity.Provider value={active && healthView === "transfer"}>
          <div hidden={healthView !== "transfer"} className="health-view-enter">
            <LocalTransfer adapters={adapters} locked={loading || running || preparing || syncing || refreshing}
              loading={loading} engineRunning={engineRunning} preview={preview || designPreviewEnabled()}
              onSelectAdapters={() => {
                setHealthView("link");
                heading.current?.focus({ preventScroll: true });
              }} />
          </div>
        </PageActivity.Provider>
      </Tabs.Panel>
      </Tabs>
      {preview && (
        <Tooltip>
          <Tooltip.Trigger role="group" className="health-preview-label" aria-label={text("模拟数据", "Demo data")}>{text("模拟数据", "Demo data")}</Tooltip.Trigger>
          <Tooltip.Content>{text("浏览器预览不会发送真实网络探针", "Browser preview does not send real network probes")}</Tooltip.Content>
        </Tooltip>
      )}
    </main>
  );
}

import "./tools.css";
import { ServiceMessage } from "../components/ui/ServiceMessage";
import { Panel } from "../components/ui/Surfaces";
import { usePageActive } from "../components/shell/PageActivity";
import { Button, Chip, Tooltip } from "@heroui/react";
import { IconAction } from "../components/ui/IconAction";
import { Notice } from "../components/ui/Notice";
import { useTabReveal } from "../components/ui/useTabReveal";
import { Toggle } from "../components/ui/Toggle";
import { ArrowLeft, ArrowRight, ArrowUpRight, Download, Gauge, Activity, Waypoints, MoveHorizontal, Radio } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { SteamCDNPanel } from "../components/SteamCDNPanel";
import { HotspotPanel } from "../components/HotspotPanel";
import { HotspotQuickControl } from "../components/HotspotQuickControl";
import { PageHeader } from "../components/shell/PageHeader";
import { diagnosticLabels, diagnosticViews, type DiagnosticView } from "./diagnosticViews";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { useI18n } from "../i18n/i18n";
import { appServices, type SteamCDNStatus } from "../platform/services";

type Detail = "steam" | "hotspot";

function ToolTile({ id, name, openLabel, description, icon, entryRef, onOpen, children }: {
  id: Detail;
  name: string;
  openLabel: string;
  description: string;
  icon: ReactNode;
  entryRef: Ref<HTMLButtonElement>;
  onOpen: () => void;
  children: ReactNode;
}) {
  const en = useI18n().locale === "en";
  const title = id + "-tool-title";
  return (
    <Panel className="toolbox-tile" data-tool={id} aria-labelledby={title}>
      <div className="toolbox-tile-body">
        <span className="tool-icon" aria-hidden="true">{icon}</span>
        <div className="tool-title">
          <h2 id={title}>{name}</h2>
          <Chip variant="soft" size="sm">{en ? "Experimental" : "实验性"}</Chip>
        </div>
        <p>{description}</p>
      </div>
      <Button variant="ghost" ref={entryRef} className="plain toolbox-tile-open" onPress={onOpen} aria-label={openLabel}>
        {en ? "View details" : "查看详情"} <ArrowRight size={16} />
      </Button>
      {children}
    </Panel>
  );
}

export function ToolsPage({ onDiagnosis }: {
  onDiagnosis?: (view: DiagnosticView, trigger: Element) => void;
}) {
  const pageActive = usePageActive();
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const { notify } = useAppNotifications();
  const [enabled, setEnabled] = useState(false);
  const [loading, setLoading] = useState(true);
  const [saving, setSaving] = useState(false);
  const [error, setError] = useState("");
  const [revision, setRevision] = useState(0);
  const busy = useRef(false);
  const [detail, setDetail] = useState<false | Detail>(false);
  const [status, setStatus] = useState<SteamCDNStatus>();
  const [statusError, setStatusError] = useState(false);
  const entryRef = useRef<HTMLButtonElement>(null);
  const hotspotEntryRef = useRef<HTMLButtonElement>(null);
  const lastDetail = useRef<Detail>("steam");
  const titleRef = useRef<HTMLHeadingElement>(null);
  const navigated = useRef(false);
  const scroll = useTabReveal<HTMLElement>(detail ? 1 : 0, ":scope > .tool-view");
  const overviewTop = useRef(0);
  useLayoutEffect(() => {
    if (!navigated.current) return;
    if (scroll.current) scroll.current.scrollTop = detail ? 0 : overviewTop.current;
    const target = detail ? titleRef : lastDetail.current === "hotspot" ? hotspotEntryRef : entryRef;
    target.current?.focus({ preventScroll: true });
  }, [detail]);
  useEffect(() => {
    if (detail || loading || saving || !pageActive) return;
    let cancelled = false;
    let timer: ReturnType<typeof setTimeout>;
    const poll = async () => {
      try {
        if (document.hidden) return;
        const next = await appServices.engine.steamCDNStatus();
        if (!cancelled && !busy.current) { setStatus(next); setStatusError(false); }
      } catch { if (!cancelled) setStatusError(true); }
      finally { if (!cancelled) timer = setTimeout(poll, 5000); }
    };
    void poll();
    return () => { cancelled = true; clearTimeout(timer); };
  }, [detail, loading, saving, enabled, revision, pageActive]);
  function navigate(next: false | Detail) {
    navigated.current = true;
    if (next) {
      lastDetail.current = next;
      overviewTop.current = scroll.current?.scrollTop ?? 0;
    }
    setDetail(next);
  }
  useEffect(() => {
    const changed = () => setRevision(value => value + 1);
    window.addEventListener("hypomux:config-changed", changed);
    return () => window.removeEventListener("hypomux:config-changed", changed);
  }, []);
  useEffect(() => {
    if (!pageActive || saving) return;
    let cancelled = false;
    setLoading(true);
    void appServices.settings.get().then(settings => {
      if (!cancelled && !busy.current) { setEnabled(settings.steam_cdn_enabled ?? false); setError(""); }
    }).catch(reason => { if (!cancelled) setError(String(reason)); })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [revision, pageActive, saving]);

  const toggle = async (checked: boolean) => {
    if (busy.current) return;
    busy.current = true;
    setSaving(true);
    try {
      const settings = await appServices.engine.setSteamCDNEnabled(checked);
      setEnabled(settings.steam_cdn_enabled ?? false);
      notify({ title: text("下载优选已更新", "Download optimization updated"), message: text("已保存，作用于新连接。", "Saved; applies to new connections."), intent: "success" });
    } catch (reason) {
      notify({ title: text("下载优选设置失败", "Failed to update download optimization"), message: String(reason), intent: "error" });
      setRevision(value => value + 1);
    } finally { busy.current = false; setSaving(false); }
  };

  const name = text("Steam 下载优选", "Steam download optimization");
  const tabNames = diagnosticLabels(text);
  const shortcuts = {
    link: { icon: Activity, description: text("检查连通性、延迟和抖动", "Check latency and jitter") },
    nat: { icon: Waypoints, description: text("查看 UDP 映射和过滤行为", "Inspect UDP mapping and filtering") },
    mtu: { icon: MoveHorizontal, description: text("检测和调整最大传输单元", "Measure and adjust MTU") },
    transfer: { icon: Gauge, description: text("对比网卡速度或通过直链下载", "Compare links or download a file") },
  };
  const stateText = loading ? text("正在读取设置", "Loading settings")
    : saving ? text("正在保存", "Saving")
    : error ? text("设置读取失败", "Settings unavailable")
    : !enabled ? text("已关闭", "Off")
    : statusError ? text("已开启 · 状态暂不可用", "Enabled · status unavailable")
    : !status ? text("已开启 · 正在读取状态", "Enabled · checking status")
    : status.runtime_state === "unsupported" ? text("已开启 · 需要更新 Core", "Enabled · Core update required")
    : !status.enabled ? text("已开启 · 等待引擎", "Enabled · waiting for engine")
    : status.probing > 0 ? text("正在验证节点", "Checking candidates")
    : status.entries?.some(entry => entry.preferred) ? text("正在优选 · 已有优先节点", "Optimizing · preferred nodes available")
    : status.entries?.some(entry => (entry.switched_active ?? 0) > 0) ? text("正在优选 · 试用候选", "Optimizing · trying candidates")
    : (status.recognized ?? 0) > 0 ? text("已识别下载 · 沿用原节点", "Download recognized · using original nodes")
    : text("已开启 · 等待下载", "Enabled · waiting for download");
  const control = <Toggle checked={enabled} disabled={loading || saving || !!error} onChange={checked => void toggle(checked)} label={name} />;
  const retrySettings = () => setRevision(value => value + 1);

  return <main className="tools-page" ref={scroll}>
    {detail ? <div key={detail} className="tool-view tool-detail">
      <PageHeader
        leading={<IconAction onPress={() => navigate(false)} label={text("返回工具箱", "Back to toolbox")}>
          <ArrowLeft size={18} />
        </IconAction>}
        title={detail === "hotspot" ? text("聚合热点", "Aggregation hotspot") : name}
        titleRef={titleRef}
        titleFocusable
        description={detail === "hotspot"
          ? text("把电脑的聚合网络分享给手机，连接 Wi-Fi 即可使用。", "Share your aggregated connection with your phone over Wi-Fi.")
          : text("查看下载表现、候选节点与诊断。开关作用于新连接。", "Inspect downloads, candidate nodes and diagnostics. Changes apply to new connections.")}
      />
      {detail === "hotspot" ? <HotspotPanel /> : <>
        <Panel className="tool-control steam-tool-card" aria-label={name}>
          <span className="tool-icon" aria-hidden="true"><Download size={22} /></span>
          <div className="tool-card-copy">
            <div className="tool-title">
              <h2>{text("下载地区与节点优选", "Region and node optimization")}</h2>
              <Chip variant="soft" size="sm">{text("实验性", "Experimental")}</Chip>
            </div>
            <p>{text("开启后只读本机 Steam 下载记录，推荐地区并优先试用匹配的 CDN 节点。", "Use local Steam download history to suggest regions and prioritize matching CDN nodes.")}</p>
          </div>
          {control}
        </Panel>
        {error ? <Notice intent="error" className="tool-retry">
          <div>
            <strong>{text("无法读取工具设置", "Unable to load tool settings")}</strong>
            <p><ServiceMessage message={error} /></p>
          </div>
          <Button size="sm" variant="secondary" isDisabled={loading || saving} onPress={retrySettings}>
            {text("重试", "Retry")}
          </Button>
        </Notice> : <SteamCDNPanel enabled={enabled} saving={loading || saving} />}
      </>}
    </div> : <div key="overview" className="tool-view">
      <PageHeader title={text("工具箱", "Toolbox")} />
      <div className="toolbox-grid" role="group" aria-label={text("快捷开关", "Quick controls")}>
        <ToolTile id="steam" name={name} entryRef={entryRef} icon={<Download size={22} />} onOpen={() => navigate("steam")}
          openLabel={text("查看 Steam 下载优选详情", "View Steam download optimization details")}
          description={text("根据下载记录推荐地区，优先使用速度快的节点。", "Use download history to find faster regions and servers.")}>
          <div className="toolbox-tile-switch">{control}</div>
          <div className="toolbox-tile-status" role={error ? "alert" : "status"}>
            <span className="toolbox-state-dot" data-active={enabled && !!status?.enabled && !statusError && !error} />
            <Tooltip delay={450}>
              <Tooltip.Trigger role="group" className="toolbox-status-text" aria-label={stateText}><span>{stateText}</span></Tooltip.Trigger>
              <Tooltip.Content>{error || stateText}</Tooltip.Content>
            </Tooltip>
            {error && <Button size="sm" variant="ghost" isDisabled={loading || saving} onPress={retrySettings}>{text("重试", "Retry")}</Button>}
          </div>
        </ToolTile>
        <ToolTile id="hotspot" name={text("聚合热点", "Aggregation hotspot")} entryRef={hotspotEntryRef}
          openLabel={text("查看聚合热点详情", "View aggregation hotspot details")}
          icon={<Radio size={22} />} onOpen={() => navigate("hotspot")}
          description={text("通过 Wi-Fi 热点，将电脑的聚合网络共享给其他设备。", "Share your PC’s aggregated network over Wi-Fi.")}>
          <HotspotQuickControl onConfigure={() => navigate("hotspot")} />
        </ToolTile>
      </div>
      {onDiagnosis && <section className="toolbox-section" aria-labelledby="diagnostic-tools-title">
        <h2 id="diagnostic-tools-title">{text("网络诊断", "Diagnostics")}</h2>
        <Panel className="tool-list diagnostic-list">
          {diagnosticViews.map(id => {
            const { icon: Icon, description } = shortcuts[id];
            const hint = `toolbox-${id}-hint`;
            return <Button variant="ghost" className="plain" key={id} data-diagnostic={id} data-tool={id === "transfer" ? id : undefined}
              aria-label={tabNames[id]} aria-describedby={hint} onPress={event => onDiagnosis(id, event.target)}>
              <span className="tool-icon" aria-hidden="true"><Icon /></span>
              <span>{tabNames[id]}<small id={hint}>{description}</small></span>
              <ArrowUpRight size={16} aria-hidden="true" />
            </Button>;
          })}
        </Panel>
      </section>}
    </div>}
  </main>;
}

import { Panel } from "../components/ui/Surfaces";
import { usePageActive } from "../components/shell/PageActivity";
import { Button, Chip, Tooltip } from "@heroui/react";
import { Toggle } from "../components/ui/Toggle";
import { ArrowLeft, ArrowRight, ChevronRight, Download, Activity, Waypoints, MoveHorizontal, Radio } from "lucide-react";
import { useEffect, useLayoutEffect, useRef, useState, type ReactNode, type Ref } from "react";
import { SteamCDNPanel } from "../components/SteamCDNPanel";
import { HotspotPanel } from "../components/HotspotPanel";
import { HotspotQuickControl } from "../components/HotspotQuickControl";
import { PageHeader } from "../components/shell/PageHeader";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { useI18n } from "../i18n/i18n";
import { appServices, type SteamCDNStatus } from "../platform/services";

function ToolTile({ id, name, openLabel, description, icon, entryRef, onOpen, children }: {
  id: "steam" | "hotspot";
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

export function ToolsPage({ onDiagnosis }: { onDiagnosis?: (view: "link" | "nat" | "mtu") => void }) {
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
  const [detail, setDetail] = useState<false | "steam" | "hotspot">(false);
  const [status, setStatus] = useState<SteamCDNStatus>();
  const [statusError, setStatusError] = useState(false);
  const entryRef = useRef<HTMLButtonElement>(null);
  const hotspotEntryRef = useRef<HTMLButtonElement>(null);
  const lastDetail = useRef<"steam" | "hotspot">("steam");
  const titleRef = useRef<HTMLHeadingElement>(null);
  const navigated = useRef(false);
  const scroll = useRef<HTMLElement>(null);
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
  const navigate = (next: false | "steam" | "hotspot") => {
    navigated.current = true;
    if (next) {
      lastDetail.current = next;
      overviewTop.current = scroll.current?.scrollTop ?? 0;
    }
    setDetail(next);
  };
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
  const loadError = error && <div role="alert" className="tool-load-error"><p>{text("无法读取工具设置：", "Unable to load tool settings: ")}{error}</p><Button onPress={() => setRevision(value => value + 1)} variant="secondary" size="sm">{text("重试", "Retry")}</Button></div>;

  return <main className="tools-page" ref={scroll}>
    {detail === "hotspot" ? <div key="hotspot" className="tool-view hotspot-view page-transition-layer is-entering">
      <PageHeader
        leading={<Button onPress={() => navigate(false)} variant="ghost" size="sm"><ArrowLeft size={17} />{text("返回工具箱", "Back to toolbox")}</Button>}
        title={text("聚合热点", "Aggregation hotspot")}
        titleRef={titleRef}
        titleFocusable
        description={text("把电脑的聚合网络分享给手机，连接 Wi-Fi 即可使用。", "Share your aggregated connection with your phone over Wi-Fi.")}
      />
      <HotspotPanel />
    </div> : detail ? <div key="detail" className="tool-view page-transition-layer is-entering">
      <PageHeader
        leading={<Button onPress={() => navigate(false)} variant="ghost" size="sm"><ArrowLeft size={17} />{text("返回工具箱", "Back to toolbox")}</Button>}
        title={name}
        titleRef={titleRef}
        titleFocusable
        description={text("查看下载表现、候选节点与诊断。开关作用于新连接。", "Inspect downloads, candidate nodes and diagnostics. Changes apply to new connections.")}
      />
      <Panel className="tool-card steam-tool-card" aria-label={name}>
        <header className="tool-card-heading">
          <span className="tool-icon" aria-hidden="true"><Download size={22} /></span>
          <div className="tool-card-copy"><div className="tool-title"><h2>{text("下载地区与节点优选", "Region and node optimization")}</h2><Chip variant="soft" size="sm">{text("实验性", "Experimental")}</Chip></div><p>{text("开启后只读本机 Steam 下载记录，推荐地区并优先试用匹配的 CDN 节点。", "Use local Steam download history to suggest regions and prioritize matching CDN nodes.")}</p></div>
          {control}
        </header>
        {loadError || <SteamCDNPanel enabled={enabled} saving={loading || saving} />}
      </Panel>
    </div> : <div key="overview" className={`tool-view${navigated.current ? " page-transition-layer is-entering" : ""}`} data-direction="backward">
      <PageHeader title={text("工具箱", "Toolbox")} />
      <div className="toolbox-grid">
        <ToolTile id="steam" name={name} entryRef={entryRef} icon={<Download size={22} />} onOpen={() => navigate("steam")}
          openLabel={text("查看 Steam 下载优选详情", "View Steam download optimization details")}
          description={text("根据本机下载记录推荐地区，按实际速度优选节点。", "Suggest regions from local history and rank nodes by measured speed.")}>
          <div className="toolbox-tile-switch">{control}</div>
          <div className="toolbox-tile-status" role={error ? "alert" : "status"}>
            <span className="toolbox-state-dot" data-active={enabled && !!status?.enabled && !statusError} />
            <Tooltip delay={450}>
              <Tooltip.Trigger role="group" className="toolbox-status-text" aria-label={stateText}><span>{stateText}</span></Tooltip.Trigger>
              <Tooltip.Content>{error || stateText}</Tooltip.Content>
            </Tooltip>
            {error && <Button size="sm" onPress={() => setRevision(value => value + 1)} variant="ghost">{text("重试", "Retry")}</Button>}
          </div>
        </ToolTile>
        <ToolTile id="hotspot" name={text("聚合热点", "Aggregation hotspot")} entryRef={hotspotEntryRef}
          openLabel={text("查看聚合热点详情", "View aggregation hotspot details")}
          icon={<Radio size={22} />} onOpen={() => navigate("hotspot")}
          description={text("手机连上 Wi-Fi，共享电脑的聚合网络。", "Share your PC’s aggregated network over Wi-Fi.")}>
          <HotspotQuickControl onConfigure={() => navigate("hotspot")} />
        </ToolTile>
      </div>
      {onDiagnosis && <section className="diagnostic-shortcuts">
        <h2>{text("诊断与检测", "Diagnostics")}</h2>
        <Panel className="diagnostic-list">
          {([
            { id: "link", icon: <Activity size={17} />, name: text("链路体检", "Link diagnostics"), description: text("检查各网卡的连通性、延迟与抖动", "Check connectivity, latency and jitter per link") },
            { id: "nat", icon: <Waypoints size={17} />, name: text("NAT 类型检测", "NAT type detection"), description: text("查看 UDP 映射与过滤行为", "Inspect UDP mapping and filtering behavior") },
            { id: "mtu", icon: <MoveHorizontal size={17} />, name: text("路径 MTU", "Path MTU"), description: text("测量并调整网卡的最大传输单元", "Measure and adjust the maximum transmission unit") },
          ] as const).map(item => (
            <Button variant="ghost" className="plain" key={item.id} data-diagnostic={item.id} onPress={() => onDiagnosis(item.id)}>
              <span aria-hidden="true">{item.icon}</span>
              <span>{item.name}<small>{item.description}</small></span>
              <ChevronRight size={15} />
            </Button>
          ))}
        </Panel>
      </section>}
    </div>}
  </main>;
}

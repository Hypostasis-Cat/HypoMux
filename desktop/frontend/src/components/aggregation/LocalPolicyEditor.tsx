import { useCallback, useEffect, useRef, useState } from "react";
import { Button, Chip, Description, Input, Label, NumberField, Spinner, Tabs, TextArea, TextField } from "@heroui/react";
import { AppWindow, Globe2, Plus, RefreshCw, RotateCcw, Trash2, Unplug } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import { appServices, type AdapterView, type EngineSnapshot, type LocalPolicy, type LocalLink, type LinkUsage } from "../../platform/services";
import { InterfaceGlyph, interfaceKind } from "../home/InterfaceGlyph";
import { PageHeader } from "../shell/PageHeader";
import { usePageActive } from "../shell/PageActivity";
import { Choice } from "../ui/Choice";
import { IconAction } from "../ui/IconAction";
import { Notice } from "../ui/Notice";
import { Panel } from "../ui/Surfaces";
import { Toggle } from "../ui/Toggle";
import { ApplicationRouting, useApplicationRouting } from "./ApplicationRouting";
import { SchedulingStatus } from "./SchedulingStatus";
import "./localPolicy.css";

const mib = (n = 0) => (n / 1048576).toFixed(1);
const empty = (): LocalPolicy => ({ apps: [], links: [], sticky: [], only_apps: false });
type Props = { adapters: AdapterView[]; live: boolean; liveTun: boolean; preview: boolean; snapshot?: EngineSnapshot };

function NumericSetting({label, value, max, disabled, onChange, placeholder = "0"}: {
  label: string; value?: number; max: number; disabled: boolean; onChange: (value: number) => void; placeholder?: string;
}) {
  return <NumberField value={value || NaN} isDisabled={disabled} minValue={0} maxValue={max}
    isWheelDisabled step={1} formatOptions={{useGrouping: false}}
    onChange={n => onChange(Number.isFinite(n) ? n : 0)}>
    <Label>{label}</Label>
    <NumberField.Group><NumberField.Input placeholder={placeholder} /></NumberField.Group>
  </NumberField>;
}

export function LocalPolicyEditor({adapters, live, liveTun, preview, snapshot}: Props) {
  const en = useI18n().locale === "en";
  const tr = (zh: string, english: string) => en ? english : zh;
  const active = usePageActive();
  const [data, setData] = useState<LocalPolicy>();
  const [original, setOriginal] = useState<LocalPolicy>();
  const [usage, setUsage] = useState<Record<string, LinkUsage>>({});
  const [error, setError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [section, setSection] = useState("links");
  const [hosts, setHosts] = useState("");
  const [revision, setRevision] = useState(0);
  const routing = useApplicationRouting(active && !preview && section === "apps", revision);
  const tuning = live && liveTun && section === "apps";
  const locked = busy || (live && !tuning);
  const dirty = data !== original || hosts !== (original?.sticky ?? []).join("\n");
  const draft = useRef(false);
  draft.current = dirty;
  const reset = useCallback((p: LocalPolicy) => {
    setData(p);
    setHosts((p.sticky ?? []).join("\n"));
    setNotice("");
    setError("");
  }, []);
  useEffect(() => {
    if (!active) return;
    let disposed = false;
    async function load() {
      try {
        if (!draft.current) {
          const saved = preview ? empty() : (await appServices.settings.get()).local_policy ?? empty();
          if (disposed) return;
          if (!draft.current) { setOriginal(saved); reset(saved); }
        }
        if (!preview) {
          const latest = await appServices.transfers.usage();
          if (!disposed) setUsage(latest);
        }
      } catch (e) { if (!disposed) setError(String(e)); }
    }
    void load();
    return () => { disposed = true; };
    // Preserve unsaved changes when switching between workspaces.
  }, [active, preview, revision, reset]);
  useEffect(() => {
    if (!active || preview || section !== "links") return;
    let disposed = false;
    const timer = window.setInterval(() => {
      void appServices.transfers.usage().then(value => { if (!disposed) setUsage(value); })
        .catch(e => { if (!disposed) setError(String(e)); });
    }, 5000);
    return () => { disposed = true; window.clearInterval(timer); };
  }, [active, preview, section]);
  async function save() {
    if (!data || locked || preview) return;
    setError(""); setNotice(""); setBusy(true);
    try {
      const next = {
        ...data,
        sticky: [...new Set(hosts.split(/[\n,，]+/).map(s => s.trim().toLowerCase()).filter(Boolean))],
        apps: (data.apps ?? []).map(a => ({ ...a, process: a.process.trim(), domain: a.domain?.trim().toLowerCase() })),
      };
      const saved = (await appServices.settings.update({local_policy: next}, ["local_policy"])).local_policy ?? empty();
      reset(saved); setOriginal(saved);
      setNotice(tuning ? tr("应用限速已更新。", "Application limits updated.") : tr("已保存，下次启动聚合时生效。", "Saved for the next aggregation session."));
    } catch(e) { setError(String(e)); }
    finally { setBusy(false); }
  }
  const links = data?.links ?? [];
  const hasOnDemand = links.some(link => link.role === "busy");
  const apps = data?.apps ?? [];
  const visible = [...adapters.filter(a => a.selected || links.some(l => l.id === a.id)).map(a => a.id),
    ...links.filter(l => !adapters.some(a => a.id === l.id)).map(l => l.id)];
  function changeLink(id: string, patch: Partial<LocalLink>) {
    const link: LocalLink = {role: "always", ...links.find(l => l.id === id), id, ...patch};
    const rows = links.filter(l => l.id !== id);
    if (link.role !== "always" || link.daily_mib || link.monthly_mib || link.reference_mbps) rows.push(link);
    setData({...data, links: rows});
  }
  const tabs = [["links", tr("线路与用量", "Link usage")], ["apps", tr("应用与限速", "App limits")], ["sites", tr("站点出口", "Sites")]];
  const roles = [
    {id: "always", label: tr("始终参与", "Always")},
    {id: "busy", label: tr("按需加入", "On demand"), description: tr("主线持续高负载下载时加入", "Join sustained heavy downloads")},
    {id: "backup", label: tr("仅故障备用", "Backup"), description: tr("其他线路不可用时接管", "Take over when other links fail")},
  ];
  const title = tr("聚合策略", "Policies");
  const only = tr("仅聚合以下应用", "Only aggregate these apps");
  const game = tr("游戏优化", "Game mode");
  const startup = tr("首次下载选路", "First download");
  const reuse = tr("短时复用下载速度", "Reuse recent throughput");
  const role = tr("参与方式", "Role");
  return <main className="local-policy" aria-label={title}>
    <PageHeader title={title} description={tr("设置每条线路的参与条件、应用限速和站点出口。", "Choose which links, apps and sites use aggregation.")}
      segments={<nav className="page-tabs" aria-label={title}>
        <Tabs selectedKey={section} onSelectionChange={key => setSection(String(key))}>
          <Tabs.ListContainer><Tabs.List aria-label={title}>
            {tabs.map(([id, label]) => <Tabs.Tab id={id} key={id}>{label}<Tabs.Indicator /></Tabs.Tab>)}
          </Tabs.List></Tabs.ListContainer>
        </Tabs>
      </nav>}
      actions={<IconAction className="policy-refresh" label={tr("重新读取", "Reload")} isDisabled={busy || dirty}
        onPress={() => setRevision(n => n + 1)}><RefreshCw size={17}/></IconAction>} />
    {!data && !error && <div className="page-loading"><Spinner size="sm" /></div>}
    {data && <Panel className="policy-panel">
      {section === "links" && <>
        <div className="policy-heading">
          <h2>{tr("线路参与方式", "Link participation")}</h2>
          <Chip size="sm" variant="soft">{tr("用量上限", "Usage limits")} · MiB</Chip>
        </div>
        <p>{tr("主线持续忙于多路下载时，按需线路会分担新连接。其他线路无法连接目标时，备用线路才接管。", "On-demand links share new connections when parallel downloads keep the primary links busy. Backups take over when other links cannot reach the destination.")}</p>
        {hasOnDemand && <p className="policy-help">{tr("可为主线填写平时的实际下行速度，帮助判断何时加入。留空时根据近期流量自动判断。负载下降后停止分配新连接，已有连接继续传输。", "Enter the usual download speed of each primary link, or leave it blank to use recent traffic. When demand drops, existing transfers continue and new connections stay on the primary links.")}</p>}
        {!visible.length && <Notice>{tr("请先在「网络聚合」选择网卡。", "Select links on Aggregate first.")}</Notice>}
        {visible.map(id => {
          const adapter = adapters.find(a => a.id === id);
          const v = links.find(l => l.id === id);
          const estimatesDemand = hasOnDemand && (v?.role ?? "always") === "always";
          const u = usage[id];
          const over = !!u && (!!v?.daily_mib && u.day_bytes >= v.daily_mib * 1048576 || !!v?.monthly_mib && u.month_bytes >= v.monthly_mib * 1048576);
          return <div className="policy-link" key={id}>
            <div className="policy-device" data-kind={adapter && interfaceKind(adapter)}>
              <span className="device-symbol">{adapter ? <InterfaceGlyph adapter={adapter}/> : <Unplug size={20}/>}</span>
              <div><strong>{adapter?.name ?? tr("离线网卡", "Offline adapter")}</strong>
                <small>{adapter ? adapter.address || adapter.source_ipv6 : id}</small></div>
            </div>
            <Choice caption={role} label={role} items={roles} value={v?.role ?? "always"} disabled={locked}
              onChange={value => changeLink(id, {role: value as LocalLink["role"]})} />
            {(["daily_mib", "monthly_mib"] as const).map(k => <NumericSetting key={k}
              label={k === "daily_mib" ? tr("日上限", "Daily") : tr("月上限", "Monthly")}
              max={1 << 30} value={v?.[k]} disabled={locked} onChange={n => changeLink(id, {[k]: n})} />)}
            <NumericSetting label={tr("参考下行 (Mbps)", "Downlink (Mbps)")} value={v?.reference_mbps} max={1000000}
              placeholder={tr("自动", "Auto")} disabled={locked || (!!data.disable_startup && !estimatesDemand)} onChange={n => changeLink(id, {reference_mbps: n})} />
            <div className="policy-usage">
              {over && <Chip size="sm" color="warning" variant="soft">{tr("已达上限", "Limit reached")}</Chip>}
              {u ? tr(`今日 ${mib(u.day_bytes)} MiB　·　本月 ${mib(u.month_bytes)} MiB`, `Today ${mib(u.day_bytes)} MiB · Month ${mib(u.month_bytes)} MiB`) : tr("暂无用量记录", "No usage yet")}
            </div>
          </div>;
        })}
        <p className="policy-help">{tr("0 表示不限。只统计已设策略线路经 HypoMux 转发的估计用量。达到上限后停止分配新连接，已有连接可能继续耗流量。", "0 means unlimited. Estimates cover configured HypoMux links. At the limit, new connections stop. Existing transfers may continue.")}</p>
        <div className="policy-toggle policy-reference">
          <div><strong>{game}</strong>
            <p id="policy-game-description">{tr("为游戏和语音优先选择延迟低、抖动小的线路。适用于进入聚合的 UDP，按端口判断，TCP 和 UDP 53、443 仍按原策略分配。",
              "Prefer a low, stable latency for games and calls. Applies to aggregated UDP by port. TCP and UDP ports 53 and 443 keep your selected strategy.")}</p>
            {data.game_mode && <p>{tr("建议使用 TUN。会向目标和参考地址发送 ICMP 探测。正常对局保持原线路，故障切换时可能需要重连。",
              "Use TUN for system-wide coverage. ICMP probes check destinations and reference hosts. Healthy sessions stay on their link. Failover may require a reconnect.")}</p>}
            {data.game_mode && data.only_apps && <p>{tr("已开启仅聚合指定应用，请确认游戏或语音应用也在名单内。",
              "Only listed apps use aggregation. Check that your game or voice app is on the list.")}</p>}
          </div>
          <Toggle label={game} descriptionId="policy-game-description" disabled={locked} checked={!!data.game_mode}
            onChange={game_mode => setData({...data, game_mode})} />
        </div>
        <div className="policy-toggle policy-reference">
          <div><strong>{startup}</strong>
            <p id="policy-start-description">{tr("双线路弹性聚合根据首批连接判断，部分新连接最多等 200 毫秒。参考下行填平时的实际网速，相差至少 4 倍时优先验证快线。留空为自动，不限速。网速频繁互换时建议关闭。",
              "Elastic aggregation compares two links. Some connections may wait up to 200 ms. Enter usual speeds to verify the faster link first when they differ by 4× or more. Blank means automatic. No speed cap. Turn off if the links often swap speeds.")}</p>
          </div>
          <Toggle label={startup} descriptionId="policy-start-description" disabled={locked} checked={!data.disable_startup}
            onChange={enabled => setData({...data, disable_startup: !enabled})} />
        </div>
        <div className="policy-toggle policy-reuse">
          <div><strong>{reuse}</strong>
            <p id="policy-reuse-description">{tr("仅用于双线路弹性聚合。速度差距明显时，1 分钟内再次下载会优先使用上次的快线。快慢互换可能拖慢整个下载，网速波动大时建议关闭。", "Elastic aggregation with two links only. If speeds differ greatly, prefer the faster link for downloads restarting within a minute. A reversal can stall the entire download. Leave off on fluctuating links.")}</p>
          </div>
          <Toggle label={reuse} descriptionId="policy-reuse-description" disabled={locked} checked={!!data.reuse_recent}
            onChange={reuse_recent => setData({...data, reuse_recent})} />
        </div>
      </>}
      {section === "apps" && <>
        <div className="policy-heading">
          <h2>{tr("应用聚合与限速", "Application limits")}</h2>
          <Chip size="sm" variant="soft">TUN · TCP</Chip>
        </div>
        <div className="policy-toggle">
          <div><strong>{only}</strong>
            <p>{tr("手动规则和订阅优先。开启后，剩余流量中仅名单内的应用走聚合，其他直连。", "Send unmatched traffic directly. Existing rules and subscriptions take priority.")}</p>
          </div>
          <Toggle label={only} disabled={busy || live || (routing.protectedDefault && !data.only_apps)} checked={!!data.only_apps} onChange={only_apps => setData({...data, only_apps})} />
        </div>
        <ApplicationRouting context={routing} apps={apps} only={!!data.only_apps} en={en} />
        <div className="policy-heading policy-apps-heading">
          <div><strong>{tr("应用列表", "Applications")}</strong><span className="policy-count">{apps.length} / 32</span></div>
          <Button size="sm" variant="secondary" isDisabled={busy || live || apps.length >= 32}
            onPress={() => setData({...data, apps: [...apps, {process: ""}]})}>
            <Plus size={15}/>{tr("添加应用", "Add application")}
          </Button>
        </div>
        {!apps.length && <div className="policy-empty">
          <AppWindow size={30} aria-hidden="true" />
          <strong>{tr("还没有添加应用", "No apps added")}</strong>
          <p>{tr("输入进程文件名，例如 steam.exe。需要时再指定域名或端口。", "Add an executable such as steam.exe, optionally with a host or port.")}</p>
        </div>}
        {apps.map((app, i) => {
          const saved = original?.apps?.[i];
          const canTune = !live || !!(saved?.download_kib || saved?.upload_kib);
          const change = (key: string, value: number | string) => setData({...data, apps: apps.map((a,j) => j !== i ? a : {...a, [key]: value})});
          return <div className="policy-app" key={i}>
            <TextField value={app.process} onChange={v => change("process", v)} isDisabled={busy || live} isRequired>
              <Label>{tr("进程名", "Executable")}</Label>
              <Input placeholder="steam.exe" spellCheck={false} autoComplete="off" />
            </TextField>
            <TextField value={app.domain ?? ""} onChange={v => change("domain", v)} isDisabled={busy || live}>
              <Label>{tr("域名", "Host")}</Label>
              <Input placeholder={tr("可选", "Optional")} spellCheck={false} autoComplete="off" />
            </TextField>
            <NumericSetting label={tr("端口","Port")} value={app.port} max={65535} placeholder={tr("可选","Any")}
              disabled={busy || live} onChange={v => change("port", v)}/>
            <NumericSetting label={tr("下载","Down")} value={app.download_kib} max={1048576}
              disabled={locked || !canTune} onChange={v => change("download_kib", v)}/>
            <NumericSetting label={tr("上传","Up")} value={app.upload_kib} max={1048576}
              disabled={locked || !canTune} onChange={v => change("upload_kib", v)}/>
            <IconAction isDisabled={busy || live} label={tr("移除应用", "Remove application")}
              onPress={() => setData({...data, apps: apps.filter((_, j) => j !== i)})}><Trash2 size={16}/></IconAction>
          </div>;
        })}
        <p className="policy-help">{tr("仅在虚拟网卡模式下生效。走聚合的同名进程跨网卡共享 TCP 限速，单位 KiB/s，0 表示不限。直连和指定网卡不受此限速影响。", "TUN only. Same-name processes share limits for aggregated TCP traffic, in KiB/s. Use 0 for unlimited. Direct and pinned routes are exempt.")}</p>
      </>}
      {section === "sites" && <>
        <div className="policy-heading">
          <h2>{tr("保持站点出口", "Keep sites on one link")}</h2>
          <Chip size="sm" variant="soft"><Globe2 size={14} />{tr("本地代理", "Proxy")}</Chip>
        </div>
        <p>{tr("收到真实主机名时，15 分钟内优先复用上次连接成功的网卡。线路不可用时自动重选。", "For known hostnames, prefer the last successful link for 15 minutes while it remains available.")}</p>
        <TextField className="policy-sites" value={hosts} onChange={setHosts} isDisabled={locked}>
          <Label>{tr("站点域名", "Hostnames")}</Label>
          <TextArea rows={5} spellCheck={false} autoComplete="off" placeholder={"login.example.com\naccount.example.com"}/>
          <Description>{tr("每行一个完整域名，不含协议或路径。虚拟网卡模式请使用分流规则。", "One exact hostname per line, without scheme or path. Use routing rules in TUN mode.")}</Description>
        </TextField>
      </>}
      {live && <p className="policy-help">{tuning ? tr("运行中只可调整已限速应用。首次启用或完全取消后再启用，请先停止聚合。", "Only active limits can be adjusted. Stop aggregation to enable a new or removed limit.") : tr("请停止聚合后再编辑。", "Stop aggregation to edit.")}</p>}
      <div className="policy-actions">
        <span role="status">{preview ? tr("模拟数据，仅供预览", "Preview only") : dirty ? tr("有未保存的更改", "Unsaved changes") : notice}</span>
        <Button size="sm" variant="ghost" isDisabled={busy || !dirty || !original} onPress={() => original && reset(original)}>
          <RotateCcw size={15}/>{tr("撤销修改", "Discard edits")}
        </Button>
        <Button size="sm" isPending={busy} isDisabled={locked || preview || !dirty} onPress={save}>
          {busy && <Spinner size="sm" />}{tr("保存更改", "Save changes")}
        </Button>
      </div>
    </Panel>}
    {error && <Notice intent="error">{error}</Notice>}
    {section === "links" && snapshot && <SchedulingStatus adapters={adapters} snapshot={snapshot} />}
  </main>;
}

import { useCallback, useEffect, useId, useMemo, useRef, useState } from "react";
import { Button, Chip, Description, FieldError, Input, Label, Spinner, Tabs, TextArea, TextField } from "@heroui/react";
import { AppWindow, Globe2, Info, List, Network, Plus, RefreshCw, RotateCcw, Save, Trash2, Unplug } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import { appServices, type AdapterView, type EngineSnapshot, type LocalPolicy, type LocalLink, type LinkUsage } from "../../platform/services";
import { LinkIdentity, NumericSetting, SchedulingPreferences, UsageSummary } from "./PolicyFields";
import { PageHeader } from "../shell/PageHeader";
import { usePageActive } from "../shell/PageActivity";
import { Choice } from "../ui/Choice";
import { IconAction } from "../ui/IconAction";
import { Notice } from "../ui/Notice";
import { Panel } from "../ui/Surfaces";
import { SettingRow, SettingSwitch } from "../ui/SettingRow";
import { useTabReveal } from "../ui/useTabReveal";
import { ApplicationRouting, useApplicationRouting } from "./ApplicationRouting";
import { SchedulingStatus } from "./SchedulingStatus";
import "./localPolicy.css";

const parseHosts = (value: string) => [...new Set(value.split(/[\n,，]+/).map(s => s.trim().toLowerCase()).filter(Boolean))];
const empty = (): LocalPolicy => ({ apps: [], links: [], sticky: [], only_apps: false });
type Props = { adapters: AdapterView[]; live: boolean; liveTun: boolean; preview: boolean; snapshot?: EngineSnapshot };

// Go omits zero values. App positions identify running limit classes, while
// link rules are keyed by adapter and may be reinserted in a different order.
function appKey(policy: LocalPolicy, activeLimits?: LocalPolicy["apps"]) {
  return JSON.stringify([
    !!policy.only_apps,
    (policy.apps ?? []).map((a, i) => {
      // Only rates on an already limited class may change during a TUN session.
      const active = activeLimits?.[i];
      const rates = active?.download_kib || active?.upload_kib ? active : a;
      return [a.process, a.domain ?? "", a.port ?? 0, rates.download_kib ?? 0, rates.upload_kib ?? 0];
    }),
  ]);
}

function linkKey(policy: LocalPolicy) {
  return JSON.stringify([
    !!policy.game_mode, !!policy.disable_startup, !!policy.reuse_recent,
    (policy.links ?? []).map(l => [l.id, l.role, l.daily_mib ?? 0, l.monthly_mib ?? 0, l.reference_mbps ?? 0])
      .sort(([a], [b]) => a < b ? -1 : a > b ? 1 : 0),
  ]);
}

export function LocalPolicyEditor({adapters, live, liveTun, preview, snapshot}: Props) {
  const en = useI18n().locale === "en";
  const tr = (zh: string, english: string) => en ? english : zh;
  const active = usePageActive();
  const [data, setData] = useState<LocalPolicy>();
  const [original, setOriginal] = useState<LocalPolicy>();
  const [usage, setUsage] = useState<Record<string, LinkUsage>>({});
  const [settingsError, setSettingsError] = useState("");
  const [usageError, setUsageError] = useState("");
  const [notice, setNotice] = useState("");
  const [busy, setBusy] = useState(false);
  const [section, setSection] = useState("links");
  const [hosts, setHosts] = useState("");
  const hostnames = parseHosts(hosts);
  const tooManyHosts = hostnames.length > 128;
  const [revision, setRevision] = useState(0);
  const routing = useApplicationRouting(active && !preview && section === "apps", revision);
  const error = settingsError || (section === "links" ? usageError : "");
  const savedApps = useMemo(() => original && appKey(original), [original]);
  const savedLinks = useMemo(() => original && linkKey(original), [original]);
  const appsChanged = useMemo(() => (data && appKey(data)) !== savedApps, [data, savedApps]);
  const linksChanged = useMemo(() => (data && linkKey(data)) !== savedLinks, [data, savedLinks]);
  const sitesChanged = hosts !== (original?.sticky ?? []).join("\n");
  const dirty = sitesChanged || linksChanged || appsChanged;
  const blockedDraft = useMemo(() => live && liveTun && dirty && !!data &&
    (sitesChanged || linksChanged || appKey(data, original?.apps) !== savedApps),
    [live, liveTun, dirty, data, sitesChanged, linksChanged, original, savedApps]);
  const tuning = live && liveTun && section === "apps" && !blockedDraft;
  const locked = busy || (live && !tuning);
  const draft = useRef(false);
  const focusNewApp = useRef(false);
  const onLastProcessInput = useCallback((input: HTMLInputElement | null) => {
    if (!input || !focusNewApp.current) return;
    focusNewApp.current = false;
    input.focus();
  }, []);
  draft.current = dirty;
  const reset = useCallback((p: LocalPolicy) => {
    setData(p);
    setHosts((p.sticky ?? []).join("\n"));
    setNotice("");
    setSettingsError("");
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
      } catch (e) { if (!disposed) setSettingsError(String(e)); }
    }
    void load();
    return () => { disposed = true; };
    // Preserve unsaved changes when switching between workspaces.
  }, [active, preview, revision, reset]);
  useEffect(() => {
    if (!active || preview || section !== "links") return;
    let disposed = false;
    let timer: number | undefined;
    async function refreshUsage() {
      try {
        const latest = await appServices.transfers.usage();
        if (!disposed) { setUsage(latest); setUsageError(""); }
      } catch (e) {
        if (!disposed) setUsageError(String(e));
      } finally {
        if (!disposed) timer = window.setTimeout(refreshUsage, 5000);
      }
    }
    void refreshUsage();
    return () => { disposed = true; window.clearTimeout(timer); };
  }, [active, preview, section, revision]);
  async function save() {
    if (!data || locked || preview || tooManyHosts) return;
    setSettingsError(""); setNotice(""); setBusy(true);
    try {
      // Keep the saved link order and hostname spelling intact for live rate updates.
      const next = tuning && original ? {...original, sticky: original.sticky ?? [], apps: data.apps} : {
        ...data,
        sticky: hostnames,
        apps: (data.apps ?? []).map(a => ({ ...a, process: a.process.trim(), domain: a.domain?.trim().toLowerCase() })),
      };
      const saved = (await appServices.settings.update({local_policy: next}, ["local_policy"])).local_policy ?? empty();
      reset(saved); setOriginal(saved);
      setNotice(tuning ? tr("应用限速已更新。", "Application limits updated.") : tr("已保存，下次启动聚合时生效。", "Saved for the next aggregation session."));
    } catch(e) { setSettingsError(String(e)); }
    finally { setBusy(false); }
  }
  const links = data?.links ?? [];
  const hasOnDemand = links.some(link => link.role === "busy");
  const apps = data?.apps ?? [];
  const visible = [...adapters.filter(a => a.selected || links.some(l => l.id === a.id)).map(a => a.id),
    ...links.filter(l => !adapters.some(a => a.id === l.id)).map(l => l.id)];
  function changeLink(id: string, patch: Partial<LocalLink>) {
    const link: LocalLink = {role: "always", ...links.find(l => l.id === id), id, ...patch};
    const rows = links.slice();
    const index = rows.findIndex(l => l.id === id);
    if (link.role !== "always" || link.daily_mib || link.monthly_mib || link.reference_mbps) {
      rows[index < 0 ? rows.length : index] = link;
    } else if (index >= 0) rows.splice(index, 1);
    setData({...data, links: rows});
  }
  const tabs = [
    ["links", tr("线路与用量", "Link usage"), linksChanged],
    ["apps", tr("应用与限速", "App limits"), appsChanged],
    ["sites", tr("站点出口", "Sites"), sitesChanged],
  ] as const;
  const content = useTabReveal(tabs.findIndex(([id]) => id === section));
  const roles = [
    {id: "always", label: tr("始终参与", "Always")},
    {id: "busy", label: tr("按需加入", "On demand"), description: tr("主线持续高负载下载时加入", "Join sustained heavy downloads")},
    {id: "backup", label: tr("仅故障备用", "Backup"), description: tr("其他线路不可用时接管", "Take over when other links fail")},
  ];
  const title = tr("聚合策略", "Policies");
  const only = tr("仅聚合以下应用", "Only aggregate these apps");
  const role = tr("参与方式", "Role");
  const daily = tr("日上限", "Daily");
  const monthly = tr("月上限", "Monthly");
  const downlink = tr("参考下行 (Mbps)", "Downlink (Mbps)");
  const executable = tr("进程名", "Executable");
  const host = tr("域名", "Host");
  const port = tr("端口", "Port");
  const down = tr("下载", "Down");
  const up = tr("上传", "Up");
  const unsavedId = useId();
  const hostLimitMessage = tr("站点出口最多可设置 128 个域名", "Enter up to 128 hostnames on the Sites tab");
  const status = tooManyHosts ? hostLimitMessage
    : error ? tr("请检查上方提示", "Review the message above")
    : preview ? tr("模拟数据，仅供预览", "Preview only")
    : busy ? tr("正在保存…", "Saving…")
    : dirty ? tr("有未保存的更改", "Unsaved changes")
    : notice || tr("配置已同步", "Settings synced");
  return <main className="local-policy" aria-label={title}>
    <Tabs className="policy-tabs" selectedKey={section} onSelectionChange={key => setSection(String(key))}>
      <PageHeader title={title} description={tr("设置每条线路的参与条件、应用限速和站点出口。", "Choose which links, apps and sites use aggregation.")}
        segments={<nav className="page-tabs" aria-label={title}>
          <Tabs.ListContainer><Tabs.List aria-label={title}>
            {tabs.map(([id, label, edited]) => <Tabs.Tab key={id} id={id} aria-describedby={edited ? unsavedId : undefined}>
              {label}
              {edited && <span className="tab-draft-dot" aria-hidden="true" />}
              <Tabs.Indicator />
            </Tabs.Tab>)}
          </Tabs.List></Tabs.ListContainer>
          {dirty && <span id={unsavedId} hidden>{tr("此页签有未保存的更改", "Unsaved changes in this tab")}</span>}
        </nav>}
        actions={<IconAction className="policy-refresh" label={tr("重新读取", "Reload")} isDisabled={busy || dirty}
          onPress={() => setRevision(n => n + 1)}><RefreshCw size={17}/></IconAction>} />
      <Tabs.Panel className="policy-scroll" id={section} key={section}>
        <div className="policy-content" ref={content}>
          {!data && !settingsError && <div className="page-loading"><Spinner size="sm" /></div>}
          <Notice visible={!!live} intent={blockedDraft ? "warning" : "info"}>
            {blockedDraft ? tr("当前草稿需要停止聚合后才能保存。撤销修改后，可调整已限速应用。", "Stop aggregation to save this draft, or discard changes to adjust active limits.")
              : tuning ? tr("运行中只可调整已限速应用。首次启用或完全取消后再启用，请先停止聚合。", "Only active limits can be adjusted. Stop aggregation to enable a new or removed limit.")
              : tr("聚合运行期间已锁定，停止聚合后即可编辑。", "Stop aggregation to edit these settings.")}
          </Notice>
          {section === "links" && snapshot && <SchedulingStatus adapters={adapters} snapshot={snapshot} />}
          {data && section === "links" && <>
            <Panel className="policy-panel">
              <div className="policy-heading">
                <h2><Network size={18} aria-hidden="true" />{tr("线路参与方式", "Link participation")}<Chip size="sm" variant="soft">{visible.length}</Chip></h2>
                {!!visible.length && <span>{tr("用量上限填 0 表示不限", "Use 0 for unlimited data")}</span>}
              </div>
              {!visible.length && <div className="policy-empty">
                <Unplug aria-hidden="true" />
                <strong>{tr("暂无可配置的线路", "No links to configure")}</strong>
                <p>{tr("请先在「网络聚合」选择网卡。", "Select links on Aggregate first.")}</p>
              </div>}
              {!!visible.length && <div className="policy-columns policy-link-columns" aria-hidden="true">
                <span>{tr("网卡", "Adapter")}</span><span>{role}</span>
                <span>{daily} <small>MiB</small></span><span>{monthly} <small>MiB</small></span>
                <span>{downlink}</span>
              </div>}
              {visible.map(id => {
                const adapter = adapters.find(a => a.id === id);
                const v = links.find(l => l.id === id);
                const estimatesDemand = hasOnDemand && (v?.role ?? "always") === "always";
                return <div className="policy-link" key={id} role="group" aria-label={adapter?.name || id}>
                  <LinkIdentity adapter={adapter} fallback={id} />
                  <Choice caption={role} label={role} items={roles} value={v?.role ?? "always"} disabled={locked}
                    onChange={value => changeLink(id, {role: value as LocalLink["role"]})} />
                  {(["daily_mib", "monthly_mib"] as const).map(k => <NumericSetting key={k} unit="MiB"
                    label={k === "daily_mib" ? daily : monthly}
                    max={1 << 30} value={v?.[k]} disabled={locked} onChange={n => changeLink(id, {[k]: n})} />)}
                  <NumericSetting label={downlink} value={v?.reference_mbps} max={1000000}
                    placeholder={tr("自动", "Auto")} disabled={locked || (!!data.disable_startup && !estimatesDemand)}
                    onChange={n => changeLink(id, {reference_mbps: n})} />
                  {usage[id] ? <UsageSummary usage={usage[id]} link={v} />
                    : v && <span className="policy-usage">{tr("暂无用量记录", "No usage yet")}</span>}
                </div>;
              })}
              {!!visible.length && <div className="policy-guidance">
                <Info size={15} aria-hidden="true" />
                <div>
                  <p>{tr("仅估算已设策略的线路经 HypoMux 转发的用量。达到上限后不再分配新连接，已有连接仍可能消耗流量。",
                    "Estimates cover configured HypoMux links. At the limit, new connections stop. Existing transfers may continue.")}</p>
                  <p>{hasOnDemand
                    ? tr("按需线路在主线持续并发下载时加入，负载下降后不再接收新连接。主线参考下行可填平时的实际速度，留空按近期流量判断。",
                      "On-demand links join sustained parallel downloads and stop taking new connections when demand drops. Enter the usual primary speed or leave it blank to use recent traffic.")
                    : tr("参考下行填平时的实际速度，留空自动判断，不会限速。",
                      "Enter your usual download speed or leave it blank for automatic detection. This does not cap speed.")}</p>
                </div>
              </div>}
            </Panel>
            <SchedulingPreferences data={data} locked={locked} onChange={setData} />
          </>}
          {data && section === "apps" && <>
            <Panel className="pref-list">
              <SettingRow title={only} icon={<AppWindow size={18} />}
                description={tr("仅在虚拟网卡模式下生效。手动规则和订阅优先，未命中时仅名单内的应用走聚合，其他直连。",
                  "TUN only. Rules and subscriptions take priority. Other traffic goes direct unless the app is listed.")}>
                <SettingSwitch disabled={busy || live || (routing.protectedDefault && !data.only_apps)} checked={!!data.only_apps}
                  onChange={only_apps => setData({...data, only_apps})} />
              </SettingRow>
            </Panel>
            <Panel className="policy-panel">
              <ApplicationRouting context={routing} apps={apps} only={!!data.only_apps} en={en} />
              <div className="policy-heading">
                <h2><List size={18} aria-hidden="true" />{tr("应用列表", "Applications")}<Chip size="sm" variant="soft">{apps.length} / 32</Chip></h2>
                <Button size="sm" variant="secondary" isDisabled={busy || live || apps.length >= 32}
                  onPress={() => {
                    focusNewApp.current = true;
                    setData({...data, apps: [...apps, {process: ""}]});
                  }}>
                  <Plus size={15}/>{tr("添加应用", "Add application")}
                </Button>
              </div>
              <p className="policy-caption">{tr("同名进程跨网卡共享聚合 TCP 限速，0 表示不限。直连和指定网卡不受影响。", "Same-name processes share aggregated TCP limits across links. Use 0 for unlimited. Direct and pinned routes are exempt.")}</p>
              {!apps.length && <div className="policy-empty">
                <AppWindow size={30} aria-hidden="true" />
                <strong>{tr("还没有添加应用", "No apps added")}</strong>
                <p>{tr("输入进程文件名，例如 steam.exe。需要时再指定域名或端口。", "Add an executable such as steam.exe, optionally with a host or port.")}</p>
              </div>}
              {!!apps.length && <div className="policy-columns policy-app-columns" aria-hidden="true">
                <span>{executable}<sup>*</sup></span><span>{host}</span><span>{port}</span>
                <span>{down} <small>KiB/s</small></span><span>{up} <small>KiB/s</small></span>
              </div>}
              {apps.map((app, i) => {
                const saved = original?.apps?.[i];
                const canTune = !live || !!(saved?.download_kib || saved?.upload_kib);
                const change = (key: string, value: number | string) => setData({...data, apps: apps.map((a,j) => j !== i ? a : {...a, [key]: value})});
                return <div className="policy-app" key={i} role="group" aria-label={app.process || tr(`应用 ${i + 1}`, `Application ${i + 1}`)}>
                  <TextField value={app.process} onChange={v => change("process", v)} isDisabled={busy || live} isRequired>
                    <Label>{executable}</Label>
                    <Input ref={i === apps.length - 1 ? onLastProcessInput : undefined}
                      placeholder="steam.exe" spellCheck={false} autoComplete="off" />
                  </TextField>
                  <TextField value={app.domain ?? ""} onChange={v => change("domain", v)} isDisabled={busy || live}>
                    <Label>{host}</Label>
                    <Input placeholder={tr("可选", "Optional")} spellCheck={false} autoComplete="off" />
                  </TextField>
                  <NumericSetting label={port} value={app.port} max={65535} placeholder={tr("可选","Any")}
                    disabled={busy || live} onChange={v => change("port", v)}/>
                  <NumericSetting label={down} unit="KiB/s" value={app.download_kib} max={1048576}
                    disabled={locked || !canTune} onChange={v => change("download_kib", v)}/>
                  <NumericSetting label={up} unit="KiB/s" value={app.upload_kib} max={1048576}
                    disabled={locked || !canTune} onChange={v => change("upload_kib", v)}/>
                  <IconAction isDisabled={busy || live} label={tr("移除应用", "Remove application")}
                    onPress={() => setData({...data, apps: apps.filter((_, j) => j !== i)})}><Trash2 size={16}/></IconAction>
                </div>;
              })}
            </Panel>
          </>}
          {data && section === "sites" && <Panel className="policy-panel">
            <div className="policy-heading">
              <h2><Globe2 size={18} aria-hidden="true" />{tr("保持站点出口", "Keep sites on one link")}</h2>
              <Chip size="sm" variant="soft">{tr("本地代理", "Proxy")}</Chip>
            </div>
            <p className="policy-caption">{tr("收到真实主机名后，15 分钟内优先复用上次连接成功的网卡。线路不可用时自动重选。", "For known hostnames, prefer the last successful link for 15 minutes while it remains available.")}</p>
            <TextField className="policy-sites" value={hosts} onChange={setHosts} isDisabled={locked} isInvalid={tooManyHosts}>
              <Label>{tr("站点域名", "Hostnames")}</Label>
              <Chip className="policy-host-count" variant="soft" color={tooManyHosts ? "danger" : "default"} size="sm">{hostnames.length} / 128</Chip>
              <TextArea rows={7} spellCheck={false} autoComplete="off" placeholder={"login.example.com\naccount.example.com"} />
              <Description>{tr("每行一个完整域名，不含协议或路径。虚拟网卡模式请使用分流规则。", "One exact hostname per line, without scheme or path. Use routing rules in TUN mode.")}</Description>
              <FieldError>{hostLimitMessage}</FieldError>
            </TextField>
          </Panel>}
        </div>
      </Tabs.Panel>
    </Tabs>
    <Notice visible={!!error} className="policy-error" intent="error">{error}</Notice>
    {data && <footer className="preference-status policy-actions" data-busy={busy} data-dirty={dirty} data-error={!!error || tooManyHosts}>
      <span role="status">{status}</span>
      <Button size="sm" variant="ghost" isDisabled={busy || !dirty || !original} onPress={() => original && reset(original)}>
        <RotateCcw size={15}/>{tr("撤销修改", "Discard edits")}
      </Button>
      <Button size="sm" isPending={busy} isDisabled={locked || preview || !dirty || tooManyHosts} onPress={save}>
        {busy ? <Spinner size="sm" /> : <Save size={15} />}{tr("保存更改", "Save changes")}
      </Button>
    </footer>}
  </main>;
}

import { Button, Checkbox, Chip, Description, Input, Label, Meter, ProgressBar, Spinner, TextField } from "@heroui/react";
import { ServiceMessage } from "../ui/ServiceMessage";
import { Check, ChevronRight, Download, Gauge, Info, Pause, Play, Unplug, X } from "lucide-react";
import { usePageActive } from "../shell/PageActivity";
import { Panel } from "../ui/Surfaces";
import { Notice } from "../ui/Notice";
import { useEffect, useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { appServices, type AdapterView, type TransferStatus } from "../../platform/services";
import { startSerialPoll } from "../../platform/serialPoll";
import "./localTransfer.css";

const size = (n: number) => (n / 1048576).toFixed(2) + " MiB";
const inFlight = (state?: string) => !!state && ["running", "paused", "cancelling"].includes(state);

export function LocalTransfer({adapters, locked, engineRunning, preview, loading, onSelectAdapters}: {
  adapters: AdapterView[]; locked: boolean; engineRunning: boolean; preview: boolean;
  loading?: boolean; onSelectAdapters?: () => void;
}) {
  const active = usePageActive();
  const en = useI18n().locale === "en";
  const tr = (zh: string, english: string) => en ? english : zh;
  const [url, setURL] = useState("");
  const [ids, setIds] = useState<string[]>([]);
  const [probeAlternate, setProbeAlternate] = useState(false);
  const [comparison, setComparison] = useState<string>();
  const [job, setJob] = useState<TransferStatus>();
  const [startError, setStartError] = useState("");
  const [actionError, setActionError] = useState("");
  const [pollError, setPollError] = useState("");
  const [saving, setSaving] = useState(false);
  const busy = inFlight(job?.state);
  const available = adapters.filter(a => a.operational && a.selected && a.allowed !== false);
  const included = available.filter(a => ids.includes(a.id)).map(a => a.id);
  const selection = JSON.stringify(available.filter(a => ids.includes(a.id))
    .map(a => [a.id, a.if_index, a.address, a.ipv6_if_index, a.source_ipv6]));
  useEffect(() => {
    setProbeAlternate(false);
    setComparison(undefined);
  }, [selection, engineRunning]);
  useEffect(() => {
    if (!comparison) return;
    const timer = setTimeout(() => setComparison(undefined), 5 * 60_000);
    return () => clearTimeout(timer);
  }, [comparison]);
  const faster = comparison && job?.comparison_id === comparison && job.compare && job.state === "done"
    && !engineRunning && included.length >= 2
    ? available.find(a => a.id === job.fastest_id && included.includes(a.id)) : undefined;
  const blocked = locked || preview || saving || busy || included.length < 1 || included.length > 4 || !url.trim();
  useEffect(() => {
    if (!active || preview || saving) return;
    let stopped = false;
    let retry = false;
    const stop = startSerialPoll(async () => {
      try {
        const data = await appServices.transfers.status();
        if (stopped) return;
        retry = false;
        setJob(data);
        setPollError("");
        if (inFlight(data.state)) setStartError("");
        else {
          setActionError("");
          stop();
        }
      } catch (e) {
        if (stopped) return;
        setPollError(String(e));
        // The Agent owns the job. Retry only the read, never a transfer command.
        retry = true;
      }
    }, () => retry ? 2000 : 800, {immediate: true});
    return () => { stopped = true; stop(); };
  }, [active, preview, saving]);

  async function submit(action: "download" | "compare" | "pause" | "resume" | "cancel", only?: string) {
    setStartError(""); setActionError(""); setPollError(""); setSaving(true);
    const starting = action === "download" || action === "compare";
    try {
      if (starting) {
        const compare = action === "compare";
        const links = only ? [only] : included;
        const result = await appServices.transfers.start(url.trim(), links, compare,
          !compare && links.length >= 2 && probeAlternate);
        setJob(result);
        setComparison(compare ? result.comparison_id : undefined);
        if (!compare) {
          setURL("");
          setProbeAlternate(false);
        }
      } else {
        setJob(await appServices.transfers.action(action));
      }
    } catch (e) {
      if (starting) setStartError(String(e));
      else setActionError(String(e));
    }
    finally { setSaving(false); }
  }
  const linksLabel = tr("本次使用的网卡", "Links for this task");
  return <Panel className="local-transfer">
      <div className="transfer-body">
        <div className="transfer-intro">
          <span className="transfer-icon"><Gauge size={19} aria-hidden="true" /></span>
          <div>
            <h2>{tr("单卡与多卡测速", "Compare link speeds")}</h2>
            <p>{tr("使用同一个文件对比下载速度，也可以直接下载。", "Compare speeds using the same file or download it directly.")}</p>
          </div>
        </div>
        <TextField type="url" value={url} isDisabled={busy || saving} onChange={value => {
          setURL(value);
          setComparison(undefined);
          setProbeAlternate(false);
        }}>
          <Label>{tr("文件直链", "File URL")}</Label>
          <Input autoComplete="off" spellCheck={false} placeholder="https://example.com/file.zip" />
          <Description>{tr("支持 HTTP 和 HTTPS。文件保存在系统下载文件夹，不覆盖同名文件。", "HTTP and HTTPS links only. Files are saved to Downloads without replacing existing files.")}</Description>
        </TextField>
        <div className="transfer-selection" role="group" aria-label={linksLabel}>
          <div className="transfer-heading">
            <strong>{linksLabel}</strong>
            <Chip size="sm" variant="soft">{included.length} / 4</Chip>
            <span>{tr("下载至少选 1 张，测速至少选 2 张", "Select at least one to download or two to compare")}</span>
            {onSelectAdapters && <Button size="sm" variant="ghost" onPress={onSelectAdapters} isDisabled={saving || busy || loading}>
              {tr("选择网卡", "Select adapters")}<ChevronRight size={15} aria-hidden="true" />
            </Button>}
          </div>
          {loading ? <div className="hm-loading" role="status"><Spinner size="sm" />{tr("正在读取活动网卡", "Loading active adapters")}</div>
            : available.length ? <div className="health-adapter-list transfer-links">
            {available.map(a => {
              const selected = ids.includes(a.id);
              return <Checkbox key={a.id} aria-label={a.name} isSelected={selected}
                isDisabled={busy || saving || (!selected && included.length >= 4)}
                onChange={checked => setIds(old => checked ? [...old, a.id] : old.filter(id => id !== a.id))}>
                <Checkbox.Content className={`health-adapter-choice transfer-choice${selected ? " is-selected" : ""}`}>
                  <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                  <span>
                    <strong>{a.name}</strong>
                    {(a.address || a.source_ipv6) && <small>{a.address || a.source_ipv6}</small>}
                  </span>
                </Checkbox.Content>
              </Checkbox>;
            })}
          </div> : <div className="transfer-empty" role="status">
            <Unplug size={18} aria-hidden="true" />
            <p>{tr("暂无可用网卡。请在「链路体检」中选择已连接的网卡。", "No adapters available. Choose connected adapters in Link check.")}</p>
          </div>}
        </div>
        {!busy && included.length >= 2 && <Checkbox className="transfer-probe" isSelected={probeAlternate} isDisabled={saving}
          onChange={setProbeAlternate}>
          <Checkbox.Content>
            <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
            <span>{tr("允许第二张网卡探测此链接", "Allow a second link to check this URL")}</span>
          </Checkbox.Content>
          <Description>{tr(
            "下载时，首张网卡失败或 750 毫秒内未响应，第二张会额外请求 1 字节。仅用于可重复下载的链接。",
            "If the first link fails or takes over 750 ms, a second link requests one byte. Use only for repeatable downloads.",
          )}</Description>
        </Checkbox>}
        <div className="transfer-notes">
          <Info size={15} aria-hidden="true" />
          <div>
            <p>{tr("测速会按正反顺序各测一轮，每次读取前 8 MiB。需要源站支持分段和强 ETag。", "Compares the first 8 MiB twice in opposite orders. Requires ranges and a strong ETag.")}
              {included.length >= 2 && <strong>{tr(` 预计最多 ${16 * (1 + included.length)} MiB，另有协议开销。`, ` Up to ${16 * (1 + included.length)} MiB plus overhead.`)}</strong>}
            </p>
            <p>{tr("分段下载中断后，重新粘贴同一链接可校验并续传。主动取消会清除断点。", "Paste the same link after interruption to verify and resume ranges. Cancelling removes this task’s checkpoint.")}</p>
          </div>
        </div>
        <div className="transfer-actions">
          {!busy ? <>
            <div className="transfer-availability">
              {preview && <span>{tr("预览模式不发起下载。", "Downloads are off in preview.")}</span>}
              {engineRunning && <span>{tr("请停止聚合后再测速。", "Stop aggregation before comparing.")}</span>}
              {!preview && locked && !loading && <span>{tr("请等待链路体检或网卡同步完成。", "Wait for the link check or adapter sync to finish.")}</span>}
            </div>
            <Button size="sm" variant="secondary" isDisabled={blocked || engineRunning || included.length < 2} onPress={() => submit("compare")}>
              <Gauge size={16}/>{tr("对比测速", "Compare links")}
            </Button>
            <Button size="sm" isDisabled={blocked} onPress={() => submit("download")}>
              <Download size={16}/>{tr("下载文件", "Download file")}
            </Button>
          </> : <>
            {!job?.compare && (!job?.single || job.state === "paused") && <Button size="sm" variant="secondary"
              isDisabled={saving || job?.state === "cancelling"} onPress={() => submit(job?.state === "paused" ? "resume" : "pause")}>
              {job?.state === "paused" ? <><Play size={15}/>{tr("继续", "Resume")}</> : <><Pause size={15}/>{tr("暂停取块", "Pause chunks")}</>}
            </Button>}
            <Button size="sm" variant="danger-soft" isDisabled={saving || job?.state === "cancelling"} onPress={() => submit("cancel")}>
              <X size={15}/>{tr("取消任务", "Cancel task")}
            </Button>
          </>}
        </div>
        <Notice visible={!!(startError || actionError)} intent="error">{startError || actionError}</Notice>
        <Notice visible={!!pollError} intent="warning">{tr("状态刷新失败，正在重试。", "Could not refresh status. Retrying.")} {pollError}</Notice>
        {job?.state && !startError && !pollError && <TransferResult job={job} />}
        {faster && !startError && !pollError && <div className="transfer-shortcut">
          <span>{tr("两轮对照中，这张网卡单独下载都更快。", "This link was faster on its own in both rounds.")}</span>
          <Button size="sm" variant="secondary" isDisabled={blocked} onPress={() => submit("download", faster.id)}>
            {tr(`仅用 ${faster.name} 下载`, `Download via ${faster.name} only`)}
          </Button>
        </div>}
      </div>
  </Panel>;
}

function TransferResult({job}: {job: TransferStatus}) {
  const en = useI18n().locale === "en";
  const tr = (zh: string, english: string) => en ? english : zh;
  if (job.state === "cancelled") return <Notice>{tr("已取消", "Cancelled")}</Notice>;
  if (job.error) return <Notice intent="error"><ServiceMessage message={job.error} fallback="Check the file URL and selected links, then retry the transfer." /></Notice>;
  const state = job.state === "done" ? tr("已完成", "Complete")
    : job.state === "paused" ? tr("已暂停取块", "Paused")
    : job.state === "cancelling" ? tr("正在取消", "Cancelling")
    : tr("传输中", "Transferring");
  const peak = Math.max(1, ...(job.results ?? []).map(r => r.bps));
  return <div className="transfer-result">
    <div className="transfer-heading">
      <Chip role="status" size="sm" variant="soft" color={job.state === "done" ? "success" : "accent"}>
        <span className="transfer-phase motion-inline-swap" key={job.state}>
          {job.state === "done" && <Check size={13} aria-hidden="true" />}{state}
        </span>
      </Chip>
      <strong>{size(job.downloaded)}{job.total > 0 && " / " + size(job.total)}</strong>
    </div>
    {inFlight(job.state) && <ProgressBar aria-label={tr("传输进度", "Transfer progress")} value={job.downloaded}
      maxValue={Math.max(1, job.total)} isIndeterminate={job.total <= 0}>
      <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
    </ProgressBar>}
    {job.resumed ? <p>{tr("复用了已校验的分块", "Reused verified chunks")} · {size(job.resumed)}</p> : null}
    {job.probe_link && <p>{tr("首次响应", "First valid response")} · {job.probe_link}</p>}
    {job.handoffs ? <p>{tr(`跨网卡接力 ${job.handoffs} 次`, `Range handoffs · ${job.handoffs}`)}</p> : null}
    {job.single && <p>{tr("源站无法安全分段，使用单路", "Single link, no verified ranges")}</p>}
    {job.file && <p data-copyable>{job.file}</p>}
    {!!job.results?.length && <>
      {job.results.map((result, i) => {
        const label = result.aggregate ? tr("多卡分段", "Multi-link ranges") : result.name;
        const rate = size(result.bps) + "/s";
        return <div className="transfer-rate" key={i}>
          <span>{label}</span>
          <Meter size="sm" aria-label={label} value={result.bps} maxValue={peak} aria-valuetext={rate}
            color={result.aggregate ? "success" : "accent"}>
            <Meter.Track><Meter.Fill /></Meter.Track>
          </Meter>
          <strong>{rate}</strong>
        </div>;
      })}
      <strong className="transfer-gain">{job.gain == null ? tr("两轮波动过大，无法比较", "Too much variance to compare")
        : tr("相对最快单卡", "Vs fastest link") + " " + (job.gain > 0 ? "+" : "") + (job.gain * 100).toFixed(1) + "%"}</strong>
    </>}
  </div>;
}

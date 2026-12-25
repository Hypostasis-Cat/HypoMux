import { Button, Checkbox, Description, Disclosure, Input, Label, ProgressBar, TextField } from "@heroui/react";
import { Download, Gauge } from "lucide-react";
import { usePageActive } from "../shell/PageActivity";
import { Panel } from "../ui/Surfaces";
import { Notice } from "../ui/Notice";
import { useEffect, useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { appServices, type AdapterView, type TransferStatus } from "../../platform/services";
import "./localTransfer.css";

const size = (n: number) => (n / 1048576).toFixed(2) + " MiB";
const inFlight = (state?: string) => !!state && ["running", "paused", "cancelling"].includes(state);

export function LocalTransfer({adapters, locked, engineRunning, preview}: {
  adapters: AdapterView[]; locked: boolean; engineRunning: boolean; preview: boolean;
}) {
  const active = usePageActive();
  const en = useI18n().locale === "en";
  const tr = (zh: string, english: string) => en ? english : zh;
  const [url, setURL] = useState("");
  const [ids, setIds] = useState<string[]>([]);
  const [probeAlternate, setProbeAlternate] = useState(false);
  const [comparison, setComparison] = useState<string>();
  const [job, setJob] = useState<TransferStatus>();
  const [error, setError] = useState("");
  const [saving, setSaving] = useState(false);
  const [expanded, setExpanded] = useState(false);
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
    if (!active || !expanded || preview || saving) return;
    let stopped = false;
    let timer: ReturnType<typeof setTimeout>;
    async function poll() {
      try {
        const data = await appServices.transfers.status();
        if (stopped) return;
        setJob(data);
        if (inFlight(data.state)) timer = setTimeout(poll, 800);
      } catch (e) {
        if (!stopped) setError(String(e));
      }
    }
    void poll();
    return () => { stopped = true; clearTimeout(timer); };
  }, [active, expanded, preview, saving]);

  async function submit(action: "download" | "compare" | "pause" | "resume" | "cancel", only?: string) {
    setError(""); setSaving(true);
    try {
      if (action === "download" || action === "compare") {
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
    } catch (e) { setError(String(e)); }
    finally { setSaving(false); }
  }
  return <Panel className="local-transfer">
    <Disclosure isExpanded={expanded} onExpandedChange={setExpanded}>
      <Disclosure.Heading>
        <Button className="transfer-trigger" slot="trigger" variant="ghost">
          <Download size={17}/>{tr("聚合对照与直链下载", "Compare links and download a file")}
          <Disclosure.Indicator />
        </Button>
      </Disclosure.Heading>
      <Disclosure.Content><Disclosure.Body className="transfer-body">
      <TextField type="url" value={url} isDisabled={busy || saving} onChange={value => {
        setURL(value);
        setComparison(undefined);
        setProbeAlternate(false);
      }}>
        <Label>{tr("文件直链", "File URL")}</Label>
        <Input autoComplete="off" spellCheck={false} placeholder="https://…" />
      </TextField>
      <p>{tr("勾选本次允许使用的网卡。HTTP(S) 文件会保存到系统下载文件夹，不覆盖同名文件。", "Select links for this task. Direct HTTP(S) downloads go to Downloads without overwriting files.")}</p>
      <div className="local-transfer-row">
        {available.map(a => <Checkbox key={a.id} aria-label={a.name} isSelected={ids.includes(a.id)} isDisabled={busy || saving || (!ids.includes(a.id) && included.length >= 4)}
          onChange={checked => setIds(old => checked ? [...old, a.id] : old.filter(id => id !== a.id))}><Checkbox.Content className="transfer-choice"><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>{a.name}</Checkbox.Content></Checkbox>)}
        {!available.length && <p>{tr("请在上方选择可用网卡。", "Select available links above.")}</p>}
      </div>
      {!busy && included.length >= 2 && <Checkbox isSelected={probeAlternate} isDisabled={saving}
        onChange={setProbeAlternate}>
        <Checkbox.Content className="transfer-choice">
          <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
          <span>{tr("允许第二张网卡探测此链接", "Allow a second link to check this URL")}</span>
        </Checkbox.Content>
        <Description>{tr(
          "下载时，首张网卡失败或 750 毫秒内未响应，第二张会额外请求 1 字节。仅用于可重复下载的链接。",
          "If the first link fails or takes over 750 ms, a second link requests one byte. Use only for repeatable downloads.",
        )}</Description>
      </Checkbox>}
      <p>{tr("对照会分别下载同一文件的前 8 MiB，正反顺序各一轮。需支持分段和强 ETag。", "Compares the first 8 MiB twice in opposite orders. Requires ranges and a strong ETag.")}
        {included.length >= 2 && tr(` 预计最多 ${16 * (1 + included.length)} MiB 有效数据，另有协议开销。`, ` Up to ${16 * (1 + included.length)} MiB of payload plus overhead.`)}
        {engineRunning && tr(" 请停止聚合后再测速。", " Stop aggregation before comparing.")}
        {preview && tr(" 预览模式不发起下载。", " Downloads are off in preview.")}</p>
      <p>{tr("分段任务中断后，重新粘贴同一链接可校验并续传。主动取消会清除该任务的断点。", "Paste the same link after interruption to verify and resume ranges. Cancelling removes this task’s checkpoint.")}</p>
      <div className="local-transfer-row">
        {!busy ? <>
          <Button size="sm" isDisabled={blocked || engineRunning || included.length < 2} onPress={() => submit("compare")}><Gauge size={16}/>{tr("单卡与多卡对照", "Compare links")}</Button>
          <Button size="sm" variant="secondary" isDisabled={blocked} onPress={() => submit("download")}><Download size={16}/>{tr("下载文件", "Download file")}</Button>
        </> : <>
          {!job?.compare && (!job?.single || job.state === "paused") && <Button size="sm" variant="secondary" isDisabled={saving || job?.state === "cancelling"} onPress={() => submit(job?.state === "paused" ? "resume" : "pause")}>
            {job?.state === "paused" ? tr("继续", "Resume") : tr("暂停取块", "Pause chunks")}</Button>}
          <Button size="sm" variant="ghost" isDisabled={saving || job?.state === "cancelling"} onPress={() => submit("cancel")}>{tr("取消任务", "Cancel task")}</Button>
        </>}
      </div>
      {error && <Notice intent="error">{error}</Notice>}
      {job?.state && !error && <div role="status">
        {job.state === "cancelled" ? tr("已取消", "Cancelled") : job.error ? <Notice intent="error">{job.error}</Notice> : <>
          {busy && <ProgressBar aria-label={tr("传输进度", "Transfer progress")} value={job.downloaded}
            maxValue={Math.max(1, job.total)} isIndeterminate={!job.total}>
            <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
          </ProgressBar>}
          {job.state === "done" ? tr("已完成", "Complete") : job.state === "paused" ? tr("已暂停取块", "Paused") : tr("传输中", "Transferring")} · {size(job.downloaded)}{job.total > 0 && " / " + size(job.total)}
          {job.resumed ? <p>{tr("复用了已校验的分块", "Reused verified chunks")} · {size(job.resumed)}</p> : null}
          {job.probe_link && <p>{tr("首次响应", "First valid response")} · {job.probe_link}</p>}
          {job.handoffs ? <p>{tr(`跨网卡接力 ${job.handoffs} 次`, `Range handoffs · ${job.handoffs}`)}</p> : null}
          {job.single && tr(" · 源站无法安全分段，使用单路", " · Single link, no verified ranges")}
          {job.file && <p>{job.file}</p>}
          {job.results?.map((r, i) => <p key={i}>{r.aggregate ? tr("多卡分段", "Multi-link ranges") : r.name}　{size(r.bps)}/s</p>)}
          {job.results && <strong>{job.gain == null ? tr("两轮波动过大，无法比较", "Too much variance to compare") : tr("相对最快单卡", "Vs fastest link") + " " + (job.gain * 100).toFixed(1) + "%"}</strong>}
        </>}
      </div>}
      {faster && !error && <div className="local-transfer-row">
        <span>{tr("两轮对照中，这张网卡单独下载都更快。", "This link was faster on its own in both rounds.")}</span>
        <Button size="sm" variant="secondary" isDisabled={blocked} onPress={() => submit("download", faster.id)}>
          {tr(`仅用 ${faster.name} 下载`, `Download via ${faster.name} only`)}
        </Button>
      </div>}
      </Disclosure.Body></Disclosure.Content>
    </Disclosure>
  </Panel>;
}

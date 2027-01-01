import { Button, Chip, FieldError, Input, Label, Meter, Spinner, TextField } from "@heroui/react";
import { ArrowRight, Check, Copy, Download, Eye, EyeOff, FileJson, Gauge, LockKeyhole, Monitor, Play, Plug, Server, Square, Upload } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../i18n/i18n";
import type { MultipathRequest, MultipathResult, MultipathStatus } from "../platform/services";
import { designPreviewEnabled } from "../preview/enabled";
import { validExitID, validTarget } from "../state/multipath";
import type { GatewaySession, GatewayTask } from "../state/useGatewaySession";
import { Choice } from "./ui/Choice";
import { IconAction, IconToggle } from "./ui/IconAction";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { Segments } from "./ui/Segments";
import { Panel } from "./ui/Surfaces";

function useText() {
  const { locale } = useI18n();
  return (zh: string, en: string) => locale === "en" ? en : zh;
}

export function MultipathPanel({ session, task, onOpen }: {
  session: GatewaySession;
  task: GatewayTask;
  onOpen: (view: GatewayTask | "overview") => void;
}) {
  const t = useText();
  const { status, pending, open, change, readFailed, locked } = session;
  const operationError = session.error?.task === task && session.error.code;
  const running = session.running === task;
  const otherTask = session.running && !running ? session.running : undefined;
  const draft = session.drafts[task];
  const setDraft = (next: MultipathRequest) => session.setDraft(task, next);
  const { mode, scheduler } = draft;
  const proxy = mode === "proxy";
  const local = mode === "independent" || mode === "shared";
  const exit = draft.exit_id?.trim() ?? "";
  const target = draft.target?.trim() ?? "";
  const validExit = validExitID(exit);
  const valid = local || (validExit && (!proxy || validTarget(target)));
  const request = { mode, scheduler, ...(!local && { exit_id: exit }), ...(proxy && { target }) };
  const matching = status?.mode === mode && status.scheduler === scheduler && (local || status.exit_id === exit)
    && (!proxy || status.target === target);
  // Like measurements, a failed trial belongs to the settings it ran with.
  const error = operationError || (matching && status.state === "error" ? status.error || "failed" : "");
  const messages: Record<string, string> = {
    invalid_request: t("请检查出口 ID、目标地址和调度方式。", "Check the exit ID, target and scheduler."),
    unavailable: t("无法确认操作结果，请检查后台服务。", "Could not confirm the operation. Check the background service."),
    timeout: t("测试超时，请检查节点和网卡。", "Test timed out. Check the node and adapters."),
    plan: t("请检查配对文件、出口 ID 和网卡绑定。", "Check the pairing plan, exit ID and adapter bindings."),
    target: t("请填写节点允许的公网 IPv4 地址和端口。", "Use the public IPv4 address and port allowed by the node."),
    transfer: t("传输未完成，请检查配对、网络和节点服务。", "Transfer failed. Check pairing, connectivity and the node service."),
    busy: t("已有任务运行，正在读取当前状态。", "Another task is active. Checking its status."),
  };
  const summary = proxy ? t("最长运行 10 分钟", "Up to 10 minutes")
    : local ? t("本机模拟下载 · 1.5 MiB", "Simulated download · 1.5 MiB")
    : t("节点上传 · 1 MiB", "Upload to node · 1 MiB");
  const description = proxy
    ? t("代理需要认证，离开本页后仍会运行。节点须以 gateway 或 forward 模式允许同一目标。", "Requires authentication and stays active after leaving this page. The node must allow the target in gateway or forward mode.")
    : !local
      ? t("向已配对的 serve 节点发送合成数据，每路限速 1.28 Mbps。加密封装和重传另计。", "Send synthetic data to a paired serve node at up to 1.28 Mbps per path. Encryption and retransmissions add traffic.")
      : mode === "independent"
        ? t("两路各限速 1.28 Mbps，不使用公网流量。", "Two paths capped at 1.28 Mbps each. No internet traffic.")
        : t("两路共用 1.12 Mbps 出口，不使用公网流量。", "Two paths sharing a 1.12 Mbps uplink. No internet traffic.");
  const preview = designPreviewEnabled();
  const busy = pending || (!status && !readFailed);
  const title = proxy ? t("本机 SOCKS5 代理", "Local SOCKS5 proxy") : t("多路径性能测试", "Multipath test");
  const Lead = proxy ? Plug : Gauge;
  return <div className="multipath-panel">
    <NoticeTransition>
      {otherTask && !readFailed && <Notice><div className="mp-heading">
        {proxy ? t("测试正在运行，结束后才能启动代理。", "Wait for the test to finish before starting a proxy.")
          : t("临时代理正在运行，停止代理后才能测试。", "Stop the temporary proxy before running a test.")}
        <Button size="sm" variant="secondary" onPress={() => onOpen(otherTask)}>
          {proxy ? t("查看测试", "View test") : t("查看代理", "View proxy")}<ArrowRight size={14} aria-hidden="true" />
        </Button>
      </div></Notice>}
    </NoticeTransition>
    <Panel className={`gateway-card ${proxy ? "gateway-proxy" : "gateway-test"}`} aria-label={title}>
      <header className="mp-heading">
        <div className="gateway-identity">
          <span className="gateway-icon"><Lead size={19} aria-hidden="true" /></span>
          <div>
            <h2>{title}</h2>
            <p>{proxy ? t("仅接收本机应用的连接，不更改系统代理。", "Local apps only. System proxy settings stay unchanged.")
              : t("比较各条路径的速率和交付占比。", "Compare transfer rates and each path’s share of delivery.")}</p>
          </div>
        </div>
        {!proxy && <Segments label={t("测试方式", "Test type")} disabled={locked} value={local ? "local" : "paired"}
          items={[{ value: "local", label: t("本机对照", "Local"), icon: Monitor },
            { value: "paired", label: t("节点测试", "Paired exit"), icon: Server }]}
          onChange={value => setDraft({ ...draft, mode: value === "local" ? session.drafts.localMode : "paired" })} />}
      </header>
      <div className="mp-fields" data-proxy={proxy}>
        {local ? <Choice label={t("带宽条件", "Bandwidth model")} caption={t("带宽条件", "Bandwidth model")}
          value={mode} disabled={locked} onChange={value => setDraft({ ...draft, mode: value === "shared" ? "shared" : "independent" })}
          items={[{ id: "independent", label: t("两条独立线路", "Independent paths") },
            { id: "shared", label: t("共享出口带宽", "Shared uplink") }]} />
          : <TextField value={draft.exit_id ?? ""} isDisabled={locked} isInvalid={!!exit && !validExit}
              onChange={exit_id => setDraft({ ...draft, exit_id })}>
            <Label>{t("配对出口 ID", "Paired exit ID")}</Label>
            <Input autoComplete="off" spellCheck={false} placeholder="remote_ab" />
            <FieldError>{t("请填写以 remote_ 开头的出口 ID，使用小写字母、数字或下划线。", "Use remote_ followed by lowercase letters, numbers or underscores.")}</FieldError>
          </TextField>}
        {proxy && <TextField value={draft.target ?? ""} isDisabled={locked}
          isInvalid={!!target && !validTarget(target)} onChange={target => setDraft({ ...draft, target })}>
          <Label>{t("固定目标", "Fixed target")}</Label>
          <Input autoComplete="off" spellCheck={false} placeholder={t("公网 IPv4:端口", "Public IPv4:port")} />
          <FieldError>{t("请输入公网 IPv4 和端口 80、443 或 1024–65535。", "Enter a public IPv4 with port 80, 443 or 1024–65535.")}</FieldError>
        </TextField>}
        <Choice label={t("调度方式", "Scheduler")} caption={t("调度方式", "Scheduler")} value={scheduler} disabled={locked}
          onChange={value => setDraft({ ...draft, scheduler: value === "eta" || value === "balanced" ? value : "adaptive" })}
          items={[
            { id: "adaptive", label: t("自适应", "Adaptive"), description: t("比较单路和合用速率，自动选择路径", "Compare individual and joint rates to select paths") },
            { id: "eta", label: t("预计到达时间", "Earliest arrival"), description: t("优先选择预计更早到达的路径", "Prefer the path expected to deliver first") },
            { id: "balanced", label: t("按字节均衡", "Balanced"), description: t("尽量均分可用路径的发送量", "Balance bytes across available paths") },
          ]} />
      </div>
      <div className="mp-action">
        <div>
          <div className="mp-summary">
            <strong>{summary}</strong>
            <Chip size="sm" variant="soft">
              {!preview && <LockKeyhole size={13} aria-hidden="true" />}
              {preview ? t("模拟预览", "Simulated preview") : proxy ? "TLS 1.3" : "QUIC · TLS 1.3"}
            </Chip>
          </div>
          <p className="mp-note">{description}</p>
          {proxy && <p className="mp-note">{t("下载由节点调度，请使用支持 TLS 的应用。", "The node schedules downloads. Use TLS in the application.")}</p>}
        </div>
        {running
          ? <Button variant="secondary" isPending={pending} onPress={() => void change(task)}>
            {pending ? <Spinner size="sm" /> : <Square size={14} aria-hidden="true" />}
            {proxy ? t("停止代理", "Stop proxy") : t("取消测试", "Cancel test")}</Button>
          : <Button isPending={pending} isDisabled={locked || !valid} onPress={() => void change(task, request)}>
            {busy ? <Spinner size="sm" /> : <Play size={15} aria-hidden="true" />}
            {proxy ? t("启动代理", "Start proxy") : t("开始测试", "Run test")}</Button>}
      </div>
      <NoticeTransition>
        {!readFailed && (error ? <Notice intent="error">{messages[error] ?? t("操作失败，请检查网关配置和后台服务。", "Check the gateway configuration and background service.")}</Notice>
          : running && status?.state === "running" && !pending && <div className="mp-running" role="status"><Spinner size="sm" />
            {proxy ? t("正在启动本机代理…", "Starting local proxy…") : t("正在传输并校验数据…", "Transferring and verifying data…")}</div>)}
      </NoticeTransition>
    </Panel>
    {proxy && open && !readFailed && !pending && status?.state === "listening" && status.proxy &&
      <ProxyDetails key={status.expires_at || status.proxy.address} access={status.proxy} expires={status.expires_at} />}
    {matching && !pending && status.state === "completed" && status.result && <Results result={status.result} />}
    {!local && !running && <Panel className="gateway-card mp-help">
      <FileJson size={17} aria-hidden="true" />
      <p>{proxy ? t("从运行概览选择出口可自动填入 ID 和固定目标。", "Choose an exit in Overview to fill in its ID and fixed target.")
        : t("从配对文件的 remote_exits 中获取出口 ID。", "Find the exit ID in remote_exits in the pairing file.")}</p>
      <Button size="sm" variant="ghost" onPress={() => onOpen("overview")}>
        {t("查看配对信息", "View pairing")}<ArrowRight size={15} aria-hidden="true" />
      </Button>
    </Panel>}
  </div>;
}

function Results({ result }: { result: MultipathResult }) {
  const t = useText();
  const { adaptive, paths } = result;
  const total = paths.reduce((sum, p) => sum + p.bytes, 0);
  const upload = result.direction === "upload";
  const state = adaptive && {
    independent: t("当前配速下多路有增益", "Gain at tested rates"),
    shared: t("可能共享瓶颈", "Likely shared bottleneck"),
    limited: t("发送量受限", "Source limited"),
    single: t("仅一条路径", "Single path"),
    unknown: adaptive.rounds < 2 ? t("样本不足", "Insufficient samples") : t("暂无法判断", "Inconclusive"),
  }[adaptive.state];
  const primary = adaptive?.primary;
  const rate = (value: number) => value > 0 ? value.toFixed(2) : "—";
  const DirectionIcon = upload ? Upload : Download;
  const contribution = t("全程有效交付占比", "Share of unique delivery");
  return <Panel className="gateway-card mp-results">
    <header className="mp-heading">
      <h2><DirectionIcon size={17} aria-hidden="true" />{upload ? t("节点上传结果", "Upload results") : t("本机模拟下载结果", "Local download results")}</h2>
      <Chip size="sm" color="success" variant="soft" role="status"><Check size={14} aria-hidden="true" />{t("内容校验通过", "Content verified")}</Chip>
    </header>
    <dl className="mp-metrics">
      <div><dt>{t("全程实测", "Overall rate")}</dt><dd>{rate(result.mbps)} <small>Mbps</small></dd></div>
      {adaptive && <>
        <div><dt>{t("最快单路估速", "Best path estimate")}</dt><dd>{rate(adaptive.single_mbps)} <small>Mbps</small></dd></div>
        <div><dt>{t("多路合用估速", "Joint estimate")}</dt><dd>{rate(adaptive.joint_mbps)} <small>Mbps</small></dd></div>
      </>}
      <div><dt>{t("最长接收间隔", "Longest read gap")}</dt><dd>{result.max_gap_ms.toFixed(0)} <small>ms</small></dd></div>
    </dl>
    {adaptive && <div className="mp-classification">
      <Chip size="sm" variant="soft">{state}</Chip>
      <span>{adaptive.strategy === "primary" ? t(`优先路径 ${primary}`, `Prefer path ${primary}`)
        : adaptive.strategy === "single" ? t("单路发送", "Single path") : t("多路调度", "Multiple paths")}</span>
      <span>{t(`完成 ${adaptive.rounds} 轮估速`, `${adaptive.rounds} estimation rounds`)}</span>
    </div>}
    {adaptive?.state === "unknown" && adaptive.rounds < 2 && <p className="mp-note">
      {t("传输结束前未完成两轮对照。已验证数据交付，暂时无法判断是否共享瓶颈。",
        "Delivery verified. The transfer ended before two full comparisons could establish whether the paths share a bottleneck.")}
    </p>}
    <div className="mp-contributions">
      <h3>{contribution}</h3>
      {paths.map((path, i) => {
        const share = total > 0 ? path.bytes * 100 / total : 0;
        const label = t(`路径 ${i + 1}`, `Path ${i + 1}`);
        const value = share.toFixed(1) + "%";
        return <div className="mp-path" key={i}>
          <span>{label}</span>
          <Meter size="sm" aria-label={`${label} · ${contribution}`} value={share} valueLabel={value}>
            <Meter.Track><Meter.Fill /></Meter.Track>
          </Meter>
          <strong aria-hidden="true">{value}</strong>
          <span>{path.bytes.toLocaleString()} B</span>
          <span>RTT {path.rtt_ms > 0 ? path.rtt_ms.toFixed(1) + " ms" : "—"}</span>
        </div>;
      })}
    </div>
    <p className="mp-note">{upload
      ? t("按配对文件中的路径顺序列出。占比含 52 字节请求头，不重复计算重传。", "Plan order. Shares include the 52-byte request header and exclude duplicates.")
      : t("占比含 112 字节回执，不重复计算重传。本机模拟仅用于对照调度效果。", "Shares include the 112-byte receipt and exclude duplicates. This local simulation compares scheduling behavior.")}</p>
  </Panel>;
}

function ProxyDetails({ access, expires }: { access: NonNullable<MultipathStatus["proxy"]>; expires?: string }) {
  const t = useText();
  const [show, setShow] = useState(false);
  const [notice, setNotice] = useState("");
  const expiry = expires ? new Date(expires) : undefined;
  const copy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      setNotice(t("已复制", "Copied"));
    } catch {
      setNotice(t("复制失败，请手动选择并复制。", "Copy failed. Select and copy manually."));
    }
  };
  if (expiry && expiry.getTime() <= Date.now()) return null;
  return <Panel className="gateway-card mp-access">
    <header className="mp-heading">
      <h2><Plug size={17} aria-hidden="true" />{t("本机 SOCKS5 正在监听", "Local SOCKS5 listening")}</h2>
      {expiry && <Chip size="sm" variant="soft" color="success">{t("到期时间", "Expires at")} {expiry.toLocaleTimeString()}</Chip>}
    </header>
    <p>{t("请在应用内填写以下信息。目标连通性在应用发起连接时验证。", "Enter these details in your app. The target is checked when the app connects.")}</p>
    <dl>{([
      [t("代理地址", "Address"), access.address],
      [t("用户名", "Username"), access.user],
      [t("密码", "Password"), access.password],
    ] as const).map(([label, value], i) => <div key={label}>
      <dt>{label}</dt>
      <dd><code>{i === 2 && !show ? "••••••••" : value}</code>
        {i === 2 && <IconToggle label={show ? t("隐藏密码", "Hide password") : t("显示密码", "Show password")}
          isSelected={show} onChange={setShow}>{show ? <EyeOff size={16} /> : <Eye size={16} />}</IconToggle>}
        <IconAction label={t("复制", "Copy ") + label} onPress={() => void copy(value)}><Copy size={16} /></IconAction>
      </dd>
    </div>)}</dl>
    {notice && <span role="status">{notice}</span>}
  </Panel>;
}

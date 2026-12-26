import { Button, Chip, Disclosure, FieldError, Input, Label, Spinner, TextField } from "@heroui/react";
import { Check, Copy, Eye, EyeOff, LockKeyhole, Play, Square } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";
import { appServices, type MultipathRequest, type MultipathResult, type MultipathStatus } from "../platform/services";
import { designPreviewEnabled } from "../preview/enabled";
import { validExitID, validTarget } from "../state/multipath";
import { usePageActive } from "./shell/PageActivity";
import { Choice } from "./ui/Choice";
import { IconAction } from "./ui/IconAction";
import { Notice } from "./ui/Notice";
import { Segments } from "./ui/Segments";
import { Panel } from "./ui/Surfaces";
import "./multipath.css";

function useText() {
  const { locale } = useI18n();
  return (zh: string, en: string) => locale === "en" ? en : zh;
}

const live = (s?: MultipathStatus) => s?.state === "running" || s?.state === "listening";

function useMultipath() {
  const active = usePageActive();
  const [visible, setVisible] = useState(!document.hidden);
  const [status, setStatus] = useState<MultipathStatus>();
  const [draft, setDraft] = useState<MultipathRequest>({ mode: "independent", scheduler: "adaptive" });
  const [pending, setPending] = useState(false);
  const [readFailed, setReadFailed] = useState(false);
  const [error, setError] = useState("");
  const initialized = useRef(false);
  const busy = useRef(false);
  const revision = useRef(0);
  const open = active && visible;

  useEffect(() => {
    const update = () => setVisible(!document.hidden);
    document.addEventListener("visibilitychange", update);
    return () => document.removeEventListener("visibilitychange", update);
  }, []);

  // The Agent owns the session. Discard its credentials when this view goes
  // away and re-read status on return without starting or stopping anything.
  const polling = !status ? "load" : live(status) ? "monitor" : "off";
  useEffect(() => {
    if (!open) {
      setStatus(undefined);
      setReadFailed(false);
      return;
    }
    if (polling === "off" || pending || readFailed) return;
    const token = ++revision.current;
    const stop = startSerialPoll(async () => {
      try {
        const snapshot = await appServices.multipath.status();
        if (token !== revision.current) return;
        if ((!initialized.current || live(snapshot)) && snapshot.mode && snapshot.scheduler) {
          const { mode, scheduler, exit_id, target } = snapshot;
          setDraft({ mode, scheduler, exit_id, target });
        }
        initialized.current = true;
        setStatus(snapshot);
        setError(current => current === "busy" ? "" : current);
      } catch {
        if (token === revision.current) {
          setStatus(current => current?.proxy ? { ...current, proxy: undefined } : current);
          setReadFailed(true);
        }
      }
    }, 1000, { immediate: true });
    return () => { revision.current++; stop(); };
  }, [open, polling, pending, readFailed]);

  const change = async (request?: MultipathRequest) => {
    if (busy.current) return;
    busy.current = true;
    revision.current++;
    setError("");
    setPending(true);
    try {
      const next = await (request ? appServices.multipath.start(request) : appServices.multipath.stop());
      if (next.state === "error" && next.error === "busy") {
        setError("busy");
        setStatus(undefined);
      } else setStatus(next);
    } catch {
      // A failed reply does not tell us whether the write took effect.
      setError("unavailable");
      setStatus(undefined);
    } finally {
      busy.current = false;
      setPending(false);
      setReadFailed(false);
    }
  };
  return { status, draft, setDraft, pending, open, change, readFailed, retry: () => setReadFailed(false),
    error: error || (status?.state === "error" ? status.error || "failed" : "") };
}

export function MultipathPanel() {
  const t = useText();
  const { status, draft, setDraft, pending, open, change, readFailed, retry, error } = useMultipath();
  const { mode, scheduler } = draft;
  const proxy = mode === "proxy";
  const local = mode === "independent" || mode === "shared";
  const running = live(status);
  const locked = !open || !status || running || pending || readFailed;
  const exit = draft.exit_id?.trim() ?? "";
  const target = draft.target?.trim() ?? "";
  const validExit = validExitID(exit);
  const valid = local || (validExit && (!proxy || validTarget(target)));
  const request = { mode, scheduler, ...(!local && { exit_id: exit }), ...(proxy && { target }) };
  const matching = status?.mode === mode && status.scheduler === scheduler && (local || status.exit_id === exit)
    && (!proxy || status.target === target);
  const messages: Record<string, string> = {
    invalid_request: t("请检查出口 ID、目标地址和调度方式。", "Check the exit ID, target and scheduler."),
    unavailable: t("无法确认操作结果，请检查后台服务。", "Could not confirm the operation. Check the background service."),
    timeout: t("测试超时，请检查节点和网卡。", "Test timed out. Check the node and adapters."),
    plan: t("请检查配对文件、出口 ID 和网卡绑定。", "Check the pairing plan, exit ID and adapter bindings."),
    target: t("请填写节点允许的公网 IPv4 地址和端口。", "Use the public IPv4 address and port allowed by the node."),
    transfer: t("传输未完成，请检查配对、网络和节点服务。", "Transfer failed. Check pairing, connectivity and the node service."),
    busy: t("已有任务运行，正在读取当前状态。", "Another task is active. Checking its status."),
  };
  const description = proxy
    ? t("仅在本机开启认证 SOCKS5，最长 10 分钟。节点须以 forward 模式允许同一目标。", "Authenticated local SOCKS5 for up to 10 minutes. The node must use forward mode with the same target.")
    : !local
      ? t("向已配对的 serve 节点上传 1 MiB 合成数据，每路限速 1.28 Mbps。加密封装和重传另计。", "Upload 1 MiB of synthetic data to a paired serve node at up to 1.28 Mbps per path. Encryption and retransmissions add traffic.")
      : mode === "independent"
        ? t("在本机下载 1.5 MiB 测试数据，两路各限速 1.28 Mbps，不使用公网流量。", "Download 1.5 MiB locally over two paths capped at 1.28 Mbps each. No internet traffic.")
        : t("在本机下载 1.5 MiB 测试数据，两路共用 1.12 Mbps 出口，不使用公网流量。", "Download 1.5 MiB locally over two paths sharing a 1.12 Mbps uplink. No internet traffic.");
  return <div className="multipath-panel">
    <Panel className="tool-surface">
      <header className="mp-heading">
        <Segments label={t("实验模式", "Lab mode")} disabled={locked} value={local ? "local" : mode}
          items={[{ value: "local", label: t("本机对照", "Local") }, { value: "paired", label: t("节点测试", "Paired exit") },
            { value: "proxy", label: t("临时代理", "Proxy") }]}
          onChange={value => setDraft({ ...draft, mode: value === "local" ? "independent" : value })} />
        <span className="mp-private"><LockKeyhole size={14} aria-hidden="true" />
          {designPreviewEnabled() ? t("模拟预览", "Simulated preview") : "QUIC · TLS 1.3"}</span>
      </header>
      <div className="mp-fields">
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
        <Choice label={t("调度方式", "Scheduler")} caption={t("调度方式", "Scheduler")} value={scheduler} disabled={locked}
          onChange={value => setDraft({ ...draft, scheduler: value === "eta" || value === "balanced" ? value : "adaptive" })}
          items={[
            { id: "adaptive", label: t("自适应", "Adaptive"), description: t("比较单路和合用速率，自动选择路径", "Compare individual and joint rates to select paths") },
            { id: "eta", label: t("预计到达时间", "Earliest arrival"), description: t("优先选择预计更早到达的路径", "Prefer the path expected to deliver first") },
            { id: "balanced", label: t("按字节均衡", "Balanced"), description: t("尽量均分可用路径的发送量", "Balance bytes across available paths") },
          ]} />
        {proxy && <TextField className="mp-target" value={draft.target ?? ""} isDisabled={locked}
          isInvalid={!!target && !validTarget(target)} onChange={target => setDraft({ ...draft, target })}>
          <Label>{t("固定目标", "Fixed target")}</Label>
          <Input autoComplete="off" spellCheck={false} placeholder={t("公网 IPv4:端口", "Public IPv4:port")} />
          <FieldError>{t("请输入公网 IPv4 和端口 80、443 或 1024–65535。", "Enter a public IPv4 with port 80, 443 or 1024–65535.")}</FieldError>
        </TextField>}
      </div>
      <Disclosure className="mp-plan tool-description">
        <Disclosure.Heading className="mp-plan-heading">
          <Disclosure.Trigger>{t("配对文件与 TUN 分流", "Pairing plan and TUN routing")}<Disclosure.Indicator /></Disclosure.Trigger>
          <code>{status?.plan_path || "multipath/plan.json"}</code>
        </Disclosure.Heading>
        <Disclosure.Content><Disclosure.Body>
          <p>{t("在配对文件的 remote_exits 中为出口设置 target（公网 IPv4:端口），与节点的 forward 目标一致。每张实体网卡都须在线、已选中或已授权作出口，且 if_index 和 source_ipv4 与当前网卡一致。",
            "Set target in the remote_exits entry to the public IPv4:port allowed by the node in forward mode. Each physical adapter must be online, selected or allowed as an egress, with a matching if_index and source_ipv4.")}</p>
          <p>{t("在分流规则中手动添加进程、域名或 IP 规则并选择该出口。重启 TUN 后，匹配范围内只允许目标 TCP 端口，其他 TCP 端口和 UDP 均被拒绝。",
            "In Routing, add a manual process, domain or IP rule for that exit. After restarting TUN, only the paired TCP port is allowed within the rule. Other TCP ports and UDP are blocked.")}</p>
          <p>{t("进程规则仅匹配该进程访问配对 IP，其他 IP 仍按普通规则处理。域名规则包含子域名，解析到其他 IP 时拒绝连接，不改写目标。",
            "Process rules apply only to the paired IP. Other IPs follow normal rules. Domains include subdomains. Other resolved IPs are blocked without rewriting the destination.")}</p>
        </Disclosure.Body></Disclosure.Content>
      </Disclosure>
      <div className="mp-action">
        <div>
          <p>{description}</p>
          {proxy && <p className="tool-description">{t("离开本页后仍会运行。下载由节点调度，请使用支持 TLS 的应用。", "Runs after you leave this page. The node schedules downloads. Use TLS in the application.")}</p>}
        </div>
        {running
          ? <Button variant="secondary" isPending={pending} onPress={() => void change()}><Square size={14} />
            {proxy ? t("停止代理", "Stop proxy") : t("取消测试", "Cancel test")}</Button>
          : <Button isPending={pending} isDisabled={locked || !valid} onPress={() => void change(request)}>
            <Play size={15} />{proxy ? t("启动代理", "Start proxy") : t("开始测试", "Run test")}</Button>}
      </div>
      {readFailed ? <div className="mp-heading" role="alert">
        {t("未能读取状态，请检查后台服务。", "Status unavailable. Check the background service.")}
        <Button size="sm" variant="secondary" onPress={retry}>{t("重试", "Retry")}</Button>
      </div> : error ? <Notice intent="error">{messages[error] ?? t("操作失败，请检查实验组件。", "Operation failed. Check the lab components.")}</Notice>
        : status?.state === "running" && <div className="mp-private" role="status"><Spinner size="sm" />
          {proxy ? t("正在启动本机代理…", "Starting local proxy…") : t("正在传输并校验数据…", "Transferring and verifying data…")}</div>}
    </Panel>
    {open && !readFailed && !pending && status?.state === "listening" && status.proxy &&
      <ProxyDetails key={status.expires_at || status.proxy.address} access={status.proxy} expires={status.expires_at} />}
    {matching && !pending && status.state === "completed" && status.result && <Results result={status.result} />}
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
  return <Panel className="tool-surface mp-results">
    <header className="mp-heading">
      <h2>{upload ? t("节点上传", "Upload to node") : t("本机下载", "Local download")}</h2>
      <span className="mp-private" role="status"><Check size={15} />{t("内容校验通过", "Content verified")}</span>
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
    {adaptive?.state === "unknown" && adaptive.rounds < 2 && <p className="tool-description">
      {t("传输结束前未完成两轮对照。已验证数据交付，暂时无法判断是否共享瓶颈。",
        "Delivery verified. The transfer ended before two full comparisons could establish whether the paths share a bottleneck.")}
    </p>}
    <div className="mp-contributions">
      <h3>{t("全程有效交付占比", "Share of unique delivery")}</h3>
      {paths.map((path, i) => {
        const share = total > 0 ? path.bytes * 100 / total : 0;
        return <div className="mp-path" key={i}>
          <span>{t(`路径 ${i + 1}`, `Path ${i + 1}`)}</span>
          <div className="mp-bar" aria-hidden="true"><span style={{ width: share + "%" }} /></div>
          <strong>{share.toFixed(1)}%</strong>
          <span>{path.bytes.toLocaleString()} B</span>
          <span>RTT {path.rtt_ms > 0 ? path.rtt_ms.toFixed(1) + " ms" : "—"}</span>
        </div>;
      })}
    </div>
    <p className="tool-description">{upload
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
  return <Panel className="tool-surface mp-access">
    <header className="mp-heading">
      <h2>{t("本机 SOCKS5 正在监听", "Local SOCKS5 listening")}</h2>
      {expiry && <span>{t("到期时间", "Expires at")} {expiry.toLocaleTimeString()}</span>}
    </header>
    <p>{t("请在应用内填写以下信息。目标连通性在应用发起连接时验证。", "Enter these details in your app. The target is checked when the app connects.")}</p>
    <dl>{([
      [t("代理地址", "Address"), access.address],
      [t("用户名", "Username"), access.user],
      [t("密码", "Password"), access.password],
    ] as const).map(([label, value], i) => <div key={label}>
      <dt>{label}</dt>
      <dd><code>{i === 2 && !show ? "••••••••" : value}</code>
        {i === 2 && <IconAction label={show ? t("隐藏密码", "Hide password") : t("显示密码", "Show password")}
          aria-pressed={show} onPress={() => setShow(!show)}>{show ? <EyeOff size={16} /> : <Eye size={16} />}</IconAction>}
        <IconAction label={t("复制", "Copy ") + label} onPress={() => void copy(value)}><Copy size={16} /></IconAction>
      </dd>
    </div>)}</dl>
    {notice && <span role="status">{notice}</span>}
  </Panel>;
}

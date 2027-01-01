import { Button, Checkbox, Chip, Description, FieldError, Input, Label, Modal, Spinner, TextField } from "@heroui/react";
import { Activity, Cable, Check, LockKeyhole, Monitor, Network, Pencil, Plus, Server, Trash2 } from "lucide-react";
import { useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { ServiceMessage } from "../../components/ui/ServiceMessage";
import { appServices, type ProxyCheck, type ProxyEdit, type ProxyReport, type ProxyServer, type RoutingRule } from "../../platform/services";
import { Choice } from "../../components/ui/Choice";
import { ConfirmAction } from "../../components/ui/ConfirmAction";
import { DialogBackdrop, Panel } from "../../components/ui/Surfaces";
import { IconAction } from "../../components/ui/IconAction";
import { Notice } from "../../components/ui/Notice";
import { NoticeTransition } from "../../components/ui/NoticeTransition";
import { isLocalProxy, proxyEndpoint, proxyRoute, proxyType } from "./proxies";
import "./proxies.css";

const empty: ProxyServer = { id: "", name: "", protocol: "socks5", address: "127.0.0.1", port: 7890 };

type Props = {
  servers: ProxyServer[];
  rules: RoutingRule[];
  revision: string;
  disabled: boolean;
  save: (edit: ProxyEdit, revision: string) => Promise<void>;
};

type Result = { id: string; revision: string; message?: string; error?: boolean; report?: ProxyReport };

function ProbeResult({ result }: { result: Result }) {
  const { locale } = useI18n();
  const en = locale === "en";
  if (!result.report) return <Notice intent={result.error ? "error" : "success"}>
    {result.error && result.message ? <ServiceMessage message={result.message} fallback="Check the proxy address and port, then try again." /> : result.message}
  </Notice>;
  const descriptions: Record<ProxyCheck["status"], string> = {
    ok: en ? "OK" : "可用", unreachable: en ? "Unreachable" : "无法连接", auth: en ? "Check credentials" : "认证失败",
    refused: en ? "Rejected" : "代理拒绝", relay: en ? "Invalid relay" : "中继地址无效",
    tls: en ? "TLS failed" : "TLS 验证失败", failed: en ? "Check protocol or network" : "请检查协议和网络",
    no_reply: en ? "No reply" : "未收到回包", skipped: en ? "Skipped" : "未检测",
    unsupported: en ? "Unsupported" : "不支持", disabled: en ? "Disabled" : "已关闭",
  };
  const { port, tcp, udp } = result.report;
  const item = (label: string, check: ProxyCheck) => {
    const ok = check.status === "ok";
    const idle = ["unsupported", "disabled", "skipped"].includes(check.status);
    return <Chip size="sm" variant="soft" color={ok ? "success" : idle ? "default" : "danger"}>
      {label} {descriptions[check.status]}{ok && ` · ${check.ms} ms`}
    </Chip>;
  };
  return <div className="upstream-probe" role="status">
    {item(en ? "Port" : "端口", port)}{item("HTTPS", tcp)}{item("UDP", udp)}
  </div>;
}

export function ProxyServers({ servers, rules, revision, disabled, save }: Props) {
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [editing, setEditing] = useState<ProxyServer | null>(null);
  const [removing, setRemoving] = useState<ProxyServer | null>(null);
  // A reconnect can replace the list while an edit or delete dialog is open.
  const [draftRevision, setDraftRevision] = useState("");
  const [password, setPassword] = useState("");
  const [auth, setAuth] = useState(false);
  const [port, setPort] = useState("");
  const [error, setError] = useState("");
  const [checking, setChecking] = useState<string | null>(null);
  const [probeResult, setResult] = useState<Result | null>(null);
  const result = probeResult?.revision === revision ? probeResult : null;
  const [busy, setBusy] = useState(false);
  const stale = !!(editing || removing) && !busy && draftRevision !== revision;
  const dialogError = stale
    ? text("分流配置已更改，请取消并重新打开以核对最新设置。", "Routing settings changed. Cancel and reopen to review the latest settings.")
    : error;
  const counts = new Map<string, number>();
  for (const rule of rules) {
    const { proxy } = proxyRoute(rule.outbound);
    if (proxy) counts.set(proxy, (counts.get(proxy) ?? 0) + 1);
  }
  const edit = (server: ProxyServer | null) => {
    setEditing(server);
    setDraftRevision(revision);
    setPassword("");
    setAuth(!!server?.username);
    setPort(String(server?.port ?? ""));
    setResult(null);
    setError("");
  };
  const patch = (changes: Partial<ProxyServer>) => {
    if (editing) setEditing({ ...editing, ...changes });
    setResult(null);
    setError("");
  };
  const validPort = /^\d{1,5}$/.test(port) && Number(port) > 0 && Number(port) <= 65535;
  const check = async (server: ProxyServer) => {
    setChecking(server.id);
    setResult(null);
    setError("");
    try {
      const ms = await appServices.routing.checkProxyPort(server.address.trim(), server.port);
      setResult({ id: server.id, revision, message: text(`TCP 端口可达 · ${ms} ms`, `Port reachable (TCP) · ${ms} ms`) });
    } catch (e) {
      setResult({ id: server.id, revision, error: true, message: String(e) });
    } finally { setChecking(null); }
  };
  const probe = async (server: ProxyServer) => {
    setChecking("probe:" + server.id);
    setResult(null);
    setError("");
    try {
      const edit: ProxyEdit = editing ? draft() : {
        id: server.id, name: server.name, address: server.address, port: server.port, protocol: server.protocol,
        username: server.username, process: server.process, tcp_only: server.tcp_only,
      };
      const report = await appServices.routing.probeProxy(edit);
      setResult({ id: server.id, revision, report });
    } catch (e) {
      setResult({ id: server.id, revision, error: true, message: String(e) });
    } finally { setChecking(null); }
  };
  const submit = async (change: ProxyEdit) => {
    if (disabled || busy || stale) return;
    setBusy(true);
    setError("");
    try {
      await save(change, draftRevision);
      edit(null);
      setRemoving(null);
    } catch (e) { setError(String(e)); }
    finally { setBusy(false); }
  };
  const local = editing && isLocalProxy(editing.address);
  const original = servers.find(p => p.id === editing?.id);
  const keepPassword = original?.has_password && editing && original.username === editing.username?.trim()
    && original.address === editing.address.trim() && original.port === Number(port) && original.protocol === editing.protocol;
  const ready = editing?.address.trim() && validPort &&
    (!auth || (editing.username?.trim() && (password || keepPassword)));
  const valid = editing?.name.trim() && ready;
  const draft = (): ProxyEdit => {
    if (!editing) throw new Error("No proxy selected");
    return {
      id: editing.id, name: editing.name.trim(), address: editing.address.trim(), protocol: editing.protocol, port: Number(port),
      tcp_only: editing.protocol === "socks5" && !!editing.tcp_only,
      username: auth ? editing.username?.trim() : "", password: auth ? password : "", process: local ? editing.process?.trim() : "",
    };
  };
  const pending = busy || checking !== null;

  return <Panel className="upstream-panel">
    <div className="upstream-heading">
      <div>
        <h2>{text("代理服务器", "Proxy servers")}</h2>
        <p>{text("在手动规则中选择网卡和代理。热更新对新连接生效，需要重启时会提示。", "Choose an interface and proxy in manual rules. Live changes apply to new connections. You’ll see a notice if TUN needs a restart.")}</p>
      </div>
      <Button size="sm" isDisabled={disabled || pending} onPress={() => edit(empty)}>
        <Plus size={16} />{text("添加代理", "Add proxy")}
      </Button>
    </div>
    <Notice visible={disabled} intent="info">{text("请等待规则保存完成，或先处理未保存的规则。", "Finish saving your rules before editing proxies.")}</Notice>
    {servers.length === 0 ? <div className="routing-empty upstream-empty motion-state-content">
      <Server aria-hidden="true" />
      <strong>{text("还没有代理服务器", "No proxy servers yet")}</strong>
      <span>{text("添加本机代理端口或局域网服务器，支持 SOCKS5 和 HTTP CONNECT。", "Add a local or LAN proxy using SOCKS5 or HTTP CONNECT.")}</span>
    </div> : <div className="upstream-list">
      {servers.map(p => {
        const count = counts.get(p.id) ?? 0;
        const here = isLocalProxy(p.address);
        const Icon = here ? Monitor : Network;
        return <div className="upstream-row" key={p.id}>
          <div className="upstream-symbol"><Icon size={19} aria-hidden="true" /></div>
          <div className="upstream-info">
            <strong>{p.name}{p.has_password && <LockKeyhole size={13} aria-label={text("已配置认证", "Authentication configured")} />}</strong>
            <p>{here ? text("本机", "Local") : text("局域网", "LAN")} · {proxyType(p)} · {proxyEndpoint(p)}{p.process && " · " + p.process}</p>
          </div>
          <span className="upstream-count">{text(`${count} 条规则`, `${count} ${count === 1 ? "rule" : "rules"}`)}</span>
          <div className="upstream-actions">
            <Button size="sm" variant="secondary" isDisabled={pending} onPress={() => void probe(p)} aria-label={text("检测代理 ", "Test proxy ") + p.name}>
              {checking === "probe:" + p.id ? <Spinner size="sm" /> : <Activity size={15} />}{text("检测代理", "Test proxy")}
            </Button>
            <IconAction label={text("编辑 ", "Edit ") + p.name} isDisabled={disabled || pending} onPress={() => edit(p)}><Pencil size={16} /></IconAction>
            <IconAction label={count ? text("请先移除引用此代理的规则", "Remove the rule references first") : text("删除 ", "Delete ") + p.name}
              isDisabled={!!count || disabled || pending} onPress={() => { setError(""); setDraftRevision(revision); setRemoving(p); }}><Trash2 size={16} /></IconAction>
          </div>
          <NoticeTransition>
            {result?.id === p.id && !editing && <ProbeResult result={result} />}
          </NoticeTransition>
        </div>;
      })}
    </div>}
    <div className="upstream-foot">
      <p>{text("「检测代理」通过该代理验证 HTTPS 和 UDP 回包，独立于规则所选网卡。未收到回包时可重试。", "Test proxy checks HTTPS and UDP replies independently of the rule’s adapter. Retry if no reply arrives.")}</p>
      <p>{text("SOCKS5 可转发 UDP 和 QUIC，HTTP CONNECT 仅支持 TCP。关闭 UDP 或代理失联时，相关流量不会改走直连。", "SOCKS5 can carry UDP and QUIC. HTTP CONNECT supports TCP only. Disabled UDP and failed proxy connections never fall back to direct.")}</p>
      <p>{text("本机代理请关闭自身的 TUN。同一代理进程的所有连接共用一个网卡出口。", "Turn off the proxy client’s TUN. Connections from the same local proxy process share one egress.")}</p>
    </div>
    <DialogBackdrop isOpen={!!editing} onOpenChange={open => { if (!open && !pending) edit(null); }}>
      <Modal.Container size="md" placement="center">
        {editing && <Modal.Dialog className="upstream-dialog">
          <Modal.Header><Modal.Heading>{editing.id ? text("编辑代理", "Edit proxy") : text("添加代理", "Add proxy")}</Modal.Heading></Modal.Header>
          <Modal.Body>
            <div className="upstream-fields">
              <TextField value={editing.name} onChange={name => patch({ name })} isDisabled={pending}>
                <Label>{text("名称", "Name")}</Label><Input autoFocus maxLength={64} placeholder={text("例如 办公室代理", "Office proxy")} />
              </TextField>
              <Choice label={text("协议", "Protocol")} caption={text("协议", "Protocol")} value={editing.protocol}
                items={[{ id: "socks5", label: "SOCKS5" }, { id: "http", label: "HTTP CONNECT" }]}
                disabled={pending} onChange={value => patch({ protocol: value as ProxyServer["protocol"] })} />
              <TextField value={editing.address} onChange={address => patch({ address })} isDisabled={pending}>
                <Label>{text("本机或局域网 IP", "Local or LAN IP")}</Label><Input autoComplete="off" spellCheck={false} placeholder="192.168.1.10" />
              </TextField>
              <TextField value={port} onChange={value => { setPort(value); setError(""); setResult(null); }} isDisabled={pending}
                isInvalid={!validPort} validationBehavior="aria">
                <Label>{text("端口", "Port")}</Label><Input inputMode="numeric" placeholder="7890" />
                <FieldError>{text("请输入 1 到 65535 之间的整数。", "Enter a port from 1 to 65535.")}</FieldError>
              </TextField>
              {local && <TextField className="upstream-full" value={editing.process ?? ""} onChange={process => patch({ process })} isDisabled={pending}>
                <Label>{text("代理内核进程（可选）", "Proxy process (optional)")}</Label>
                <Input autoComplete="off" spellCheck={false} placeholder={text("自动识别，例如 mihomo.exe", "Auto-detect, e.g. mihomo.exe")} />
                <Description>{text("留空时，请在启动 TUN 前先启动本机代理。指定网卡将用于该进程的所有连接。", "For auto-detection, start the proxy before TUN. The chosen interface applies to the entire process.")}</Description>
              </TextField>}
              {editing.protocol === "socks5" && <div className="upstream-full">
                <Checkbox isSelected={!editing.tcp_only} isDisabled={pending} onChange={on => patch({ tcp_only: !on })}>
                  <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><Label>{text("转发 UDP（含 QUIC）", "Forward UDP (including QUIC)")}</Label></Checkbox.Content>
                </Checkbox>
                <p>{text("「检测代理」验证 HTTPS 和 STUN 回包。「测试端口」只检查 TCP。", "Test proxy checks HTTPS and STUN replies. Test port checks TCP only.")}</p>
              </div>}
              <Checkbox className="upstream-full" isSelected={auth} isDisabled={pending} onChange={on => { setAuth(on); setPassword(""); setResult(null); setError(""); }}>
                <Checkbox.Content><Checkbox.Control><Checkbox.Indicator /></Checkbox.Control><Label>{text("需要用户名和密码", "Use authentication")}</Label></Checkbox.Content>
              </Checkbox>
              {auth && <>
                <TextField value={editing.username ?? ""} onChange={username => patch({ username })} isDisabled={pending}>
                  <Label>{text("用户名", "Username")}</Label><Input autoComplete="off" spellCheck={false} />
                </TextField>
                <TextField value={password} onChange={value => { setPassword(value); setResult(null); setError(""); }} isDisabled={pending}>
                  <Label>{text("密码", "Password")}</Label><Input type="password" autoComplete="new-password" placeholder={keepPassword ? text("留空保留原密码", "Leave blank to keep") : ""} />
                  {original?.has_password && !keepPassword && !password && <Description>
                    {text("连接信息已更改，请重新输入密码。", "Connection details changed. Enter the password again.")}
                  </Description>}
                </TextField>
                <p className="upstream-full">{text("密码由 Windows 账户保护。仅在可信网络使用，代理认证信息可能明文传输。", "Windows protects saved passwords. Use trusted networks only. Proxy authentication may travel in plain text.")}</p>
              </>}
            </div>
          </Modal.Body>
          <NoticeTransition>
            {(dialogError || result) && <div className="upstream-feedback">
              {dialogError ? <Notice intent="error">{dialogError}</Notice> : result && <ProbeResult result={result} />}
            </div>}
          </NoticeTransition>
          <Modal.Footer>
            <Button size="sm" variant="ghost" isDisabled={pending || stale || !validPort || !editing.address.trim()}
              onPress={() => void check({ ...editing, port: Number(port) })}>
              {checking === editing.id ? <Spinner size="sm" /> : <Cable size={16} />}{text("测试端口", "Test port")}
            </Button>
            <Button size="sm" variant="ghost" isDisabled={pending || stale || !ready} onPress={() => void probe(editing)}>
              {checking === "probe:" + editing.id ? <Spinner size="sm" /> : <Activity size={16} />}{text("检测代理", "Test proxy")}
            </Button>
            <Button size="sm" variant="secondary" isDisabled={pending} onPress={() => edit(null)}>{text("取消", "Cancel")}</Button>
            <Button size="sm" isDisabled={!valid || pending || disabled || stale} onPress={() => void submit(draft())}>
              {busy ? <Spinner size="sm" /> : <Check size={16} />}{text("保存代理", "Save proxy")}
            </Button>
          </Modal.Footer>
        </Modal.Dialog>}
      </Modal.Container>
    </DialogBackdrop>
    <ConfirmAction isOpen={!!removing} title={text("删除代理？", "Delete proxy?")} error={dialogError} disabled={disabled || stale}
      cancelLabel={text("取消", "Cancel")} confirmLabel={text("删除", "Delete")} pending={busy}
      onCancel={() => setRemoving(null)} onConfirm={() => { if (removing) void submit({ id: removing.id, delete: true }); }}>
      {removing?.name}
    </ConfirmAction>
  </Panel>;
}

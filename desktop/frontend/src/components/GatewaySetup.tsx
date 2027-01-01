import { Button, Checkbox, Chip, FieldError, Input, Label, Link, Spinner, TextArea, TextField } from "@heroui/react";
import { ArrowLeft, ArrowRight, Check, Cloud, Copy, FileUp, Globe, Laptop, Network, Plus, RefreshCw, Route, Server, ShieldCheck, Terminal, Trash2 } from "lucide-react";
import { useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { desktopPlatform } from "../platform/desktop";
import type { GatewayProfile, GatewayTransport } from "../platform/services";
import { designPreviewEnabled } from "../preview/enabled";
import { productInfo } from "../product";
import { validTarget, type GatewayExit } from "../state/multipath";
import { parseProfile, useGatewaySetup, type Setup } from "../state/useGatewaySetup";
import { useGatewayExits } from "../state/useGatewayExits";
import { GatewayLive } from "./GatewayLive";
import { GatewayPolicyEditor } from "./GatewayPolicyEditor";
import { GatewayDefault } from "./GatewayDefault";
import { Choice } from "./ui/Choice";
import { ConfirmAction } from "./ui/ConfirmAction";
import { IconAction } from "./ui/IconAction";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { Panel } from "./ui/Surfaces";
import "./gateway-setup.css";

function useText() {
  const { locale } = useI18n();
  return (zh: string, en: string) => locale === "en" ? en : zh;
}
type Routing = (trigger: Element, exit?: GatewayExit) => void;

function Command({ command, label, disabled }: { command: string; label: string; disabled?: boolean }) {
  const t = useText();
  const [notice, setNotice] = useState("");
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(command);
      setNotice(t("已复制", "Copied"));
    } catch { setNotice(t("请手动复制", "Select to copy")); }
  };
  return <div className="gw-command">
    <Terminal size={16} aria-hidden="true" />
    <code tabIndex={0}>{command}</code>
    <div className="gw-buttons">
      <span role="status" className="mp-note">{notice}</span>
      <Button variant="ghost" size="sm" aria-label={label} isDisabled={disabled} onPress={() => void copy()}>
        <Copy size={15} aria-hidden="true" />{t("复制", "Copy")}
      </Button>
    </div>
  </div>;
}

function Introduction({ setup }: { setup: Setup }) {
  const t = useText();
  return <Panel className="gateway-card gw-welcome">
    <div className="gw-intro">
      <h2>{setup.server ? t("添加新的云端网关", "Add another gateway") : t("多条线路，一个公网出口", "Multiple networks, one gateway")}</h2>
      <p>{setup.server ? t("每台服务器独立配对。可以为同一张网卡选择不同协议，再用分流规则决定应用使用哪个网关。",
          "Pair each server separately. Use different protocols for the same adapter and choose a gateway per app in Routing.") :
        t("让浏览器、下载工具或游戏通过你的 Linux 服务器联网。可为应用单独分流，也可把双栈网关设为 TUN 默认出口。",
          "Route individual apps through your Linux server or use a dual-stack gateway as your TUN default.")}</p>
    </div>
    <div className="gw-flow">
      <div><span><Laptop aria-hidden="true" /></span><strong>{t("这台电脑", "This PC")}</strong></div>
      <div className="gw-tracks"><small>{t("有线", "Ethernet")}</small><i /><i /><small>Wi-Fi</small></div>
      <div><span><Cloud aria-hidden="true" /></span><strong>{t("自建服务器", "Your server")}</strong></div>
      <div className="gw-tracks gw-end"><small>IPv4 + IPv6</small><i /></div>
      <div><span><Globe aria-hidden="true" /></span><strong>{t("互联网", "Internet")}</strong></div>
    </div>
    <div className="gw-modes">
      <div><strong>TCP</strong><span>{t("多条线路合传同一个连接", "Bond paths for a single connection")}</span></div>
      <div><strong>UDP</strong><span>{t("双栈版支持多线路分发数据报", "Bond datagrams on a dual-stack gateway")}</span></div>
    </div>
    <div className="gw-buttons">
      <Button onPress={() => setup.navigate("deploy")}><Server size={16} />{t("部署服务端", "Set up server")}</Button>
      <Button variant="secondary" onPress={() => setup.navigate("import")}><FileUp size={16} />{t("已有服务器，导入连接资料", "Import existing server")}</Button>
    </div>
    <p className="mp-note">{t("本机网卡只需能通过 IPv4 连接网关。访问 IPv6 目标需要服务器有 IPv6 出口。",
      "Each adapter only needs IPv4 to reach the gateway. IPv6 destinations require IPv6 on the server.")}</p>
  </Panel>;
}

function GatewayDownloads() {
  const t = useText();
  const { version, repository } = productInfo;
  const mirrors = [
    ["GitHub", repository],
    ["CNB", "https://cnb.cool/Hypostasis-Cat/HypoMux/-"],
  ];
  const files = [
    ["AMD64", "x86_64", `HypoMux-Server-${version}-linux-amd64.tar.gz`],
    ["ARM64", "aarch64", `HypoMux-Server-${version}-linux-arm64.tar.gz`],
    ["SHA-256", "SHA256SUMS.txt", "SHA256SUMS.txt"],
  ];
  return <div className="gw-downloads">
    <strong>{t("配套服务端", "Matching server")} · Linux v{version}</strong>
    {files.map(([label, detail, file]) => <div key={file}>
      <span>{label} <small>{detail}</small></span>
      {mirrors.map(([mirror, base]) => {
        const href = `${base}/releases/download/v${version}/${file}`;
        return <Link key={mirror} href={href} target="_blank" rel="noopener noreferrer"
          aria-label={`${mirror} · ${label}`} onClick={event => {
            if (designPreviewEnabled()) return;
            event.preventDefault();
            void desktopPlatform.openURL(href);
          }}>{mirror}<Link.Icon /></Link>;
      })}
    </div>)}
  </div>;
}

function Deploy({ setup }: { setup: Setup }) {
  const t = useText();
  const [endpoint, setEndpoint] = useState("");
  const [target, setTarget] = useState("");
  const [scope, setScope] = useState("dual");
  const fixed = scope === "fixed";
  const serverValid = validTarget(endpoint) && Number(endpoint.split(":")[1]) >= 1024;
  const targetValid = validTarget(target) && endpoint.split(":")[0] !== target.split(":")[0];
  const valid = serverValid && (!fixed || targetValid);
  // The first public gateway predates -client-version. All subsequent wizard
  // commands must fail before setup if an old binary cannot check the pin.
  const version: string = productInfo.version;
  const pin = version === "3.0.0-beta.6" ? "" : ` -client-version ${version}`;
  const command = "./hypomux-server setup -endpoint " + (valid ? endpoint : "<SERVER_IP>:7443") +
    " -target " + (fixed ? (valid ? target : "<TARGET_IP>:443") : scope === "dual" ? "dual" : "public") + pin;
  return <Panel className="gateway-card">
    <h2><Terminal size={18} />{t("在 Linux 服务器上准备网关", "Prepare your Linux server")}</h2>
    <p>{t("在服务器上运行 ", "Run ")}<code>uname -m</code>{t("，按结果下载下方对应架构的压缩包和校验文件。",
      " on your server. Download the matching archive and checksum file below.")}</p>
    <GatewayDownloads />
    <p>{t("将两个文件放到服务器的用户主目录，运行 ", "Place both files in your home directory on the server and run ")}
      <code>sha256sum -c --ignore-missing SHA256SUMS.txt</code>
      {t("。确认所选压缩包校验通过后解压，进入 ", ". Once your archive passes verification, extract it and enter ")}
      <code>~/hypomux-gateway</code>{t("，再运行下方部署命令。", " to run the setup command below.")}</p>
    <div className="mp-fields">
      <TextField value={endpoint} onChange={setEndpoint} isInvalid={!!endpoint && !serverValid}>
        <Label>{t("服务器公网 IPv4 和端口", "Server public IPv4 and port")}</Label>
        <Input placeholder="IPv4:7443" autoComplete="off" spellCheck={false} />
        <FieldError>{t("请输入公网 IPv4 地址和 1024–65535 之间的端口。", "Enter a public IPv4 address and a port from 1024 to 65535.")}</FieldError>
      </TextField>
      <Choice label={t("转发范围", "Forwarding scope")} caption={t("转发范围", "Forwarding scope")}
        value={scope} onChange={setScope}
        items={[{ id: "dual", label: t("双栈 · IPv4 + IPv6", "Dual stack · IPv4 + IPv6"),
          description: t("推荐 · TCP 和 UDP 多线路聚合", "Recommended · Bond both TCP and UDP") },
          { id: "public", label: t("公网 IPv4 · TCP 和 UDP", "Public IPv4 · TCP and UDP"),
            description: t("兼容旧版 · UDP 使用单条线路", "Legacy mode · Single-path UDP") },
          { id: "fixed", label: t("指定服务 · 仅 TCP", "Fixed service · TCP only") }]} />
      {fixed && <TextField value={target} onChange={setTarget} isInvalid={!!target && !targetValid}>
        <Label>{t("允许访问的目标服务", "Allowed destination")}</Label>
        <Input placeholder="IPv4:443" autoComplete="off" spellCheck={false} />
        <FieldError>{validTarget(target)
          ? t("目标 IP 必须与服务器不同。", "The destination IP must differ from the server IP.")
          : t("请输入公网 IPv4 和端口 80、443 或 1024–65535。", "Enter a public IPv4 with port 80, 443 or 1024–65535.")}</FieldError>
      </TextField>}
    </div>
    {scope === "dual" && <p>{t("有线和 Wi-Fi 网卡都可以只用 IPv4 连接网关。请确认服务器能访问 IPv6 公网。",
      "Both Ethernet and Wi-Fi can reach the gateway over IPv4 alone. Check that the server has outbound IPv6 connectivity.")}</p>}
    <p className="mp-note">{t("服务器端口选 1024–65535，允许 TCP 和 UDP 入站。", "Allow inbound TCP and UDP on the server port (1024–65535). ")}
      {fixed ? t("请使用另一台主机的公网 IP。", "Use a different host for the destination. ") :
        t("由已配对的电脑按分流规则选择公网目标。", "The paired PC selects destinations using TUN rules. ")}
      {t("目标端口支持 80、443 或 1024–65535。", "Destination ports can be 80, 443 or 1024–65535.")}</p>
    <Command key={command} command={command} disabled={!valid} label={t("复制部署命令", "Copy setup command")} />
    {pin && <p className="mp-note">{t("若版本不匹配或无法识别 -client-version，请换用上方同版服务端，再运行原命令。",
      "If the versions differ or -client-version is unknown, download the matching server above and retry the same command.")}</p>}
    <div className="mp-action">
      <div>{t("执行后，复制服务器输出的整行 JSON 连接资料。", "Copy the single line of JSON printed by the server.")}</div>
      <Button onPress={() => setup.navigate("import")}>{t("导入连接资料", "Import profile")}<ArrowRight size={15} /></Button>
    </div>
  </Panel>;
}

function Details({ profile }: { profile: GatewayProfile }) {
  const t = useText();
  return <dl className="gw-details">
    <div><dt><Server size={15} />{t("服务器", "Server")}</dt><dd>{profile.endpoint}</dd></div>
    <div><dt><Globe size={15} />{t("转发范围", "Forwarding scope")}</dt><dd>{profile.version === 3
      ? "IPv4 + IPv6 · TCP / UDP" : profile.version === 2
      ? t("公网 IPv4 · TCP 和 UDP", "Public IPv4 · TCP and UDP") : "TCP " + profile.target}</dd></div>
  </dl>;
}

function ImportProfile({ setup }: { setup: Setup }) {
  const t = useText();
  const [value, setValue] = useState("");
  const [invalid, setInvalid] = useState(false);
  const input = useRef<HTMLInputElement>(null);
  const profile = parseProfile(value);
  const busy = !!setup.pending;
  function update(next: string) {
    const reject = next.includes("PRIVATE KEY") || next.length > 8192;
    setInvalid(reject);
    setValue(reject ? "" : next);
  }
  return <Panel className="gateway-card">
    <div className="mp-heading">
      <h2><FileUp size={18} />{t("添加服务器", "Add server")}</h2>
      <div className="gw-buttons">
        <Input ref={input} type="file" hidden tabIndex={-1} accept=".json,application/json" onChange={async e => {
          const file = e.currentTarget.files?.[0];
          e.currentTarget.value = "";
          if (!file) return;
          try {
            if (file.size > 8192) throw new Error();
            update(await file.text());
          } catch { setInvalid(true); setValue(""); }
        }} />
        <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => input.current?.click()}>{t("选择 JSON 文件", "Choose JSON file")}</Button>
      </div>
    </div>
    <TextField value={value} onChange={update} isDisabled={busy} isInvalid={invalid || (!!value && !profile)}>
      <Label>{t("服务器连接资料", "Server profile")}</Label>
      <TextArea rows={3} autoComplete="off" spellCheck={false} placeholder={t("粘贴 ./hypomux-server profile 输出的 JSON", "Paste JSON from ./hypomux-server profile")} />
    </TextField>
    <Notice visible={invalid || (!!value && !profile)} intent="error">{t("资料格式无效。请仅导入服务端生成的公证书和连接信息，不能包含私钥。",
      "Use the server-generated JSON with the public certificate and addresses. Never import a private key.")}</Notice>
    {profile && <Details profile={profile} />}
    <div className="mp-action">
      <div>{t("请通过可信渠道核对连接资料。设备私钥只保存在这台电脑上。",
        "Check these details over a trusted channel. The device private key stays on this PC.")}</div>
      <Button isPending={setup.pending === "identity"} isDisabled={busy || !profile} onPress={() => profile && void setup.prepare(profile)}>
        {t("生成设备公证书", "Prepare device certificate")}<ArrowRight size={15} />
      </Button>
    </div>
  </Panel>;
}

function Paths({ setup, choose }: { setup: Setup; choose: boolean }) {
  const t = useText();
  const { choices, inventory, edit, paths, pending } = setup;
  const busy = !!pending;
  const dual = setup.profile?.version === 3;
  const dynamic = dual || setup.profile?.version === 2;
  const initial = "auto";
  const udpEnabled = choices.some(a => a.transport !== "tcp");
  const quicFailed = !!paths && !paths.some(path => path.quic_ready);
  return <div className="gw-paths">
    <div className="mp-heading">
      <h2><Network size={17} />{choose ? t("网卡与传输协议", "Network paths and protocols") : t("选择用于验证的网卡", "Choose adapters to verify")}</h2>
      <div className="gw-buttons">
        {!!inventory.length && <span className="mp-note" role="status">{t(`已选 ${choices.length} / 4`, `${choices.length} of 4 selected`)}</span>}
        <IconAction label={t("刷新网卡", "Refresh adapters")} isDisabled={busy} onPress={() => void setup.load()}>
          {pending === "inspect" ? <Spinner size="sm" /> : <RefreshCw size={15} />}
        </IconAction>
      </div>
    </div>
    <Notice visible={!inventory.length}>{t("请先在聚合页面勾选在线的实体网卡，或授权网卡作为出口，然后刷新。","Select or authorize an online physical adapter on the Aggregate page, then refresh.")}</Notice>
    <Notice visible={!!setup.missing} intent="warning"><div className="mp-heading">
      {t("已选网卡离线或地址有变，请重新选择。", "A selected adapter is offline or has a new address. Reselect it.")}
      <Button size="sm" variant="secondary" isDisabled={busy} onPress={() => edit([])}>{t("重新选择", "Clear selection")}</Button>
    </div></Notice>
    {inventory.map(({ if_index, source_ipv4, name }) => {
      const selected = choices.find(a => a.if_index === if_index && a.source_ipv4 === source_ipv4);
      const path = selected && paths?.find(p => p.if_index === if_index);
      return <div className="gw-nic" key={if_index + source_ipv4}>
        <Checkbox aria-label={name} isSelected={!!selected} isDisabled={busy || (!selected && (choices.length >= 4 || setup.missing))}
          onChange={on => edit(on ? [...choices,{ if_index, source_ipv4, transport: initial }] : choices.filter(a => a !== selected))}>
          <Checkbox.Content className="gw-nic-label">
            <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
            <span><strong>{name}</strong><small>{source_ipv4}</small></span>
            {selected && setup.policy.bonding_mode === "failover" && <small className="gw-priority">#{choices.indexOf(selected) + 1}</small>}
          </Checkbox.Content>
        </Checkbox>
        <span className="gw-result" aria-live="polite" data-failed={!!path && !path.transport}>
          {path ? path.transport ? <><strong><Check size={14} />{path.transport === "tcp" ? "TCP + TLS" : "QUIC"}{dynamic && path.quic_ready && path.transport === "tcp" && " · UDP"}</strong>
            <small>{path.rtt_ms} ms · {(path.kbps / 1000).toFixed(2)} Mbps</small></> :
            path.quic_ready && selected?.transport === "split"
              ? <>{t("TCP 未通过", "TCP failed")}<small>{t("QUIC 可用", "QUIC available")}</small></>
              : t("无法连接", "Unreachable") : null}
        </span>
        {(choose || dynamic) && <Choice label={t(name+" 的传输协议",name+" transport")} value={selected?.transport ?? initial} disabled={!selected || busy}
          items={[{ id: "auto", label: t("自动选择", "Auto"), description: t("推荐 · 自动选择 TCP + TLS 或 QUIC", "Recommended · Choose TCP + TLS or QUIC automatically") },
            ...(dynamic ? [{ id: "split", label: t("按应用协议", "Match protocol"), description: "TCP → TLS / TCP · UDP → QUIC" }] : []),
            { id: "tcp", label: t("仅 TCP + TLS", "TCP + TLS only"), description: t("此线路不传 UDP", "No UDP on this path") },
            { id: "quic", label: t("仅 QUIC", "QUIC only") }]}
          onChange={value => edit(choices.map(a => a === selected ? { ...a, transport: value as GatewayTransport } : a))} />}
      </div>;
    })}
    <Notice visible={!!inventory.length && !choices.length} intent="warning">{t("请至少选择一张网卡以验证连接。", "Select at least one adapter to verify the connection.")}</Notice>
    <p className="mp-note">{dual ? t("本机用 IPv4 连接网关，访问 IPv6 目标需要服务器具有 IPv6 出口。自动模式为 TCP 流量选择 TCP + TLS 或 QUIC，UDP 通过多条可用的 QUIC 线路传输。上方速率来自短测。",
      "Adapters use IPv4 to reach the gateway. IPv6 destinations require outbound IPv6 on the server. Auto chooses TCP + TLS or QUIC for TCP traffic. UDP uses available QUIC paths. Rates above are probe samples.") :
      dynamic ? t("自动模式为 TCP 流量选择 TCP + TLS 或 QUIC。此版本的 UDP 走单条 QUIC 线路。速率为短测结果。",
      "Auto chooses TCP + TLS or QUIC for TCP traffic. This version uses a single QUIC path for UDP. Rates are short samples.") :
      t("最多选 4 张网卡。自动模式比较 QUIC 和 TCP + TLS 的短测表现。短测速率不代表实际下载速度。",
        "Select up to four adapters. Auto compares short QUIC and TCP + TLS probes. Probe rates do not predict download speeds.")}</p>
    {choose && dual && choices.length > 0 && (choices.length < 2 || choices.filter(a => a.transport !== "tcp").length === 1) &&
      <p className="mp-note">{choices.length < 2 ? t("再勾选一张网卡，当前线路断开时可由其他可用线路接续传输。",
        "Select another adapter to keep sessions on the same server when a path drops.") :
        t("UDP 只有一条可用线路。若要支持断线切换，请为另一张网卡启用 QUIC。", "UDP has a single path. Enable QUIC on another adapter for path recovery.")}</p>}
    <Notice visible={dynamic && choices.length > 0 && (!udpEnabled || quicFailed)} intent="warning">
      {!udpEnabled ? t("所有线路都设为仅 TCP，匹配的 UDP 流量会被拒绝。", "All paths are TCP only. Matching UDP traffic will be blocked.") :
        t("没有线路通过 QUIC 探测。请检查服务器 UDP 端口，UDP 应用不会自动改为直连。", "No QUIC probe succeeded. Check the server UDP port. UDP traffic will not fall back to a direct connection.")}
    </Notice>
  </div>;
}

function GatewayRules({ exit, label, onOpenRouting }: { exit: GatewayExit; label: string; onOpenRouting?: Routing }) {
  const t = useText();
  const { catalog } = useGatewayExits(true);
  const current = catalog?.exits.find(e => e.id === exit.id && e.target === exit.target);
  return <Panel className="gateway-card gw-routing">
    <div className="mp-heading">
      <h2><Route size={17} />{t("选择使用网关的应用", "Choose apps for this gateway")}
        {current && <Chip size="sm" variant="soft">{t(`已关联 ${current.count} 条规则`, current.count === 1 ? "1 matching rule" : `${current.count} matching rules`)}</Chip>}
      </h2>
      {onOpenRouting && <Button size="sm" onPress={e => onOpenRouting(e.target, exit)}>
        {t("配置分流规则", "Configure routing")}<ArrowRight size={14} />
      </Button>}
    </div>
    {catalog && !current ? <Notice intent="warning">{t("此出口暂不可用，请检查网卡授权和配对信息。", "This exit is unavailable. Check adapter permissions and pairing.")}</Notice> :
      catalog?.restart ? <Notice intent="warning">{t("已更改网关规则，请重启 TUN 以生效。", "Restart TUN to apply changed gateway rules.")}</Notice> :
      <p>{exit.target === "dual" ? t("按进程、域名、IPv4 或 IPv6 网段添加规则，保存后启动或重启 TUN。",
        "Add a process, domain, IPv4 or IPv6 range, then start or restart TUN.") :
        exit.target === "public" ? t("按进程、域名或 IPv4 网段添加规则，保存后启动或重启 TUN。未命中的流量继续使用原有出口。",
        "Add a process, domain or IPv4 range, then start or restart TUN. Other traffic keeps its existing route.") :
        t("添加进程、域名或 IP 规则后启动或重启 TUN。此网关只允许访问已授权的 TCP 目标。",
          "Add a process, domain or IP rule, then start or restart TUN. This gateway allows only the approved TCP destination.")}</p>}
    {exit.target === "dual" && <GatewayDefault key={exit.id} exit={exit.id} label={label} eligible={!!current} />}
  </Panel>;
}

function ServerSwitcher({ setup, failure }: { setup: Setup; failure?: string }) {
  const t = useText();
  const [dialog, setDialog] = useState<{ action: "delete" | "clear_fallbacks"; requested?: boolean }>();
  const { saved, server, dirty, pending } = setup;
  if (!server || !saved?.servers) return null;
  const servers = saved.servers;
  const count = servers.length;
  const busy = !!pending;
  const locked = busy || setup.error === "conflict";
  const clearing = dialog?.action === "clear_fallbacks";
  const label = t("选择服务器", "Select server");
  return <>
    <div className="gw-server-bar">
      <Choice label={label} value={server.exit_id} icon={<Server size={16} aria-hidden="true" />} onChange={setup.select}
        disabled={busy || dirty} items={servers.map(item => ({
          id: item.exit_id, label: (item.name || item.profile.endpoint) +
            (servers.some(other => other !== item && other.name === item.name && other.profile.endpoint === item.profile.endpoint)
              ? " · " + item.id.slice(-6) : ""),
          description: [item.name && item.profile.endpoint, item.error ? t("证书失效", "Expired") :
            item.profile.version === 3 ? "IPv4 + IPv6" : item.profile.version === 2 ? "IPv4" : "TCP " + item.profile.target,
            t(`${item.adapters.length} 条线路`, item.adapters.length === 1 ? "1 path" : `${item.adapters.length} paths`)].filter(Boolean).join(" · "),
        }))} />
      <Chip className="gw-server-count" variant="soft" size="sm">{t(`共 ${count} 台`, count === 1 ? "1 server" : `${count} servers`)}</Chip>
      <div className="gw-buttons">
        {dirty ? <Button size="sm" variant="secondary" isDisabled={busy} onPress={setup.restore}>
          {t("取消修改", "Cancel changes")}</Button> : <>
          <Button size="sm" variant="secondary" isDisabled={busy || count >= 16} onPress={() => setup.navigate("welcome")}>
            <Plus size={15} />{t("添加服务器", "Add server")}
          </Button>
          {!!server.fallback_ids?.length && <Button size="sm" variant="secondary" isDisabled={locked}
            onPress={() => setDialog({ action: "clear_fallbacks" })}>
            {t("清空候选列表", "Clear candidates")}
          </Button>}
          <IconAction label={t("删除服务器", "Delete server")} isDisabled={locked} onPress={() => setDialog({ action: "delete" })}>
            <Trash2 size={16} />
          </IconAction>
        </>}
      </div>
    </div>
    {count >= 16 && <p className="mp-note">{t("已达到 16 台服务器上限。", "The 16-server limit has been reached.")}</p>}
    <ConfirmAction isOpen={!!dialog} title={clearing ? t("清空此出口的候选列表？", "Clear candidates for this exit?") : t("删除这台服务器？", "Delete this server?")}
      confirmLabel={clearing ? t("确认清空", "Confirm clearing") : t("确认删除", "Confirm deletion")} cancelLabel={t("取消", "Cancel")}
      onCancel={() => setDialog(undefined)} onConfirm={() => {
        if (!dialog) return;
        setDialog({ ...dialog, requested: true });
        setup.changeSavedServer(dialog.action, server.id);
      }}
      pending={!!dialog && pending === dialog.action} disabled={locked || dirty} error={dialog?.requested ? failure : undefined}>
      <p className="gw-delete-name"><strong>{server.name || server.profile.endpoint}</strong>{server.name && " · " + server.profile.endpoint}</p>
      <p>{clearing ? t("可离线清空，保留所有服务器、网卡和分流规则。下次启动 TUN 时，此出口将仅使用这台服务器。若它不可用，连接会失败。",
        "This works offline and keeps all servers, adapters and routing rules. The next time TUN starts, this exit will use only this server. Connections will fail if it is unavailable.") :
        t("将从本机移除该网关出口和线路设置。请先解除全局默认、候选服务器和所有分流规则的引用，包括已停用的规则。远端服务会继续运行。",
          "This removes the local exit and its paths. First remove references from global routing, candidate lists and rules, including disabled rules. The remote service will keep running.")}</p>
    </ConfirmAction>
  </>;
}

function ServerSettings({ setup, onOpenRouting }: { setup: Setup; onOpenRouting?: Routing }) {
  const t = useText();
  const approve = setup.stage === "approve";
  const submit = !approve && setup.dirty;
  const busy = !!setup.pending;
  const partial = setup.paths?.some(p => !p.transport);
  const command = "./hypomux-server approve -device '" + setup.device + "' && ./hypomux-server gateway";
  return <>
    {!approve && setup.saved?.exit_id && setup.profile === setup.saved.profile &&
      <GatewayLive key={setup.saved.exit_id} exit={setup.saved.exit_id} inventory={setup.inventory} servers={setup.saved.servers} />}
    <Panel className="gateway-card">
      <div className="mp-heading">
        <h2><ShieldCheck size={18} />{approve ? t("在服务器上批准这台电脑", "Approve this PC on the server") : t("我的服务器", "My server")}</h2>
        {!approve && <Chip size="sm" variant="soft" color={partial || submit ? "warning" : setup.checked ? "success" : "default"}>
          {submit ? t("尚未保存", "Not saved") : partial ? t("部分线路不可用", "Some paths unavailable") :
            setup.checked ? t("上次验证", "Last verified") + " " + setup.checked.toLocaleTimeString() : t("已保存", "Saved")}
        </Chip>}
      </div>
      <Details profile={setup.profile!} />
      {setup.saved?.servers && <TextField value={setup.name} onChange={setup.setName} isInvalid={!setup.validName} isDisabled={busy}>
        <Label>{t("服务器名称", "Server name")}</Label>
        <Input autoComplete="off" placeholder={t("可选，留空使用服务器地址", "Optional, defaults to the server address")} />
        <FieldError>{t("名称最多 40 个字符，仅支持文字、数字、标点、符号和普通空格。",
          "Use up to 40 letters, numbers, punctuation marks, symbols or spaces.")}</FieldError>
      </TextField>}
      {approve && <>
        <p>{t("在服务器原目录运行以下命令，批准这台电脑并启动网关。看到 ready 后保持终端打开，点击下方「验证连接」。", "Run this command in the original server directory. When you see ready, keep the terminal open and verify below.")}</p>
        <Command command={command} label={t("复制批准和启动命令","Copy approval and start command")} />
        <p className="mp-note">{t("新版服务端默认不限累计流量，云厂商仍可能按用量计费。可用 -budget 设置字节额度。", "The new server has no default data cap. Provider charges may apply. Use -budget to set a byte limit.")}</p>
      </>}
      {!approve && setup.supportsPolicy && <GatewayPolicyEditor setup={setup} />}
      <Paths setup={setup} choose={!approve} />
      <Notice visible={!!partial} intent="warning">{t("请取消勾选无法连接的网卡，或调整该线路的协议后重试。", "Deselect failed paths or change their transport before saving.")}</Notice>
      <div className="mp-action">
        <div>{approve ? t("仅验证服务器身份和授权目标，不会启动系统代理。","Checks server identity and target authorization without changing your system proxy.") :
          setup.renameOnly ? t("修改名称会保留原有线路和分流规则。", "Renaming preserves existing paths and routing rules.") :
          submit ? t("新设置将在下次启动 TUN 时生效。","Changes apply at the next TUN start.") :
          t("新连接会按所选协议建立，网关不可用时不会自动直连。","New connections use these settings. There is no direct fallback.")}</div>
        <Button variant={!approve && !submit ? "secondary" : "primary"} isDisabled={busy || !setup.validName || !setup.validPolicy || (!setup.renameOnly && (!setup.choices.length || setup.missing)) || !setup.saved?.revision}
          isPending={setup.pending === "save" || setup.pending === "verify" || setup.pending === "rename"} onPress={() => setup.check(submit)}>
          {setup.renameOnly ? t("保存名称", "Save name") : submit ? t("验证并保存", "Verify and save") : t("验证连接", "Verify connection")}<ArrowRight size={15} />
        </Button>
      </div>
    </Panel>
    {!approve && !submit && setup.saved?.exit_id && setup.profile &&
      <GatewayRules exit={{ id: setup.saved.exit_id, target: setup.profile.target }}
        label={[setup.server?.name, setup.profile.endpoint].filter(Boolean).join(" · ")} onOpenRouting={onOpenRouting} />}
  </>;
}

export function GatewaySetup({ active, onAdvanced, onOpenRouting, running }: {
  active: boolean; onAdvanced: () => void; onOpenRouting?: Routing; running?: "test" | "proxy";
}) {
  const t = useText();
  const setup = useGatewaySetup(active);
  const { stage, saved, pending, error } = setup;
  const quicOnly = setup.paths?.some(p => !p.transport && p.quic_ready &&
    setup.choices.some(a => a.if_index === p.if_index && a.transport === "split"));
  const unavailable = t("无法确认操作结果，请重新读取服务器设置并检查后台服务。","Unable to confirm the result. Reload settings and check the background service.");
  const messages: Record<string,string> = {
    in_use: t("请先解除全局默认、候选服务器和所有分流规则的引用，包括已停用的规则。", "Change or remove all routing rules using this server, including disabled rules. Check the global default and candidate lists too."),
    candidates: t("候选服务器无效，请重新选择 1 至 3 台其他双栈服务器。", "Select one to three other eligible dual-stack servers."),
    duplicate: t("这台服务器已配对，请在服务器列表中选择它。", "This server is already paired. Choose it in the server list."),
    limit: t("服务器或线路数量已达上限，请精简配置后重试。", "Server or path limit reached. Remove unused entries and retry."),
    profile: t("服务器资料或证书无效、已过期，请重新导入。", "The server profile or certificate is invalid or expired. Import it again."),
    plan: t("已有手动配置或配对文件无法读取。向导不会覆盖它，请在高级工具中查看出口和文件位置。", "A custom or unreadable plan is present. The wizard will not overwrite it. Check exits and the file location under Advanced tools."),
    conflict: t("配对文件已更改，请重新载入后确认。", "The pairing plan has changed. Reload it before saving."),
    identity: t("无法读取本机身份，请核对服务器证书和本机配对目录的权限。", "Check the server certificate and local pairing directory permissions."),
    unreachable: quicOnly
      ? t("标有「QUIC 可用」的线路未通过 TCP 验证。请检查服务器 TCP 端口，或为该线路选择「仅 QUIC」或「自动选择」后重试。",
          "For paths marked QUIC available, check the server TCP port or select QUIC only or Auto and retry.")
      : t("验证未通过。请检查设备是否获批、目标是否一致、服务器是否运行以及端口是否可达。","Check device approval, the allowed target, the running server and port access."),
    adapters: t("网卡或地址已变化，请刷新后重新选择。","Adapter details changed. Refresh and select again."),
    invalid_request: t("资料格式或所选线路无效，请检查地址和证书。","Check the profile, addresses, certificate and selected networks."),
    busy: t("后台任务正在运行，请稍后重试。","A task is already running. Try again shortly."),
    timeout: t("验证超时，请检查服务器和线路。","Verification timed out. Check the server and network."),
  };
  if (!active) return null;
  if (!saved) return <div className="hm-loading" role="status"><Spinner size="sm" />{t("正在读取服务器设置…","Reading server settings…")}</div>;
  const step = stage === "deploy" ? 0 : stage === "configure" ? 2 : 1;
  const canReturn = !!saved.profile && (stage !== "configure" || setup.dirty);
  return <div className="gateway-overview gw-setup">
    {designPreviewEnabled() && <Notice>{t("离线预览 · 配对和线路数据均为模拟。","Offline preview · simulated pairing and paths.")}</Notice>}
    <Notice visible={!!running}><div className="mp-heading">{running === "proxy" ? t("临时代理正在运行。","Temporary proxy running.") : t("性能测试正在运行。","Performance test running.")}
      <Button variant="secondary" size="sm" onPress={onAdvanced}>{t("查看任务","View task")}</Button></div></Notice>
    {!saved.revision ? <Notice intent="warning"><div className="mp-heading">{messages[error] ?? unavailable}
      <Button size="sm" variant="secondary" isDisabled={!!pending} onPress={error === "plan" ? onAdvanced : () => void setup.load(true)}>
        {error === "plan" ? t("查看已有出口", "View existing exits") : t("重新载入", "Reload")}
      </Button></div></Notice> : <>
      {setup.editing && <ServerSwitcher key={setup.server?.id + ":" + saved.revision} setup={setup} failure={error ? messages[error] ?? unavailable : undefined} />}
      {!setup.editing && stage !== "welcome" && <div className="gw-stepbar">
        <ol>{[t("部署服务端", "Deploy server"), t("连接服务器", "Connect"), t("配置线路", "Configure paths")].map((name,i) =>
          <li key={name} aria-current={i === step ? "step" : undefined} data-done={i<step}>
            <span>{i < step ? <Check size={13} /> : i+1}</span>{name}</li>)}</ol>
        <div className="gw-buttons">
          {canReturn && <Button variant="ghost" size="sm" isDisabled={!!pending} onPress={setup.restore}>{t("取消修改","Cancel changes")}</Button>}
          <Button variant="ghost" size="sm" isDisabled={!!pending}
            onPress={() => setup.navigate(stage === "approve" ? "import" : "welcome")}>
            <ArrowLeft size={14} />{stage === "configure" && !saved.servers && saved.profile ? t("重新配对", "Pair again") : t("返回","Back")}
          </Button>
        </div>
      </div>}
      {stage === "welcome" && <>
        <Introduction setup={setup} />
        {canReturn && <Button variant="secondary" onPress={setup.restore}>{t("返回已保存的服务器", "Return to saved server")}</Button>}
      </>}
      {stage === "deploy" && <Deploy setup={setup} />}
      {stage === "import" && <ImportProfile setup={setup} />}
      {stage === "configure" && !saved.servers && saved.profile && setup.profile !== saved.profile &&
        <Notice intent="warning">{t("确认保存后将替换原网关设置，原分流规则可能需要重新选择出口。","Saving will replace the previous gateway. You may need to reselect its exit in routing rules.")}</Notice>}
      {setup.editing && setup.server?.error === "profile" ? <Notice intent="warning">
        {t("这台服务器的证书已失效。请添加更新后的服务器，并重新选择分流规则的出口。", "This server certificate is invalid. Add the renewed server and update the affected rules.")}</Notice> :
        (stage === "approve" || stage === "configure") && <ServerSettings setup={setup} onOpenRouting={onOpenRouting} />}
      <NoticeTransition>
        {error && <Notice intent="error"><div className="mp-heading">{messages[error] ?? unavailable}
          {["conflict","unavailable","plan"].includes(error) && <Button variant="secondary" size="sm" onPress={() => void setup.load(true)}>{t("重新载入", "Reload")}</Button>}</div></Notice>}
      </NoticeTransition>
      {error === "unreachable" && !quicOnly && <Panel className="gateway-card">
        <p>{t("如果升级后无法连接，运行 ", "If the connection failed after an update, run ")}
          <code>./hypomux-server version</code>
          {t(" 核对服务端版本。更新时先停止网关，保留 gateway-data，只替换 hypomux-server，重启后重新验证。",
            " to check the server version. To update, stop the gateway, keep gateway-data, replace only hypomux-server, restart and verify again.")}</p>
        <GatewayDownloads />
      </Panel>}
    </>}
  </div>;
}

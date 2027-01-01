import { Button, Chip, Disclosure, Spinner } from "@heroui/react";
import { ArrowRight, ArrowUpRight, BookOpen, Check, Cloud, Copy, FileJson, Gauge, Plug, RefreshCw, Server } from "lucide-react";
import { useEffect, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { useGatewayExits } from "../state/useGatewayExits";
import { dynamicTarget } from "../state/multipath";
import type { GatewaySession, GatewayTask } from "../state/useGatewaySession";
import { GatewayLive } from "./GatewayLive";
import { IconAction } from "./ui/IconAction";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { Panel } from "./ui/Surfaces";

function useText() {
  const { locale } = useI18n();
  return (zh: string, en: string) => locale === "en" ? en : zh;
}

export function GatewayOverview({ session, onOpen, onOpenRouting }: {
  session: GatewaySession;
  onOpen: (task: GatewayTask) => void;
  onOpenRouting?: (trigger: Element) => void;
}) {
  const t = useText();
  const { status, open, running, locked, readFailed } = session;
  const { catalog, refresh } = useGatewayExits(open);
  const ready = !!status && !readFailed;
  const proxy = running === "proxy";
  const result = ready && status.state === "completed" ? status.result : undefined;
  const unavailable = readFailed ? t("状态未知", "Unknown") : t("读取中", "Loading");
  const configure = (id: string, target: string) => {
    session.setDraft("proxy", { ...session.drafts.proxy, exit_id: id, target: dynamicTarget(target) ? "" : target });
    onOpen("proxy");
  };

  return <div className="gateway-overview">
    {open && <GatewayLive />}
    <Panel className="gateway-card gateway-exits" aria-label={t("TUN 分流出口", "TUN exits")}>
      <header className="mp-heading">
        <div className="gateway-identity">
          <span className="gateway-icon"><Cloud size={20} aria-hidden="true" /></span>
          <div>
            <h2>{t("TUN 分流出口", "TUN exits")}{catalog && <Chip size="sm" variant="soft">{catalog.exits.length}</Chip>}</h2>
            <p>{t("仅列出已授权且网卡可用的出口。", "Exits with authorized, available network adapters.")}</p>
          </div>
        </div>
        <div className="gateway-actions">
          <IconAction label={t("刷新出口", "Refresh exits")} isDisabled={catalog === undefined} onPress={refresh}>
            {catalog === undefined ? <Spinner size="sm" /> : <RefreshCw size={16} />}
          </IconAction>
          {onOpenRouting && <Button size="sm" variant="secondary" onPress={event => onOpenRouting(event.target)}>
            {t("分流规则", "Routing")}<ArrowUpRight size={15} aria-hidden="true" />
          </Button>}
        </div>
      </header>
      {catalog === undefined ? <p role="status">{t("正在读取出口…", "Loading exits…")}</p>
        : catalog === null ? <Notice intent="error">{t("无法读取出口，请刷新重试。仍可手动填写配对出口 ID。",
          "Could not load exits. Refresh to retry or enter a paired exit ID manually.")}</Notice>
        : catalog.exits.length ? <ul className="gateway-list">
          {catalog.exits.map(({ id, target, count, label }) => <li key={id}>
            <dl>
              <div><dt>{label && label !== id ? label : t("配对出口 ID", "Paired exit ID")}</dt><dd><Server size={15} aria-hidden="true" /><code>{id}</code></dd></div>
              <div><dt>{t("转发范围", "Forwarding scope")}</dt><dd><code>{target === "dual" ? "IPv4 + IPv6 · TCP / UDP" :
                target === "public" ? t("公网 IPv4 · TCP / UDP", "Public IPv4 · TCP / UDP") : "TCP " + target}</code></dd></div>
              <div><dt>{t("已关联规则", "Matching rules")}</dt><dd>{count}</dd></div>
            </dl>
            <Button size="sm" variant="ghost" isDisabled={locked} onPress={() => configure(id, target)}
              aria-label={t(`将 ${id} 填入临时代理`, `Use ${id} in temporary proxy`)}>
              {t("填入代理", "Use in proxy")}<ArrowRight size={15} aria-hidden="true" />
            </Button>
          </li>)}
        </ul> : <div className="gateway-empty" role="status">
          <Server size={20} aria-hidden="true" />
          <strong>{t("暂无可用于分流的出口", "No eligible exits")}</strong>
          <p>{t("请按下方说明核对配对文件和网卡授权。本机对照无需配对。", "Check the pairing file and adapter permissions below. Local tests work without pairing.")}</p>
        </div>}
      <NoticeTransition>
        {!!catalog?.changed && <Notice intent="warning">{t(`${catalog.changed} 条已启用规则的目标已变更或不可用，请在分流规则中重新选择出口。`,
          `${catalog.changed} enabled ${catalog.changed === 1 ? "rule has a changed or unavailable target" : "rules have changed or unavailable targets"}. Reselect the exits in Routing.`)}</Notice>}
      </NoticeTransition>
    </Panel>
    <div className="gateway-tasks">
      <Panel className="gateway-card gateway-proxy">
        <header className="mp-heading">
          <h2><span className="gateway-icon"><Plug size={19} aria-hidden="true" /></span>{t("临时代理", "Temporary proxy")}</h2>
          <Chip size="sm" variant="soft" color={ready && status.state === "error" && status.mode === "proxy" ? "danger" : ready && proxy ? "success" : "default"}>
            {!ready ? unavailable : status.state === "listening" ? t("监听中", "Listening")
              : proxy ? t("启动中", "Starting") : status.state === "error" && status.mode === "proxy" ? t("启动失败", "Failed") : t("未启动", "Off")}
          </Chip>
        </header>
        <p>{ready && proxy ? <>{status.exit_id} · TCP {status.target}</>
          : t("让应用通过本机 SOCKS5 代理访问固定目标，最长运行 10 分钟。",
            "Forward one fixed target through a local SOCKS5 proxy for up to 10 minutes.")}</p>
        <Button size="sm" variant="ghost" onPress={() => onOpen("proxy")}>
          {proxy ? t("查看代理", "View proxy") : t("配置代理", "Configure proxy")}<ArrowRight size={15} aria-hidden="true" />
        </Button>
      </Panel>
      <Panel className="gateway-card gateway-test">
        <header className="mp-heading">
          <h2><span className="gateway-icon"><Gauge size={19} aria-hidden="true" /></span>{t("性能测试", "Performance")}</h2>
          <Chip size="sm" variant="soft" color={ready && status.state === "error" && status.mode !== "proxy" ? "danger" : result ? "success" : "default"}>
            {!ready ? unavailable : running === "test" ? t("测试中", "Testing") : result ? t("已完成", "Completed")
              : status.state === "error" && status.mode !== "proxy" ? t("测试失败", "Failed") : t("空闲", "Idle")}
          </Chip>
        </header>
        <p>{result ? <>{result.direction === "upload" ? t("节点上传", "Node upload") : t("本机模拟下载", "Simulated download")}
          {" · "}<strong>{result.mbps.toFixed(2)} Mbps</strong></>
          : t("选择本机模拟或节点上传，查看实测速率和各条路径的交付占比。",
            "Compare scheduling locally or test uploads to a paired node and inspect each path’s share.")}</p>
        <Button size="sm" variant="ghost" onPress={() => onOpen("test")}>
          {result || running === "test" ? t("查看测试", "View test") : t("选择测试", "Choose test")}<ArrowRight size={15} aria-hidden="true" />
        </Button>
      </Panel>
    </div>
    <PairingGuide path={status?.plan_path || "multipath/plan.json"} />
  </div>;
}

function PairingGuide({ path }: { path: string }) {
  const t = useText();
  const [copied, setCopied] = useState<"ok" | "failed">();
  const copyPath = async () => {
    try {
      await navigator.clipboard.writeText(path);
      setCopied("ok");
    } catch { setCopied("failed"); }
  };
  useEffect(() => {
    if (!copied) return;
    const timer = window.setTimeout(() => setCopied(undefined), 2500);
    return () => window.clearTimeout(timer);
  }, [copied]);
  return <Panel className="gateway-card mp-plan">
    <div className="mp-plan-path">
      <h2><FileJson size={17} aria-hidden="true" />{t("配对文件", "Pairing file")}</h2>
      <code data-copyable>{path}</code>
      {copied && <span role="status">{copied === "ok" ? t("已复制", "Copied") : t("请手动复制", "Copy manually")}</span>}
      <IconAction label={t("复制配对文件路径", "Copy pairing file path")} onPress={() => void copyPath()}>
        {copied === "ok" ? <Check size={16} /> : <Copy size={16} />}
      </IconAction>
    </div>
    <Disclosure>
      <Disclosure.Heading>
        <Disclosure.Trigger>
          <BookOpen size={17} aria-hidden="true" />{t("节点配对与 TUN 分流说明", "Node pairing and TUN routing")}<Disclosure.Indicator />
        </Disclosure.Trigger>
      </Disclosure.Heading>
      <Disclosure.Content><Disclosure.Body>
        <ol>
          <li><strong>{t("选择节点模式", "Choose the node mode")}</strong>
            <p>{t("节点上传测试使用 serve 模式。临时代理和 TUN 分流使用 gateway 或 forward 模式。", "Use serve for an upload test. Use gateway or forward for the temporary proxy and TUN routing.")}</p>
          </li>
          <li><strong>{t("核对出口与网卡", "Check the exit and adapters")}</strong>
            <p>{t("在配对文件的 remote_exits 中找到出口 ID。每张实体网卡都须在线、已选中或已授权作出口，且 if_index 和 source_ipv4 与当前网卡一致。",
              "Find the exit ID in remote_exits. Each physical adapter must be online, selected or allowed as an egress, with a matching if_index and source_ipv4.")}</p>
          </li>
          <li><strong>{t("配置 TUN 分流", "Set up TUN routing")}</strong>
            <p>{t("按进程、域名或 IP 分流，或在「设置 → 高级网络」中选择双栈网关作为全局默认出口。启动或重启 TUN 后生效。双栈模式支持公网 IPv4 和 IPv6 目标的 TCP 和 UDP 聚合。临时代理仍需指定单个 IPv4 TCP 目标。",
              "Route a process, domain or IP, or choose a dual-stack gateway as the default under Settings → Advanced Network, then start or restart TUN. Dual-stack gateways bond TCP and UDP to public IPv4 and IPv6 destinations. Temporary proxies still require one IPv4 TCP destination.")}</p>
            <p>{t("固定目标模式只允许配对的 TCP 端口。进程规则只匹配配对 IP，域名规则包含子域名，解析到其他 IP 时拒绝连接。",
              "Fixed mode only allows the paired TCP port. Process rules apply only to the paired IP. Domains include subdomains. Other resolved IPs are blocked.")}</p>
          </li>
        </ol>
      </Disclosure.Body></Disclosure.Content>
    </Disclosure>
  </Panel>;
}

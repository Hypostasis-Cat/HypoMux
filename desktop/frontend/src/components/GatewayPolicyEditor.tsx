import { Checkbox } from "@heroui/react";
import { Layers, Network, Server } from "lucide-react";
import { useId } from "react";
import { useI18n } from "../i18n/i18n";
import type { GatewayBondingMode, GatewaySelection } from "../platform/services";
import type { Setup } from "../state/useGatewaySetup";
import { Choice } from "./ui/Choice";
import { Notice } from "./ui/Notice";

export function GatewayPolicyEditor({ setup }: { setup: Setup }) {
  const { locale } = useI18n();
  const heading = useId();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  const { policy, editPolicy, candidates, choices } = setup;
  const mode = policy.bonding_mode ?? "auto";
  const selection = policy.server_selection ?? "fixed";
  const ids = policy.fallback_ids ?? [];
  const invalid = ids.filter(id => !candidates.some(server => server.id === id));
  const busy = !!setup.pending;
  const modes = [
    { id: "auto", label: t("自适应", "Adaptive"), description: t("根据实际传输效果调整参与的线路。", "Adjust path use as delivery rates change.") },
    { id: "speed", label: t("速度优先", "Speed"), description: t("按可用带宽分配流量，适合大文件传输。", "Use available capacity across paths for large transfers.") },
    { id: "latency", label: t("低延迟优先", "Low latency"), description: t("优先使用延迟低、排队短的线路。", "Favor lower round trips and shorter queues.") },
    { id: "redundant", label: t("冗余传输", "Redundant"), description: t("在多条可用线路上发送副本，增加流量消耗。", "Send extra copies over available paths. Uses more data.") },
    { id: "failover", label: t("主备切换", "Hot standby"), description: t("按勾选顺序使用首条可用线路，其余线路待命。", "Use the first available path in selection order. Keep others ready.") },
  ];
  const single = !candidates.length && !ids.length;
  const strategies = [
    { id: "fixed", label: t("仅用这台服务器", "This server only"), description: t("所有连接都使用当前服务器。", "Keep all connections on this server.") },
    { id: "smart", label: t("智能选择", "Smart selection"), disabled: single,
      description: t("综合延迟、速率、负载与近期失败，为新连接选择服务器。", "Rank servers by latency, rate, load and recent failures for new connections.") },
    { id: "failover", label: t("故障转移", "Failover"), disabled: single,
      description: t("优先使用这台服务器，无法建立连接时按顺序尝试备用服务器。", "Prefer this server. Try backups in order if the connection fails to open.") },
  ];
  const pool = selection !== "fixed";
  return <div className="gw-policy">
    <h2><Layers size={17} aria-hidden="true" />{t("连接策略", "Connection policy")}</h2>
    <div className="gw-policy-options">
      <Choice label={t("聚合模式", "Bonding mode")} caption={t("聚合模式", "Bonding mode")}
        items={modes} value={mode} disabled={busy} icon={<Network size={15} aria-hidden="true" />}
        hint={modes.find(item => item.id === mode)?.description}
        onChange={value => editPolicy({ bonding_mode: value as GatewayBondingMode })} />
      <Choice label={t("服务器选择", "Server selection")} caption={t("服务器选择", "Server selection")}
        items={strategies} value={selection} disabled={busy} icon={<Server size={15} aria-hidden="true" />}
        hint={single ? t("再添加一台双栈服务器即可启用智能选择或故障转移。", "Add another dual-stack server to enable smart selection or failover.") :
          strategies.find(item => item.id === selection)?.description}
        onChange={value => editPolicy({ server_selection: value as GatewaySelection })} />
    </div>
    {mode !== "auto" && <p className="mp-note">{t("请将客户端和参与的服务器都升级至 r5 或更新版本。", "Use r5 or later on this PC and all participating servers.")}</p>}
    {mode === "failover" && choices.length > 1 && <p className="mp-note">
      {t("线路优先级按勾选顺序排列。UDP 跳过仅 TCP 的线路。", "Check paths in priority order. UDP skips TCP-only paths.")}
    </p>}
    {pool && <div className="gw-candidates" role="group" aria-labelledby={heading}>
      <strong id={heading}>{selection === "smart" ? t("其他候选服务器", "Additional candidates") : t("备用服务器", "Backup servers")} · {ids.length}/3</strong>
      <p className="mp-note">{selection === "failover" && t("按勾选顺序尝试。", "Backups follow selection order. ")}
        {t("各服务器使用自己的网卡和此出口的聚合模式，不再转选其他服务器。切换服务器会改变公网 IP，已有连接断开后需要重连。",
          "Each server uses its own adapters with this exit’s bonding mode. Lists do not cascade. Switching servers changes your public IP. Interrupted sessions must reconnect.")}</p>
      <div className="gw-candidate-options">
        {[...candidates.map(item => item.id), ...invalid].map(id => {
          const entry = candidates.find(item => item.id === id);
          const index = ids.indexOf(id);
          const name = entry?.name || entry?.profile.endpoint || id;
          const tcpOnly = entry?.adapters.every(adapter => adapter.transport === "tcp");
          return <Checkbox key={id} aria-label={name} isSelected={index !== -1} isDisabled={busy || (index === -1 && ids.length >= 3)}
            onChange={on => editPolicy({ fallback_ids: on ? [...ids, id] : ids.filter(value => value !== id) })}>
            <Checkbox.Content className="gw-nic-label">
              <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
              <span><strong>{name}</strong>
                <small>{entry ? [entry.name && entry.profile.endpoint, tcpOnly ? t("仅 TCP", "TCP only") : "TCP / UDP"].filter(Boolean).join(" · ") :
                  t("不可用，请取消勾选", "Unavailable. Deselect this server.")}</small>
              </span>
              {selection === "failover" && index !== -1 && <small className="gw-priority">#{index + 1}</small>}
            </Checkbox.Content>
          </Checkbox>;
        })}
      </div>
      <Notice visible={!setup.validPolicy} intent="warning">{t("请选择 1 至 3 台可用的双栈服务器。", "Select one to three available dual-stack servers.")}</Notice>
    </div>}
  </div>;
}

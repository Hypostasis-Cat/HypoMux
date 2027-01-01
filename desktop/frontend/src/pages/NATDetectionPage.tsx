import { Panel } from "../components/ui/Surfaces";
import { Notice } from "../components/ui/Notice";
import { usePageActive } from "../components/shell/PageActivity";
import { Alert, Button, Chip, Input, Spinner } from "@heroui/react";
import { Choice } from "../components/ui/Choice";
import { IconAction } from "../components/ui/IconAction";
import { ConfirmAction } from "../components/ui/ConfirmAction";
import { Check, CircleCheck, Globe, Play, Plus, RefreshCw, Square, Trash2, TriangleAlert, X } from "lucide-react";
import { useCallback, useEffect, useMemo, useRef, useState } from "react";
import {
  appServices,
  type AdapterView,
  type NATDetectionResult,
  type NATServerSnapshot,
} from "../platform/services";
import { startSerialPoll } from "../platform/serialPoll";
import type { EnginePhase } from "../state/useEngineState";
import { isNATDetectionBlocked } from "./natDetectionPolicy";

type Text = (zh: string, en: string) => string;
type Notify = (title: string, message: string, intent?: "success" | "error" | "warning") => void;

type NATDetectionPageProps = {
  adapters: AdapterView[];
  enginePhase?: EnginePhase;
  loading: boolean;
  preview: boolean;
  text: Text;
  notify: Notify;
};

const emptyResult = (): NATDetectionResult => ({ state: "idle" });

const previewServers = (): NATServerSnapshot => ({
  selected_id: "auto",
  servers: [
    { id: "builtin-miwifi", name: "小米 STUN", address: "stun.miwifi.com:3478", built_in: true },
    { id: "builtin-stuntman", name: "STUNTMAN 官方", address: "stunserver2025.stunprotocol.org:3478", built_in: true },
    { id: "builtin-voipgate", name: "Pion / VoIPGate", address: "stun.voipgate.com:3478", built_in: true },
  ],
});

const previewResult = (adapter: AdapterView): NATDetectionResult => ({
  state: "completed",
  adapter_id: adapter.id,
  name: adapter.name,
  address: adapter.address,
  nat_type: adapter.kind === "wifi" ? "symmetric" : "full_cone",
  mapping_behavior: adapter.kind === "wifi" ? "address_port_dependent" : "endpoint_independent",
  filtering_behavior: adapter.kind === "wifi" ? "address_port_dependent" : "endpoint_independent",
  public_endpoint: adapter.kind === "wifi" ? "198.51.100.26:48192" : "203.0.113.18:52144",
  server: "stun.voipgate.com:3478",
  detail: "RFC 5780 mapping and filtering tests completed",
  duration_ms: 1846,
  started_at: new Date(Date.now() - 1846).toISOString(),
  completed_at: new Date().toISOString(),
});

const previewFailure = (adapter: AdapterView): NATDetectionResult => ({
  state: "inconclusive",
  adapter_id: adapter.id,
  name: adapter.name,
  address: adapter.address,
  nat_type: "inconclusive",
  mapping_behavior: "inconclusive",
  filtering_behavior: "inconclusive",
  detail: "All configured STUN servers failed",
  duration_ms: 6120,
  completed_at: new Date().toISOString(),
  attempts: [
    { server: "stun.voipgate.com:3478", resolved: "185.125.180.70:3478", code: "timeout", detail: "binding request: STUN response timeout", duration_ms: 3010 },
    { server: "stun.example.com:3478", code: "unsupported", detail: "STUN server does not support RFC 5780 OTHER-ADDRESS", duration_ms: 110 },
  ],
});

const previewFirewallLimited = (adapter: AdapterView): NATDetectionResult => ({
  ...previewResult(adapter),
  state: "inconclusive",
  nat_type: "inconclusive",
  mapping_behavior: "endpoint_independent",
  filtering_behavior: "inconclusive",
  host_firewall_limited: true,
  detail: "Windows Firewall may have blocked STUN responses from the alternate endpoint",
  duration_ms: 6032,
  attempts: [{
    server: "stun.miwifi.com:3478",
    resolved: "111.206.174.2:3478",
    code: "host_firewall",
    detail: "Mapping completed, but Windows Firewall can affect alternate-endpoint replies",
    duration_ms: 6032,
  }],
});

export function NATDetectionPage({ adapters, enginePhase, loading, preview, text, notify }: NATDetectionPageProps) {
  const eligible = useMemo(
    () => adapters.filter((adapter) => adapter.operational && Boolean(adapter.address)),
    [adapters],
  );
  const [adapterID, setAdapterID] = useState("");
  const [result, setResult] = useState<NATDetectionResult>(emptyResult);
  const [serverSnapshot, setServerSnapshot] = useState<NATServerSnapshot>({ selected_id: "auto", servers: [] });
  const [addingServer, setAddingServer] = useState(false);
  const [serverAddress, setServerAddress] = useState("");
  const [serverBusy, setServerBusy] = useState(false);
  const [serverChange, setServerChange] = useState<"restore" | NATServerSnapshot["servers"][number] | null>(null);
  const [changeError, setChangeError] = useState("");
  const addButton = useRef<HTMLButtonElement>(null);
  const restoreAddFocus = useRef(false);
  const [firewallBusy, setFirewallBusy] = useState(false);
  const [cancelling, setCancelling] = useState(false);
  const active = usePageActive();
  const mounted = useRef(true);
  const epoch = useRef(0);
  const localRun = useRef(false);
  const previewTimer = useRef<number | undefined>(undefined);

  useEffect(() => {
    mounted.current = true;
    return () => {
      mounted.current = false;
      window.clearTimeout(previewTimer.current);
    };
  }, []);

  useEffect(() => {
    if (adapterID && eligible.some((adapter) => adapter.id === adapterID)) return;
    const preferred = eligible.find((adapter) => adapter.id === result.adapter_id)
      ?? eligible.find((adapter) => adapter.selected)
      ?? eligible[0];
    setAdapterID(preferred?.id ?? "");
  }, [adapterID, eligible, result.adapter_id]);

  useEffect(() => {
    if (!preview || epoch.current > 0) return;
    const preferred = eligible.find((adapter) => adapter.selected) ?? eligible[0];
    const fixture = new URLSearchParams(window.location.search).get("nat");
    setResult(preferred
      ? fixture === "failed" ? previewFailure(preferred) : fixture === "firewall" ? previewFirewallLimited(preferred) : previewResult(preferred)
      : emptyResult());
  }, [eligible, preview]);

  // Attach to an existing Agent run when this page opens. Never let a slow
  // initial read or a background poll replace a newer local operation.
  useEffect(() => {
    if (preview || !active || localRun.current) return;
    let attached = true;
    const version = epoch.current;
    void appServices.diagnostics.natLatest()
      .then((latest) => {
        if (!attached || version !== epoch.current) return;
        setResult(latest ?? emptyResult());
        if (latest?.state === "running" && latest.adapter_id) setAdapterID(latest.adapter_id);
      })
      .catch(() => { /* A missing persisted result is equivalent to idle. */ });
    return () => { attached = false; };
  }, [active, preview]);

  useEffect(() => {
    if (preview) {
      setServerSnapshot(previewServers());
      return;
    }
    void appServices.diagnostics.natServers()
      .then((snapshot) => { if (mounted.current) setServerSnapshot(snapshot); })
      .catch((error) => notify(
        text("无法读取 STUN 服务器", "Unable to load STUN servers"),
        error instanceof Error ? error.message : String(error),
        "warning",
      ));
  }, [notify, preview, text]);

  const running = result.state === "running";
  useEffect(() => {
    if (!running) {
      setCancelling(false);
      return;
    }
    if (preview || !active) return;
    let attached = true;
    const version = epoch.current;
    const stop = startSerialPoll(async () => {
      if (localRun.current) return;
      const latest = await appServices.diagnostics.natLatest();
      if (attached && version === epoch.current) setResult(latest);
    }, 400);
    return () => { attached = false; stop(); };
  }, [active, preview, running]);

  const engineBlocked = isNATDetectionBlocked(enginePhase);
  const selected = eligible.find((adapter) => adapter.id === adapterID);
  const selectedServer = serverSnapshot.servers.find((server) => server.id === serverSnapshot.selected_id);

  const run = useCallback(async () => {
    if (localRun.current || running || serverBusy || !mounted.current) return;
    if (engineBlocked) {
      notify(
        text("请先停止聚合", "Stop aggregation first"),
        text(
          "NAT 检测需要直连所选物理网卡；聚合运行时会改变代理、TUN 或路由路径，检测结果可能失败或不准确。",
          "NAT detection needs a direct path through the selected physical adapter. Aggregation changes proxy, TUN, or routing paths, making the result unreliable.",
        ),
        "warning",
      );
      return;
    }
    if (!selected) {
      notify(
        text("尚未选择网卡", "No adapter selected"),
        text("请选择一张拥有有效 IPv4 的活动网卡。", "Select an active adapter with a valid IPv4 address."),
        "warning",
      );
      return;
    }
    const version = ++epoch.current;
    localRun.current = true;
    setResult({
      state: "running",
      adapter_id: selected.id,
      name: selected.name,
      address: selected.address,
      started_at: new Date().toISOString(),
    });
    if (preview) {
      previewTimer.current = window.setTimeout(() => {
        if (!mounted.current || epoch.current !== version) return;
        localRun.current = false;
        setResult(previewResult(selected));
      }, 850);
      return;
    }
    try {
      const final = await appServices.diagnostics.runNAT(selected.id, serverSnapshot.selected_id);
      if (!mounted.current || epoch.current !== version) return;
      setResult(final);
      if (final.state === "cancelled") return;
      notify(
        final.state === "completed" ? text("NAT 检测完成", "NAT detection complete") : text("NAT 类型未能判定", "NAT type inconclusive"),
        final.state === "completed"
          ? text("已完成 UDP 映射与过滤行为测试。", "UDP mapping and filtering tests completed.")
          : text("请查看检测证据和失败原因。", "Review the evidence and failure reason."),
        final.state === "completed" ? "success" : "warning",
      );
    } catch (error) {
      if (!mounted.current || epoch.current !== version) return;
      const latest = await appServices.diagnostics.natLatest().catch(() => undefined);
      if (!mounted.current || epoch.current !== version) return;
      setResult(latest ?? emptyResult());
      notify(text("NAT 检测失败", "NAT detection failed"), error instanceof Error ? error.message : String(error));
    } finally {
      if (epoch.current === version) localRun.current = false;
    }
  }, [engineBlocked, notify, preview, running, selected, serverBusy, serverSnapshot.selected_id, text]);

  const cancel = useCallback(async () => {
    if (!running || cancelling) return;
    if (preview) {
      ++epoch.current;
      localRun.current = false;
      window.clearTimeout(previewTimer.current);
      setResult((current) => ({ ...current, state: "cancelled", completed_at: new Date().toISOString() }));
      return;
    }
    const version = epoch.current;
    setCancelling(true);
    try {
      await appServices.diagnostics.cancelNAT();
    } catch (error) {
      if (!mounted.current || version !== epoch.current) return;
      setCancelling(false);
      notify(text("取消失败", "Cancel failed"), error instanceof Error ? error.message : String(error));
    }
  }, [cancelling, notify, preview, running, text]);

  const chooseServer = useCallback(async (id: string) => {
    if (preview) {
      setServerSnapshot((current) => ({ ...current, selected_id: id }));
      return;
    }
    setServerBusy(true);
    try {
      setServerSnapshot(await appServices.diagnostics.selectNATServer(id));
    } catch (error) {
      notify(text("无法选择服务器", "Unable to select server"), error instanceof Error ? error.message : String(error));
    } finally {
      setServerBusy(false);
    }
  }, [notify, preview, text]);

  const closeServerEditor = useCallback(() => {
    restoreAddFocus.current = true;
    setServerAddress("");
    setAddingServer(false);
  }, []);

  useEffect(() => {
    if (!addingServer && !serverBusy && restoreAddFocus.current) {
      restoreAddFocus.current = false;
      if (active) addButton.current?.focus();
    }
  }, [active, addingServer, serverBusy]);

  const addServer = async () => {
    const value = serverAddress.trim();
    if (!value || serverBusy || running) return;
    setServerBusy(true);
    try {
      if (preview) {
        const address = value.includes(":") ? value : `${value}:3478`;
        const id = `custom-${Date.now()}`;
        setServerSnapshot((current) => ({
          selected_id: id,
          servers: [...current.servers, { id, name: value, address, built_in: false }],
        }));
      } else {
        const added = await appServices.diagnostics.addNATServer("", value);
        const custom = added.servers[added.servers.length - 1];
        // Adding and selecting are separate writes. A selection failure must
        // not leave a saved address in the editor ready for a duplicate add.
        setServerSnapshot(added);
        if (custom) {
          try {
            setServerSnapshot(await appServices.diagnostics.selectNATServer(custom.id));
          } catch (error) {
            closeServerEditor();
            notify(text("服务器已保存，请手动选择", "Server saved. Select it manually."), String(error), "warning");
            return;
          }
        }
      }
      closeServerEditor();
      notify(text("STUN 服务器已添加", "STUN server added"), text("新服务器已保存并设为当前选择。", "The new server was saved and selected."), "success");
    } catch (error) {
      notify(text("无法添加服务器", "Unable to add server"), error instanceof Error ? error.message : String(error));
    } finally {
      setServerBusy(false);
    }
  };

  const confirmServerChange = async () => {
    if (!serverChange || serverBusy || running) return;
    setServerBusy(true);
    setChangeError("");
    try {
      if (serverChange === "restore") {
        setServerSnapshot(preview ? previewServers() : await appServices.diagnostics.resetNATServers());
        notify(text("已恢复内置服务器", "Built-in servers restored"), text("服务器列表与自动选择顺序已恢复。", "The server list and automatic order were restored."), "success");
      } else {
        const { id } = serverChange;
        setServerSnapshot(preview ? {
          selected_id: "auto",
          servers: serverSnapshot.servers.filter(server => server.id !== id),
        } : await appServices.diagnostics.removeNATServer(id));
      }
      setServerChange(null);
    } catch (error) {
      setChangeError(error instanceof Error ? error.message : String(error));
    } finally {
      setServerBusy(false);
    }
  };

  const allowFirewallAndRetry = useCallback(async () => {
    setFirewallBusy(true);
    try {
      if (!preview) await appServices.diagnostics.allowNATFirewallTraffic();
      notify(
        text("已允许 STUN 检测回包", "STUN probe replies allowed"),
        text("仅为 HypoMux 放行入站 UDP；现在重新检测。", "Inbound UDP was allowed only for HypoMux. Retesting now."),
        "success",
      );
      await run();
    } catch (error) {
      notify(text("无法调整防火墙", "Unable to update firewall"), error instanceof Error ? error.message : String(error), "error");
    } finally {
      setFirewallBusy(false);
    }
  }, [notify, preview, run, text]);

  const behaviorLabel = (behavior?: NATDetectionResult["mapping_behavior"]) => ({
    direct: text("无 NAT", "No NAT"),
    endpoint_independent: text("端点无关", "Endpoint-independent"),
    address_dependent: text("地址相关", "Address-dependent"),
    address_port_dependent: text("地址与端口相关", "Address-and-port-dependent"),
    inconclusive: text("无法判定", "Inconclusive"),
  })[behavior ?? "inconclusive"];

  const typeMeta = {
    direct: {
      label: text("公网直连", "Publicly reachable"), tone: "success" as const,
      summary: text("本机地址与 STUN 观察到的地址一致，没有检测到 NAT 地址转换。", "The local and STUN-observed endpoints match; no address translation was detected."),
    },
    full_cone: {
      label: text("全锥型 NAT", "Full-cone NAT"), tone: "success" as const,
      summary: text("映射和过滤均为端点无关，对打洞与点对点连接最友好。", "Mapping and filtering are endpoint-independent, the most P2P-friendly behavior."),
    },
    restricted_cone: {
      label: text("受限锥型 NAT", "Restricted-cone NAT"), tone: "default" as const,
      summary: text("映射保持稳定，但入站响应需要来自曾访问过的远端地址。", "The mapping stays stable, while inbound traffic is limited to previously contacted addresses."),
    },
    port_restricted_cone: {
      label: text("端口受限锥型 NAT", "Port-restricted-cone NAT"), tone: "warning" as const,
      summary: text("映射保持稳定，但入站响应同时受远端地址和端口限制。", "The mapping stays stable, while inbound traffic is restricted by remote address and port."),
    },
    symmetric: {
      label: text("对称型 NAT", "Symmetric NAT"), tone: "danger" as const,
      summary: text("公网映射会随目标变化，点对点打洞更困难，部分场景需要中继。", "The public mapping changes with the destination, making P2P traversal harder and sometimes requiring relay."),
    },
    unknown: {
      label: text("混合型行为", "Mixed behavior"), tone: "warning" as const,
      summary: text("检测到了非典型的映射与过滤组合，请结合下方原始行为判断。", "A non-classic mapping/filtering combination was observed; review the raw behaviors below."),
    },
    inconclusive: {
      label: result.host_firewall_limited ? text("待校准", "Needs calibration") : text("无法判定", "Inconclusive"), tone: "warning" as const,
      summary: result.host_firewall_limited
        ? text("本机防火墙可能影响备用端点回包，放行 HypoMux 后重测即可得到可靠分类。", "The host firewall may affect alternate-endpoint replies. Allow HypoMux and retest for a reliable classification.")
        : text("当前证据不足，可能是 UDP 被阻断、超时，或 STUN 服务器不支持 RFC 5780。", "Evidence is insufficient. UDP may be blocked or timed out, or the STUN server may not support RFC 5780."),
    },
  }[result.nat_type ?? "inconclusive"];

  const detail = (() => {
    if (result.state === "cancelled") return text("检测已由用户取消。", "Detection was cancelled.");
    if (result.detail?.includes("OTHER-ADDRESS")) return text("STUN 服务器未提供 RFC 5780 所需的 OTHER-ADDRESS。", "The STUN server did not provide the RFC 5780 OTHER-ADDRESS attribute.");
    if (result.detail?.toLowerCase().includes("timeout")) return text("UDP 探测超时；请检查防火墙、公司网络或上游是否限制 STUN。", "UDP probes timed out; check firewall, corporate-network, or upstream STUN restrictions.");
    if (result.detail?.includes("fake-IP")) return text("域名被解析到 Fake-IP；请关闭 DNS 劫持，或改用 IP 地址形式的 STUN 服务器。", "The hostname resolved to a fake-IP; disable DNS interception or use an IP-based STUN endpoint.");
    if (result.host_firewall_limited) return text("Windows 防火墙可能拦截了 STUN 备用地址回包。重测前系统会请求管理员权限，放行规则仅作用于 HypoMux。", "Windows Firewall may have blocked alternate STUN replies. Windows will request administrator approval; the allow rule applies only to HypoMux.");
    if (result.detail?.includes("All configured")) return text("所有已配置 STUN 服务器均未完成检测，请查看下方逐项记录。", "No configured STUN server completed the test; review the attempt history below.");
    return result.detail || text("未返回更多细节。", "No additional detail was returned.");
  })();

  const attemptLabel = (code: string) => ({
    success: text("检测成功", "Succeeded"),
    timeout: text("3 秒内无响应", "No response within 3 seconds"),
    unsupported: text("不支持 RFC 5780", "RFC 5780 unsupported"),
    fake_ip: text("解析为 Fake-IP", "Resolved to fake-IP"),
    resolve_failed: text("域名解析失败", "DNS resolution failed"),
    invalid_response: text("响应格式不兼容", "Incompatible response"),
    network_error: text("网络错误", "Network error"),
    host_firewall: text("受本机防火墙影响", "Host firewall interference"),
  })[code] ?? code;

  const completed = result.completed_at
    ? new Intl.DateTimeFormat(undefined, { hour: "2-digit", minute: "2-digit", second: "2-digit" }).format(new Date(result.completed_at))
    : "—";

  return (
    <section className="nat-page health-view-enter" aria-live="polite">
      <Panel className={`nat-control${engineBlocked ? " is-engine-blocked" : ""}`}>
        <div className="nat-control-copy">
          <span className="nat-icon"><Globe size={17} /></span>
          <div>
            <strong>{text("选择检测出口", "Choose an egress adapter")}</strong>
            <span>{text("按出口检测，每次选择一张网卡。", "Test one adapter egress at a time.")}</span>
          </div>
        </div>
        <Notice className="nat-engine-warning" intent="warning" visible={engineBlocked && !running}>
          {enginePhase === "waiting_network" ? <>
            <Alert.Title>{text("请先在首页取消等待", "Cancel the wait on Home first")}</Alert.Title>
            <Alert.Description>{text("网卡就绪后会自动启动聚合，可能影响 NAT 检测结果。", "Automatic startup when adapters are ready could affect NAT results.")}</Alert.Description>
          </> : <>
            <Alert.Title>{text("请先停止聚合再检测", "Stop aggregation before testing")}</Alert.Title>
            <Alert.Description>{text(
              "聚合会改变当前网络路径，无法保证结果属于所选物理网卡。停止后即可检测，现有配置不会被修改。",
              "Aggregation changes the active network path, so the result cannot be attributed reliably to the selected physical adapter. Stop it to test; your configuration will not be changed.",
            )}</Alert.Description>
          </>}
        </Notice>
        <div className="nat-control-fields">
          <Choice className="nat-adapter-dropdown" caption={text("出口网卡", "Egress adapter")}
            label={text("检测出口网卡", "Egress adapter to test")} value={adapterID}
            placeholder={text("请选择活动网卡", "Select an active adapter")}
            disabled={loading || running || eligible.length === 0} onChange={setAdapterID}
            selectedText={selected && `${selected.name} · ${selected.address}`}
            items={eligible.map(item => ({ id: item.id, label: item.name, description: item.address }))} />
          <div className="nat-stun-field">
            <span>STUN</span>
            <div className="nat-stun-editor">
              {addingServer ? (
                <div className="nat-stun-mode nat-stun-mode-add">
                  <Input
                    autoFocus
                    value={serverAddress}
                    readOnly={serverBusy}
                    disabled={running}
                    spellCheck={false}
                    autoComplete="off"
                    placeholder="stun.example.com:3478"
                    aria-label={text("新 STUN 服务器地址", "New STUN server address")}
                    onChange={event => setServerAddress(event.target.value)}
                    onKeyDown={event => {
                      if (event.nativeEvent.isComposing || event.nativeEvent.keyCode === 229 || event.repeat || serverBusy) return;
                      if (event.key === "Enter") { event.preventDefault(); void addServer(); }
                      if (event.key === "Escape") { event.preventDefault(); closeServerEditor(); }
                    }} />
                  <IconAction label={text("保存 STUN 服务器", "Save STUN server")} variant="primary"
                    isDisabled={running || !serverAddress.trim()} isPending={serverBusy} onPress={addServer}>
                    {serverBusy ? <Spinner aria-hidden="true" size="sm" /> : <Check size={17} />}
                  </IconAction>
                  <IconAction label={text("取消添加", "Cancel adding")} isDisabled={serverBusy} onPress={closeServerEditor}>
                    <X size={17} />
                  </IconAction>
                </div>
              ) : (
                <div className="nat-stun-mode nat-stun-mode-select">
                  <Choice className="nat-stun-dropdown" label={text("STUN 服务器", "STUN server")}
                    value={serverSnapshot.selected_id} disabled={running || serverBusy}
                    selectedText={serverSnapshot.selected_id === "auto"
                      ? text(`自动选择 · ${serverSnapshot.servers.length} 台`, `Automatic · ${serverSnapshot.servers.length} servers`)
                      : selectedServer?.address}
                    items={[
                      { id: "auto", label: text("自动选择", "Automatic selection"),
                        description: text(`按顺序尝试 ${serverSnapshot.servers.length} 台服务器`, `Try ${serverSnapshot.servers.length} servers in order`) },
                      ...serverSnapshot.servers.map(server => ({ id: server.id, label: server.name, description: server.address })),
                      { id: "restore-builtins", label: text("恢复内置服务器", "Restore built-in servers") },
                    ]}
                    onChange={id => {
                      if (id === "restore-builtins") { setChangeError(""); setServerChange("restore"); }
                      else void chooseServer(id);
                    }} />
                  <IconAction ref={addButton} isDisabled={running || serverBusy}
                    label={text("添加 STUN 服务器", "Add STUN server")} onPress={() => setAddingServer(true)}>
                    <Plus size={17} />
                  </IconAction>
                  <IconAction isDisabled={running || serverBusy || !selectedServer}
                    label={text("删除当前 STUN 服务器", "Delete selected STUN server")}
                    onPress={() => { if (selectedServer) { setChangeError(""); setServerChange(selectedServer); } }}>
                    <Trash2 size={17} />
                  </IconAction>
                </div>
              )}
            </div>
          </div>
        </div>
        <div className="nat-control-actions">
          {running ? (
            <Button onPress={cancel} isPending={cancelling} variant="secondary" size="sm">
              {cancelling ? <Spinner size="sm" /> : <Square size={17} />}
              {cancelling ? text("正在取消", "Cancelling") : text("取消检测", "Cancel")}
            </Button>
          ) : (
            <Button
              isDisabled={engineBlocked || loading || serverBusy || firewallBusy || !selected || serverSnapshot.servers.length === 0}
              onPress={run}
              size="sm">{result.state === "idle" ? <Play size={17} /> : <RefreshCw size={17} />}
              {result.state === "idle" ? text("开始检测", "Start detection") : text("重新检测", "Test again")}
            </Button>
          )}
        </div>
      </Panel>

      <ConfirmAction isOpen={serverChange !== null} onCancel={() => setServerChange(null)} onConfirm={confirmServerChange}
        pending={serverBusy} disabled={running} error={changeError} cancelLabel={text("取消", "Cancel")}
        title={serverChange === "restore" ? text("恢复内置服务器？", "Restore built-in servers?") : text("删除 STUN 服务器？", "Delete STUN server?")}
        confirmLabel={serverChange === "restore" ? text("确认恢复", "Restore") : text("确认删除", "Delete")}>
        {serverChange === "restore"
          ? text("当前列表将被内置服务器替换，所有自定义地址会被移除，并恢复自动选择。", "Replace the list with the built-in servers, remove all custom addresses and return to automatic selection.")
          : text(`将移除 ${serverChange?.address ?? ""}，并切换到自动选择。`, `Remove ${serverChange?.address ?? ""} and return to automatic selection.`)}
      </ConfirmAction>

      <div className="nat-content">
        {running ? (
          <Panel className="nat-status-card nat-running nat-state-enter">
            <Spinner size="md" />
            <div role="status"><strong>{cancelling ? text("正在取消检测", "Cancelling detection") : text("正在分析 NAT 行为", "Analyzing NAT behavior")}</strong>
              <span>{result.name ?? selected?.name} · {result.address ?? selected?.address}</span></div>
            <ol><li>{text("建立 STUN 基准映射", "Establishing baseline STUN mapping")}</li><li>{text("比较不同目标的公网映射", "Comparing mappings across destinations")}</li><li>{text("验证入站过滤条件", "Testing inbound filtering conditions")}</li></ol>
          </Panel>
        ) : result.state === "idle" ? (
          <Panel className="nat-status-card nat-idle nat-state-enter">
            <Globe size={17} />
            <div><strong>{text("尚未进行 NAT 类型检测", "No NAT detection yet")}</strong><span>{text("选择出口后，将发送少量 UDP STUN 探针，不会改变代理、路由或网卡配置。", "A few UDP STUN probes will be sent after selecting an egress. Proxy, routing, and adapter settings are not changed.")}</span></div>
          </Panel>
        ) : result.state === "cancelled" ? (
          <Panel className="nat-status-card nat-idle nat-state-enter">
            <TriangleAlert size={17} />
            <div role="status"><strong>{text("检测已取消", "Detection cancelled")}</strong><span>{detail}</span></div>
          </Panel>
        ) : (
          <Panel className={`nat-result-card nat-result-${typeMeta.tone} nat-state-enter`}>
            <div className="nat-result-hero">
              <span className="nat-result-icon">{result.state === "completed" ? <CircleCheck size={17} /> : <TriangleAlert size={17} />}</span>
              <div><span>{text("检测结果", "Detection result")}</span><strong>{typeMeta.label}</strong><p>{typeMeta.summary}</p></div>
              <Chip color={typeMeta.tone} variant="soft" size="sm">{result.state === "completed" ? text("判定完成", "Completed") : text("证据不足", "Inconclusive")}</Chip>
            </div>
            <div className="nat-evidence-grid">
              <div><span>{text("映射行为", "Mapping behavior")}</span><strong>{behaviorLabel(result.mapping_behavior)}</strong></div>
              <div><span>{text("过滤行为", "Filtering behavior")}</span><strong>{behaviorLabel(result.filtering_behavior)}</strong></div>
              <div><span>{text("公网端点", "Public endpoint")}</span><strong>{result.public_endpoint || "—"}</strong></div>
              <div><span>{text("检测网卡", "Tested adapter")}</span><strong>{result.name || selected?.name || "—"}</strong><small>{result.address}</small></div>
              <div><span>STUN</span><strong>{result.server || "—"}</strong></div>
              <div><span>{text("耗时 / 完成时间", "Duration / completed")}</span><strong>{result.duration_ms ? `${(result.duration_ms / 1000).toFixed(2)} s` : "—"}</strong><small>{completed}</small></div>
            </div>
            {result.host_firewall_limited ? (
              <Alert className="nat-firewall-warning" status="warning" role="status">
                <Alert.Indicator />
                <Alert.Content>
                  <Alert.Title>{text("本机防火墙影响了过滤测试", "Host firewall affected the filtering test")}</Alert.Title>
                  <Alert.Description>{detail}</Alert.Description>
                </Alert.Content>
                <Button
                  size="sm"
                  isDisabled={engineBlocked || firewallBusy}
                  onPress={allowFirewallAndRetry}
                  variant="secondary">
                  {firewallBusy ? text("正在处理…", "Working…") : text("允许并重测", "Allow and retest")}
                </Button>
              </Alert>
            ) : (result.state === "inconclusive" || result.nat_type === "unknown") && <Notice intent="warning" copyable>{detail}</Notice>}
            {(result.attempts?.length ?? 0) > 0 && result.state === "inconclusive" && (
              <div className="nat-attempts">
                <strong>{text("服务器尝试记录", "Server attempt history")}</strong>
                {result.attempts?.map((attempt) => (
                  <div key={`${attempt.server}-${attempt.duration_ms}`}>
                    <span><strong>{attempt.server}</strong><small>{attempt.resolved || text("未解析", "Unresolved")}</small></span>
                    <Chip color={attempt.code === "unsupported" ? "warning" : "danger"} variant="soft" size="sm">{attemptLabel(attempt.code)}</Chip>
                    <small>{(attempt.duration_ms / 1000).toFixed(2)} s</small>
                  </div>
                ))}
              </div>
            )}
          </Panel>
        )}

        <Panel as="aside" className="nat-method-card">
          <div><strong>{text("如何理解结果", "How to read the result")}</strong><span>{text("基于 RFC 5780 的 UDP 映射与过滤行为快照", "A snapshot of UDP mapping and filtering behavior based on RFC 5780")}</span></div>
          <ul>
            <li><i className="nat-dot nat-dot-good" /><span><strong>{text("全锥型", "Full cone")}</strong>{text("端点无关映射与过滤", "Endpoint-independent mapping and filtering")}</span></li>
            <li><i className="nat-dot nat-dot-info" /><span><strong>{text("受限 / 端口受限", "Restricted / port-restricted")}</strong>{text("映射稳定，入站条件更严格", "Stable mapping with stricter inbound conditions")}</span></li>
            <li><i className="nat-dot nat-dot-warn" /><span><strong>{text("对称型", "Symmetric")}</strong>{text("映射随目标变化，穿透更困难", "Mapping changes by destination; traversal is harder")}</span></li>
          </ul>
          <p>{text("检测仅描述当前网卡、当前网络下的 UDP 行为，不代表防火墙整体安全等级，也不会影响现有代理分流。", "This describes current UDP behavior for the selected adapter and network. It is not a firewall security grade and does not affect proxy routing.")}</p>
        </Panel>
      </div>
    </section>
  );
}

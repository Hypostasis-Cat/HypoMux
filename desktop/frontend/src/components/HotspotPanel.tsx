import { Panel } from "./ui/Surfaces";
import { usePageActiveRef } from "./shell/PageActivity";
import { Button, Chip, Description, Disclosure, FieldError, Input, InputGroup, Label, Spinner, TextField, ToggleButton } from "@heroui/react";
import { Toggle } from "./ui/Toggle";
import { Choice } from "./ui/Choice";
import { BookOpen, Copy, Eye, EyeOff, QrCode, RefreshCw, Save, Settings2, Shuffle, Smartphone, Stethoscope, Wifi } from "lucide-react";
import { IconAction, IconToggle } from "./ui/IconAction";
import { Notice } from "./ui/Notice";
import { NoticeTransition } from "./ui/NoticeTransition";
import { SettingRow, SettingSwitch } from "./ui/SettingRow";
import { useEffect, useLayoutEffect, useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { ServiceMessage } from "./ui/ServiceMessage";
import { motionTiming, useMotionMode } from "../theme/motion";
import { appServices, type HotspotAdapter, type HotspotConfig, type HotspotStatus } from "../platform/services";
import { hotspotDraft } from "./hotspotDraft";
import { QRCodeSVG } from "qrcode.react";
import { createHotspotPassword, hotspotQRPayload } from "./hotspotAccess";
import { isHotspotStartCancelable, isHotspotStartCanceled, runHotspotOperation, useHotspotOperation } from "./hotspotOperation";

// Keep inputs mounted and animate only changed content, never the card shell.
function useContentTransition(state: string) {
  const motion = useMotionMode();
  const ref = useRef<HTMLDivElement>(null);
  const previous = useRef(state);
  useLayoutEffect(() => {
    if (previous.current === state) return;
    previous.current = state;
    if (motion !== "standard" || !ref.current?.animate) return;
    const animation = ref.current.animate(
      [{ opacity: 0.45, transform: "translateY(4px)" }, { opacity: 1, transform: "translateY(0)" }],
      { duration: motionTiming.content, easing: "cubic-bezier(.22,.8,.22,1)" },
    );
    return () => animation.cancel();
  }, [state, motion]);
  return ref;
}

export function HotspotPanel() {
  const pageActive = usePageActiveRef();
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [config, updateConfig] = useState<HotspotConfig>(() => hotspotDraft.current ?? { ssid: "HypoMux", password: "", band: "auto" });
  const [loadingConfig, setLoadingConfig] = useState(!hotspotDraft.current);
  const [adapters, setAdapters] = useState<HotspotAdapter[]>([]);
  const [loadingAdapters, setLoadingAdapters] = useState(true);
  const [adapterError, setAdapterError] = useState("");
  const [adapterRevision, setAdapterRevision] = useState(0);
  useEffect(() => {
    let cancelled = false;
    setLoadingAdapters(true);
    void appServices.engine.hotspotAdapters().then(value => {
      if (!cancelled) { setAdapters(value ?? []); setAdapterError(""); }
    }).catch(reason => { if (!cancelled) setAdapterError(String(reason)); })
      .finally(() => { if (!cancelled) setLoadingAdapters(false); });
    return () => { cancelled = true; };
  }, [adapterRevision]);
  const setConfig = (update: (value: HotspotConfig) => HotspotConfig) => {
    const next = update(hotspotDraft.current ?? config);
    hotspotDraft.current = next;
    updateConfig(next);
  };
  const [status, setStatus] = useState<HotspotStatus>();
  const [sessionConfig, setSessionConfig] = useState<{ id: string; config: HotspotConfig }>();
  const [credentialsError, setCredentialsError] = useState("");
  const [credentialsRevision, setCredentialsRevision] = useState(0);
  useEffect(() => {
    let cancelled = false;
    setSessionConfig(undefined); setCredentialsError("");
    const id = status?.session_id;
    if (status?.state === "running" && id) {
      void appServices.engine.hotspotSessionConfig(id).then(config => {
        if (!cancelled) setSessionConfig({ id, config });
      }).catch(reason => { if (!cancelled) setCredentialsError(String(reason)); });
    }
    return () => { cancelled = true; };
  }, [status?.session_id, status?.state, credentialsRevision]);
  const [localPending, setPending] = useState(false);
  const sharedOperation = useHotspotOperation();
  const pending = localPending || !!sharedOperation;
  const [showQR, setShowQR] = useState(false);
  const [error, setError] = useState("");
  const [pollError, setPollError] = useState("");
  const changingHotspot = pending && (sharedOperation === "start" || sharedOperation === "stop");
  useEffect(() => { if (status?.state !== "running" || pollError || changingHotspot) setShowQR(false); }, [status?.state, pollError, changingHotspot]);
  const [notice, setNotice] = useState("");
  const [action, setAction] = useState<"start" | "stop" | "save">();
  const [showPassword, setShowPassword] = useState(false);
  const busy = useRef(false);
  const inflight = useRef(0);
  const revision = useRef(0);
  const mounted = useRef(false);
  useEffect(() => {
    mounted.current = true;
    let cancelled = false;
    if (!hotspotDraft.current) {
      void appServices.engine.hotspotPreferences().then(saved => {
        if (!cancelled && !hotspotDraft.current) {
          const initial = saved.password ? saved : { ...saved, password: createHotspotPassword() };
          hotspotDraft.current = initial;
          updateConfig(initial);
        }
      }).catch(reason => {
        if (!cancelled) setError(String(reason));
      }).finally(() => { if (!cancelled) setLoadingConfig(false); });
    }
    let timer: ReturnType<typeof setTimeout>;
    const refresh = async () => {
      if (!busy.current && pageActive.current && !document.hidden) {
        const requestRevision = revision.current;
        try {
          const next = await appServices.engine.hotspotStatus();
          if (!cancelled && !busy.current && requestRevision === revision.current) { setStatus(next); setPollError(""); }
        } catch (reason) {
          if (!cancelled && !busy.current && requestRevision === revision.current) {
            const detail = String(reason);
            setPollError(detail === "Error" ? text("无法连接热点服务，请在桌面客户端中重试。", "Cannot connect to the hotspot service. Retry in the desktop app.") : detail);
          }
        }
      }
      if (!cancelled) timer = setTimeout(refresh, 3000);
    };
    void refresh();
    return () => { cancelled = true; mounted.current = false; clearTimeout(timer); };
  }, []);
  const active = status?.state === "running" || status?.state === "starting" || status?.state === "stopping";
  const cleanupFailed = status?.state === "failed" && !status.cleanup_complete;
  const operationError = error || pollError || (status?.state === "failed" && status.message);
  const windowsMessage = !error && !pollError && status?.stop_reason === "windows_off" && status.message;
  const liveConfig = sessionConfig?.id === status?.session_id ? sessionConfig?.config : undefined;
  const displayedConfig = active ? liveConfig : config;
  const adapterID = active ? liveConfig?.adapter_id ?? status?.hotspot_adapter_id ?? "" : config.adapter_id ?? "";
  const selectedAdapter = adapters.find(value => value.id.replace(/[{}]/g, "").toLowerCase() === adapterID.replace(/[{}]/g, "").toLowerCase());
  const adapterLabel = adapterID ? selectedAdapter?.name || (active && status?.hotspot_adapter) || text("已保存的网卡不可用", "Saved adapter unavailable") : text("Windows 自动选择", "Windows automatic selection");
  const canShowQR = status?.state === "running" && !pollError && !changingHotspot && !!liveConfig?.password && liveConfig.ssid === status.ssid;
  const qrVisible = showQR && canShowQR;
  const settingsRef = useContentTransition(loadingConfig ? "loading" : active ? "active" : "editable");
  const connectionState = qrVisible ? "qr" : pollError ? "unavailable" : !status ? "loading" : `${status.state}-${status.ready}-${!!status.devices_available}-${!!status.devices?.length}`;
  const connectionRef = useContentTransition(connectionState);
  const compatible = !!(active ? status?.compatibility_mode : config.compatibility_mode);
  const band = compatible ? "2.4" : (active ? status?.band : config.band) ?? "auto";
  const compatibilityLabel = text("旧设备兼容模式", "Legacy device compatibility");
  const validName = config.ssid.trim().length > 0 && new TextEncoder().encode(config.ssid).length <= 32 && !/[\0\r\n]/.test(config.ssid);
  const validPassword = /^[\x20-\x7e]{8,63}$/.test(config.password);
  const save = async () => {
    if (busy.current) return;
    busy.current = true; revision.current++; setPending(true); setAction("save"); setError(""); setNotice("");
    try {
      if (!displayedConfig) return;
      await runHotspotOperation("save", () => appServices.engine.saveHotspotPreferences(displayedConfig));
      if (mounted.current) setNotice(text("设置已加密保存，下次打开软件自动恢复。", "Settings saved encrypted and restored next time you open the app."));
    } catch (reason) { if (mounted.current) setError(String(reason)); }
    finally { busy.current = false; if (mounted.current) { setPending(false); setAction(undefined); } }
  };
  const copy = async (value: string) => {
    try {
      await navigator.clipboard.writeText(value);
      if (mounted.current) setNotice(text("已复制", "Copied"));
    } catch { if (mounted.current) setError(text("复制失败，请手动选择并复制。", "Copy failed. Select and copy the text manually.")); }
  };
  const generatePassword = () => {
    setConfig(value => ({ ...value, password: createHotspotPassword() }));
    setNotice(text("新密码尚未保存。保存设置或开启热点后生效。", "New password is not saved yet. Save settings or enable the hotspot to apply it."));
  };
  const change = async (start: boolean) => {
    // Turning the switch off while starting cancels that start in the backend.
    const cancelStart = !start && isHotspotStartCancelable();
    if (busy.current && !cancelStart) return;
    revision.current++;
    setShowQR(false);
    inflight.current++;
    busy.current = true; setPending(true); setAction(start ? "start" : "stop"); setError(""); setNotice("");
    try {
      const next = await runHotspotOperation(start ? "start" : "stop", () => start ? appServices.engine.startHotspot(config) : appServices.engine.stopHotspot());
      if (mounted.current) { setStatus(next); setPollError(""); }
    } catch (reason) {
      if (isHotspotStartCanceled(reason)) { if (mounted.current) setNotice(text("已取消开启热点。", "Hotspot start canceled.")); return; }
      if (mounted.current) setError(String(reason));
      try {
        const next = await appServices.engine.hotspotStatus();
        if (mounted.current) setStatus(next);
      } catch { /* Preserve the action error; the next poll retries status. */ }
    } finally {
      // A canceled start can finish first; the cancelling stop still owns the UI.
      if (--inflight.current === 0) { busy.current = false; if (mounted.current) { setPending(false); setAction(undefined); } }
    }
  };
  const stateText = pending ? ((action ?? sharedOperation) === "start" ? text("正在开启热点…", "Starting hotspot…") : (action ?? sharedOperation) === "stop" ? text("正在关闭热点…", "Stopping hotspot…") : text("正在保存设置…", "Saving settings…"))
    : pollError ? text("状态暂不可用", "Status unavailable")
    : !status ? text("正在读取状态", "Checking status")
    : status.state === "running" ? (status.sharing_verified ? text("热点已开启", "Hotspot is on") : text("热点已开启 · 出口待验证", "Hotspot is on · egress unverified"))
    : status.state === "stopping" ? text("正在关闭热点…", "Stopping hotspot…")
    : status.state === "starting" ? text("正在启动", "Starting")
    : status.state === "failed" ? text("热点需要检查", "Hotspot needs attention")
    : status.stop_reason === "windows_off" ? text("热点已被 Windows 关闭", "Windows turned off the hotspot")
    : text("热点已关闭", "Hotspot is off");
  return <section className="hotspot-panel" aria-label={text("聚合热点设置", "Aggregation hotspot settings")}>
    <Panel className="tool-control hotspot-control">
      <span className="tool-icon" aria-hidden="true"><Wifi size={22} /></span>
      <div className="tool-card-copy">
        <div className="tool-title">
          <h2>{text("共享聚合网络", "Share your connection")}</h2>
          <span className="hotspot-summary" role="status">
            <Chip color={status?.state === "running" && status.sharing_verified && !pollError ? "success" : "default"}
              variant="soft" size="sm">{stateText}</Chip>
            {pending && <Spinner size="sm" />}
          </span>
        </div>
        <p>{text("通过 Wi-Fi 分享 TUN 聚合网络，手机和平板无需安装客户端或设置代理。", "Share your TUN connection over Wi-Fi. Phones and tablets need no extra apps or proxy settings.")}</p>
      </div>
      <Toggle
        label={text("聚合热点", "Aggregation hotspot")}
        checked={!!active || sharedOperation === "start"}
        disabled={(pending && sharedOperation !== "start") || status?.state === "stopping" || !status || (!active && (loadingConfig || !!pollError || !status.ready || !validName || !validPassword))}
        onChange={checked => void change(checked)} />
    </Panel>
    <div className="hotspot-layout">
      <Panel className="hotspot-settings tool-surface">
        <header className="hotspot-section-heading">
          <h2><Settings2 size={17} aria-hidden="true" />{text("网络设置", "Network settings")}</h2>
          <span>{active ? text("使用中", "In use") : text("开启前可编辑", "Edit before sharing")}</span>
        </header>
        <div className="hotspot-settings-content" ref={settingsRef}>
          <div className="hotspot-fields">
            <TextField value={active ? status?.ssid ?? "" : config.ssid} isDisabled={loadingConfig || pending || active}
              isInvalid={!active && !validName} onChange={ssid => setConfig(value => ({ ...value, ssid }))}>
              <Label>{text("热点名称", "Network name")}</Label>
              <Input />
              <Description>{text("手机 Wi-Fi 列表中显示的名称", "Shown in your Wi-Fi list")}</Description>
              <FieldError>{text("请输入 1–32 个 UTF-8 字节，不能包含换行。", "Enter 1–32 UTF-8 bytes without line breaks.")}</FieldError>
            </TextField>
            <Choice className="hotspot-band-dropdown" value={band} disabled={loadingConfig || pending || active || compatible}
              label={text("Wi-Fi 频段", "Wi-Fi band")} caption={text("Wi-Fi 频段", "Wi-Fi band")}
              hint={text("自动优先使用 5 GHz，受限时回退", "Auto prefers 5 GHz")}
              items={[{ id: "auto", label: text("自动", "Automatic") }, { id: "5", label: "5 GHz" }, { id: "2.4", label: "2.4 GHz" }]}
              onChange={band => {
                if (band === "auto" || band === "5" || band === "2.4") setConfig(value => ({ ...value, band }));
              }} />
            <TextField className="hotspot-wide-field" type={showPassword ? "text" : "password"}
              value={displayedConfig?.password ?? ""} isDisabled={loadingConfig || pending || active}
              onChange={password => setConfig(value => ({ ...value, password }))}>
              <Label>{text("热点密码", "Network password")}</Label>
              <InputGroup>
                <InputGroup.Input autoComplete="new-password" />
                <InputGroup.Suffix>
                  <IconToggle label={showPassword ? text("隐藏密码", "Hide password") : text("显示密码", "Show password")}
                    isSelected={showPassword} onChange={setShowPassword}>
                    {showPassword ? <EyeOff size={16} /> : <Eye size={16} />}
                  </IconToggle>
                  <IconAction label={text("生成密码", "Generate password")} isDisabled={loadingConfig || pending || active}
                    onPress={generatePassword}><Shuffle size={16} /></IconAction>
                  <IconAction label={text("复制密码", "Copy password")} isDisabled={loadingConfig || !!pollError || !displayedConfig?.password}
                    onPress={() => { if (displayedConfig) void copy(displayedConfig.password); }}><Copy size={16} /></IconAction>
                </InputGroup.Suffix>
              </InputGroup>
              <Description>{text("8–63 位英文、数字或符号", "8–63 printable ASCII characters")}</Description>
            </TextField>
            <div className="hotspot-wide-field hotspot-adapter">
              <Choice className="hotspot-band-dropdown" value={(selectedAdapter?.id ?? adapterID) || "auto"}
                label={text("热点发射网卡", "Hotspot adapter")} caption={text("热点发射网卡", "Hotspot adapter")}
                disabled={loadingConfig || loadingAdapters || pending || active}
                hint={selectedAdapter?.upstream
                  ? text("此网卡也用于上游聚合，收发会共享无线资源。有空闲无线网卡时可将它专用于热点。", "This adapter also provides an aggregation uplink and shares radio resources. Choose a spare Wi-Fi adapter for a dedicated hotspot.")
                  : text("有多张无线网卡时，可单独分配一张用于热点。", "Use a spare adapter to reduce Wi-Fi contention.")}
                items={[
                  { id: "auto", label: text("Windows 自动选择", "Windows automatic selection") },
                  ...(adapterID && !selectedAdapter ? [{ id: adapterID, label: adapterLabel }] : []),
                  ...adapters.map(adapter => ({ id: adapter.id, label: adapter.name,
                    disabled: adapter.status === "Disabled" || adapter.status === "Not Present",
                    description: adapter.upstream ? text("上游聚合", "Aggregation uplink") : undefined })),
                ]}
                onChange={id => setConfig(({ adapter_id: _previous, ...rest }) => id === "auto" ? rest : { ...rest, adapter_id: id })} />
              <IconAction label={loadingAdapters ? text("读取网卡中…", "Loading adapters…") : text("刷新网卡", "Refresh adapters")}
                isDisabled={loadingAdapters || pending || active} onPress={() => setAdapterRevision(value => value + 1)}>
                {loadingAdapters ? <Spinner size="sm" /> : <RefreshCw size={15} aria-hidden="true" />}
              </IconAction>
              <Notice visible={!!adapterError} intent="warning">{text("无法读取网卡列表，仍可使用 Windows 自动选择。", "Adapter list unavailable. Windows automatic selection remains available.")}</Notice>
            </div>
            <div className="hotspot-compatibility">
              <SettingRow title={compatibilityLabel}
                description={active && compatible && status?.configured_auth === "system"
                  ? text("已设为 2.4 GHz。当前 Windows 不支持指定认证方式，由系统选择。", "Set to 2.4 GHz. This version of Windows chooses the security type.")
                  : active && compatible && status?.configured_auth === "wpa2"
                    ? text("已设为 2.4 GHz 和 WPA2。", "Configured for 2.4 GHz and WPA2.")
                    : text("固定为 2.4 GHz，支持时使用 WPA2。兼容旧设备，可能降速。", "For older devices. Uses 2.4 GHz and WPA2 where supported. Speeds may be lower.")}>
                <SettingSwitch checked={compatible} disabled={loadingConfig || pending || active}
                  onChange={compatibility_mode => setConfig(value => ({ ...value, compatibility_mode }))} />
              </SettingRow>
            </div>
          </div>
          <div className="hotspot-actions">
            <p className="hotspot-save-hint">{active
              ? text("运行中仍可保存设置，编辑前请先关闭热点。", "You can still save. Turn off the hotspot to edit its settings.")
              : text("开启热点时也会自动加密保存设置。", "Settings are also saved encrypted when sharing starts.")}</p>
            <Button
              isDisabled={loadingConfig || pending || status?.state === "starting" || status?.state === "stopping" || (active ? !liveConfig : !validName || !validPassword)}
              onPress={() => void save()} size="sm">
              <Save size={15} aria-hidden="true" />{text("保存设置", "Save settings")}
            </Button>
          </div>
          <Notice visible={active && !!credentialsError} intent="error" className="tool-retry">
            <p>{text("无法读取当前热点的连接信息。", "Cannot read this hotspot's connection details.")}</p>
            <Button size="sm" variant="secondary" isDisabled={pending || status?.state !== "running"}
              onPress={() => setCredentialsRevision(value => value + 1)}>{text("重试", "Retry")}</Button>
          </Notice>
        </div>
        <NoticeTransition>
          {(notice || cleanupFailed || operationError || windowsMessage) && (
            <div className="hotspot-feedback" tabIndex={0} aria-label={text("操作与状态提示", "Operation and status messages")}>
              <NoticeTransition>
                {notice && <Notice intent="success">{notice}</Notice>}
                {(cleanupFailed || operationError) && <Notice intent="error">
                  {cleanupFailed && <p>{status.hotspot_off_confirmed === true
                    ? text("热点已关闭，但原配置未完全恢复。请在 Windows 移动热点设置中检查名称、密码、频段和安全类型。", "The hotspot is off, but its original settings were not fully restored. Check the name, password, band and security type in Windows Mobile hotspot settings.")
                    : text("尚未确认热点已关闭。请在 Windows 设置中检查并关闭移动热点，然后重新开启聚合热点。", "Hotspot shutdown is unconfirmed. Check and turn off Mobile hotspot in Windows Settings before starting again.")}</p>}
                  {operationError && <p><ServiceMessage message={operationError} fallback="Check Mobile hotspot in Windows Settings and try again." /></p>}
                </Notice>}
                {windowsMessage && <Notice><ServiceMessage message={windowsMessage} fallback="Windows turned off the hotspot." /></Notice>}
              </NoticeTransition>
            </div>
          )}
        </NoticeTransition>
      </Panel>
      <Panel as="aside" className="hotspot-connect tool-surface" aria-label={text("手机连接", "Phone connection")}>
        <header className="hotspot-section-heading"><h2><Smartphone size={17} aria-hidden="true" />{text("连接设备", "Connect your devices")}</h2></header>
        <div className="hotspot-connect-body" ref={connectionRef} id="hotspot-connection-content">
          {qrVisible ? <div className="hotspot-qr-content" key="qr">
            <strong>{status?.ssid}</strong>
            <QRCodeSVG value={hotspotQRPayload(liveConfig!)} size={224} level="M" marginSize={4} title={text("Wi-Fi 连接二维码", "Wi-Fi connection QR code")} />
            <p>{text("用手机相机或 WLAN 扫一扫连接。二维码包含热点密码，请只向需要连接的人展示。", "Scan with your phone camera or Wi-Fi scanner. This code contains the network password; show it only to people you want to connect.")}</p>
          </div> : <div className="hotspot-device-view" key="devices">
          <div className="hotspot-connect-intro">
            <span className="hotspot-phone-icon" aria-hidden="true"><Wifi size={23} /></span>
            <div>
              <span>{text("Wi-Fi 名称", "Wi-Fi name")}</span>
              <strong>{active ? (pollError ? "—" : status.ssid || "—") : config.ssid || "—"}</strong>
            </div>
          </div>
          {!active && <ol className="tool-steps hotspot-connect-steps">
            <li><div><strong>{text("启动 TUN 聚合", "Start TUN aggregation")}</strong><p>{text("在「网络聚合」中选择 TUN 模式并启动。", "Choose TUN on Aggregate and start it.")}</p></div></li>
            <li><div><strong>{text("开启聚合热点", "Turn on the hotspot")}</strong><p>{text("确认热点名称与密码，打开本页顶部的开关。", "Check the name and password, then use the switch above.")}</p></div></li>
            <li><div><strong>{text("连接 Wi-Fi", "Connect to Wi-Fi")}</strong><p>{text("在设备上选择此网络并输入密码，或扫码连接。", "Select this network and enter the password, or scan the code.")}</p></div></li>
          </ol>}
          {active && !pollError && <div className="hotspot-devices">
            <div className="hotspot-section-heading"><strong>{text("已连接", "Connected devices")}</strong>{status?.state === "running" && <Chip aria-label={`${text("已连接设备", "Connected devices")}: ${status.clients}`} variant="soft" size="sm">{status.clients}</Chip>}</div>
            {!status?.devices_available ? <p>{text("Windows 暂未提供设备明细，不影响热点使用。", "Windows device details are unavailable. The hotspot can still be used.")}</p>
              : !status.devices?.length ? <p>{text("等待设备连接，请在手机 WLAN 设置中选择上面的热点名称。", "Waiting for devices. Select the network above in your phone’s Wi-Fi settings.")}</p>
              : <ul tabIndex={0} aria-label={text("已连接设备列表", "Connected device list")}>{status.devices.map((device, index) => <li key={`${device.mac}-${index}`}><span>{device.hosts?.join(" · ") || text("未命名设备", "Unnamed device")}</span><code>{device.mac}</code></li>)}</ul>}
          </div>}
          </div>}
          </div>
        <ToggleButton
          className="hotspot-qr-toggle"
          isDisabled={!canShowQR}
          isSelected={qrVisible}
          aria-controls="hotspot-connection-content"
          onChange={setShowQR}
          size="sm"><QrCode size={16} aria-hidden="true" />{qrVisible ? text("隐藏二维码", "Hide connection code") : text("扫码连接", "Scan to connect")}</ToggleButton>
      </Panel>
    </div>
    <Panel className="tool-details">
      <Disclosure className="hotspot-diagnostics">
        <Disclosure.Heading><Disclosure.Trigger><Stethoscope size={16} aria-hidden="true" />{text("共享诊断", "Sharing diagnostics")}<Disclosure.Indicator /></Disclosure.Trigger></Disclosure.Heading>
        <Disclosure.Content><Disclosure.Body>
        {active && status?.hotspot_adapter && <p>{text("指定的热点发射网卡", "Selected hotspot adapter")}: {status.hotspot_adapter}</p>}
        {active && status?.configured_band && <p>{text("热点频段配置", "Configured hotspot band")}: {status.configured_band === "auto" ? text("Windows 自动选择", "Windows automatic selection") : `${status.configured_band} GHz`}{status.band_fallback ? text("（5 GHz 受限，已回退）", " (5 GHz restricted; fallback applied)") : ""}</p>}
        {active && !!status?.transmit_link_mbps && <p>{text("热点网卡报告的发送链路速率", "Hotspot adapter reported transmit link rate")}: {status.transmit_link_mbps} Mbps. {text("这是驱动报告的链路值，不代表手机实测吞吐。", "This driver-reported link value is not measured phone throughput.")}</p>}
        <p>{text("热点已开启只表示 Wi-Fi 可接入；设备数量表示 Windows 已检测到连接。出口已校验表示共享接口匹配，但不是手机互联网测速结果。", "Hotspot on means Wi-Fi is available; the device count reflects Windows connections. Verified egress confirms the sharing interfaces, not a phone internet speed test.")}</p>
        {status?.state !== "failed" && status?.message && <p><ServiceMessage message={status.message} fallback="Check the latest hotspot status in Windows Settings." /></p>}
        {!status?.sharing_verified && <p>{text("Windows 未提供共享接口记录时，仍可正常使用热点。若手机能连接但无法上网，请先检查电脑聚合是否能上网，再复制诊断排查。", "When Windows omits sharing records, the hotspot can still work. If a phone connects without internet, check internet access through PC aggregation, then copy these diagnostics.")}</p>}
        {status?.updated_at && <p>{text("状态采样时间", "Status sampled at")}: {new Date(status.updated_at).toLocaleString()}</p>}
        <p>{status?.diagnostics || text("暂无共享诊断，开启热点后将在这里显示。", "Sharing diagnostics will appear here after starting the hotspot.")}</p>
        <Button
          isDisabled={!status?.diagnostics}
          onPress={() => status && void copy(JSON.stringify({ state: status.state, sampled_at: status.updated_at, requested_band: status.band, configured_band: status.configured_band, band_fallback: status.band_fallback, compatibility_mode: status.compatibility_mode, configured_auth: status.configured_auth, transmit_link_mbps: status.transmit_link_mbps, receive_link_mbps: status.receive_link_mbps, sharing_verified: status.sharing_verified, gateway: status.gateway_address, idle_timeout: status.idle_timeout, stop_reason: status.stop_reason, diagnostics: status.diagnostics }, null, 2))}
          variant="secondary"
          size="sm">{text("复制诊断", "Copy diagnostics")}</Button>
      </Disclosure.Body></Disclosure.Content>
      </Disclosure>
      <Disclosure className="hotspot-help">
        <Disclosure.Heading><Disclosure.Trigger><BookOpen size={16} aria-hidden="true" />{text("使用说明与共享规则", "Usage and sharing details")}<Disclosure.Indicator /></Disclosure.Trigger></Disclosure.Heading>
        <Disclosure.Content><Disclosure.Body><div>
        {active && status?.gateway_address && <p>{text("热点网关", "Hotspot gateway")}: {status.gateway_address}</p>}
        <p>{text("使用 Wi-Fi 6 或 Wi-Fi 7 网卡时，兼容模式只调整热点频段和认证方式。无线协议由 Windows 和驱动决定。如果旧设备仍无法连接，可尝试另一张热点发射网卡。", "On Wi-Fi 6 or Wi-Fi 7 adapters, compatibility mode adjusts the band and security type. Windows and the driver choose the Wi-Fi generation. If an older device still can’t connect, try another hotspot adapter.")}</p>
        <p>{text("手机连接上面的 Wi-Fi 即可，无需安装客户端或设置代理。停止聚合或退出 HypoMux 时，热点会自动关闭。", "Connect your phone to this Wi-Fi network. No client or proxy settings are needed. The hotspot closes when aggregation stops or HypoMux exits.")}</p>
        <p>{text("沿用当前聚合线路和分流规则，多连接可利用多条线路，单连接速度不保证叠加。首次使用请在手机上验证网页、视频和下载。", "Uses your current aggregation links and routing rules. Multiple connections can use multiple links; single-connection bonding is not guaranteed. Verify browsing, video and downloads on your phone on first use.")}</p>
        <p>{text("无线网卡同时接收上游 Wi-Fi 和发送热点时会共享无线资源。对比速度时，请在电脑和手机使用相同下载源及多连接方式，并避免同时测速。", "A Wi-Fi adapter shares radio resources between its upstream connection and hotspot. Compare PC and phone speeds using the same source and multiple connections, one test at a time.")}</p>
        {status?.sharing_verified && !pollError && <p>{text("共享出口已校验", "Shared egress verified")}: {status.shared_adapter}</p>}
      </div></Disclosure.Body></Disclosure.Content>
      </Disclosure>
    </Panel>
  </section>;
}

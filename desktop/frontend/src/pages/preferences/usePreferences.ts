import { useCallback, useEffect, useRef, useState } from "react";
import { usePageActive } from "../../components/shell/PageActivity";
import { useAppNotifications } from "../../components/notifications/AppNotifications";
import { appServices, type AdapterView, type CompleteAppSettings, type ConfigMigrationStatus } from "../../platform/services";
import { SettingsSaveQueue, type SaveOutcome } from "../../platform/settingsQueue";
import { adapterListKey } from "../../state/adapterRuntime";
import { isRemoteExit } from "../../state/multipath";
import { useGatewayExits } from "../../state/useGatewayExits";
import { publishProxyPreferences } from "../../state/systemProxyTakeover";
import { ADAPTER_VISIBILITY_EVENT } from "../../state/adapterVisibility";
import { useAppearance } from "../../theme/appearance.store";
import { translate, useI18n } from "../../i18n/i18n";
import { useSettingsCategory } from "../SettingsNavigation";
import { validDNSAddress, validDoHAddress, validDoTAddress } from "../dnsSettings";
import { proxyRoute } from "../routing/proxies";

export const emptySettings: CompleteAppSettings = {
  default_outbound: "aggregation",
  steam_cdn_enabled: false,
  mode: "tun",
  language: "zh",
  update_channel: "stable",
  socks_port: 10800,
  http_port: 10801,
  system_proxy_takeover: true,
  weighted: false,
  strict_route: true,
  tun_stack: "system",
  force_tun_connectivity_bypass: false,
  blocked_domain_bypass: false,
  blocked_domain_expiry: true,
  close_to_tray: true,
  hide_virtual_adapters: true,
  autostart: false,
  auto_start_engine: false,
  auto_connect_wifi: false,
  dns_server: "223.5.5.5",
  dns_policy: "auto",
  dns_egress_mode: "auto",
  dns_adapter_id: "",
  selected_adapter_ids: [],
  adapter_weights: {},
};

export function usePreferences({
  adapterRuntime,
  onOpenBlockedDomains,
}: {
  adapterRuntime?: readonly AdapterView[];
  onOpenBlockedDomains: () => void;
}) {
  const { locale, setLocale, t } = useI18n();
  const [settings, setSettings] = useState<CompleteAppSettings>(() => ({ ...emptySettings, language: locale }));
  // Manual network edits must never leak into auto-saved preference updates.
  const pageActive = usePageActive();
  const settingsRevision = useRef(0);
  const [networkDraft, setNetworkDraft] = useState<Partial<Pick<CompleteAppSettings,
    "dns_server" | "dns_servers" | "doh_servers" | "dot_servers" | "dns_policy" |
    "dns_sequential" | "dns_custom_first" | "dns_egress_mode" | "dns_adapter_id"
  >> & { socks_port?: string; http_port?: string }>({});
  const [networkValidationAttempted, setNetworkValidationAttempted] = useState(false);
  // Older settings omit empty lists. Compare with the values shown in the
  // editor, so adding and removing a row restores a clean draft.
  const savedNetwork = {
    ...settings,
    dns_servers: settings.dns_servers ?? [settings.dns_server],
    doh_servers: settings.doh_servers ?? [],
    dot_servers: settings.dot_servers ?? [],
    dns_sequential: settings.dns_sequential ?? false,
    dns_custom_first: settings.dns_custom_first ?? false,
    socks_port: String(settings.socks_port),
    http_port: String(settings.http_port),
  };
  const networkSettings = { ...savedNetwork, ...networkDraft };
  const { dns_servers: dnsServers, doh_servers: dohServers, dot_servers: dotServers } = networkSettings;
  const changedNetworkKeys = Object.keys(networkDraft).filter(key => {
    const field = key as keyof typeof networkDraft;
    // The legacy primary field and the ordered DNS list are one setting.
    if (field === "dns_server" && networkDraft.dns_servers) {
      return savedNetwork.dns_server !== networkSettings.dns_server || JSON.stringify(savedNetwork.dns_servers) !== JSON.stringify(dnsServers);
    }
    return JSON.stringify(savedNetwork[field]) !== JSON.stringify(networkSettings[field]);
  });
  const networkDirty = changedNetworkKeys.length > 0;
  useEffect(() => {
    if (!networkDirty) return;
    const warn = (event: BeforeUnloadEvent) => { event.preventDefault(); event.returnValue = ""; };
    window.addEventListener("beforeunload", warn);
    return () => window.removeEventListener("beforeunload", warn);
  }, [networkDirty]);
  const [adapters, setAdapters] = useState<AdapterView[]>([]);
  const [pendingRemoval, setPendingRemoval] = useState<{ id: string; error?: string }>();
  const [configPath, setConfigPath] = useState("");
  const [loading, setLoading] = useState(true);
  const [loadFailed, setLoadFailed] = useState(false);
  const [loadRevision, setLoadRevision] = useState(0);
  const [saving, setSaving] = useState(false);
  // Local progress and success messages must follow the current language.
  // Only raw service diagnostics need the original-message fallback.
  const [wfpResult, setWfpStatus] = useState<string | [string, string]>("");
  const [migration, setMigration] = useState<ConfigMigrationStatus | null>(null);
  const [migrationDialog, setMigrationDialog] = useState<"migrate" | "rollback" | null>(null);
  const [migrationDialogOpen, setMigrationOpen] = useState(false);
  const [migrationError, setMigrationError] = useState("");
  const setMigrationDialogOpen = (open: boolean) => {
    setMigrationError("");
    setMigrationOpen(open);
  };
  const [proxyChainOpen, setProxyChainOpen] = useState(false);
  const [category, selectCategory] = useSettingsCategory();
  const { settings: appearance, resolvedMode, materialFallback, fixedBlur, update: updateAppearance, persistenceError: appearancePersistenceError,
    persistenceState, retryPersistence } = useAppearance();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const wfpStatus = typeof wfpResult === "string" ? wfpResult : text(...wfpResult);
  const unavailableLinks = (settings.allowed_adapter_ids ?? []).filter(id => !adapters.some(a => a.id === id));
  // A reconnected adapter is no longer an offline exit. Do not carry consent
  // across reconnects, or reopen a dialog after leaving the page.
  const removalAvailable = pendingRemoval && unavailableLinks.includes(pendingRemoval.id);
  useEffect(() => {
    if (!saving && (!removalAvailable || !pageActive || category !== "advanced")) setPendingRemoval(undefined);
  }, [removalAvailable, pageActive, category, saving]);
  const { base: defaultOutbound, proxy: defaultProxy } = proxyRoute(settings.default_outbound || "aggregation");
  const { catalog, refresh: refreshGatewayExits } = useGatewayExits(pageActive && category === "advanced");
  const exits = adapters.filter(adapter => (adapter.selected || adapter.allowed) && adapter.operational);
  const defaultOutboundOptions = [
    { value: "aggregation", label: text("多网卡聚合（默认）", "Multi-adapter aggregation (default)") },
    { value: "direct", label: defaultProxy ? text("系统默认网卡", "System interface") : text("直连", "Direct") },
    { value: "reject", label: text("拒绝连接", "Reject connections") },
    ...exits.map(adapter => ({
      value: `nic_${adapter.id}`, label: text(`指定网卡 · ${adapter.name}`, `Adapter · ${adapter.name}`),
    })),
  ];
  if (exits.some(a => a.kind === "ethernet")) defaultOutboundOptions.push({ value: "nic_ethernet", label: text("有线网卡组", "Ethernet group") });
  if (exits.some(a => a.kind === "wifi")) defaultOutboundOptions.push({ value: "nic_wifi", label: text("无线网卡组", "Wi-Fi group") });
  if (!settings.local_policy?.only_apps) {
    for (const { id, label, target } of catalog?.exits ?? []) {
      if (target === "dual") defaultOutboundOptions.push({ value: id, label: text("云端 · ", "Cloud · ") + (label || id) });
    }
  }
  const defaultOutboundUnavailable = !defaultOutboundOptions.some(option => option.value === defaultOutbound);
  if (defaultOutboundUnavailable && !isRemoteExit(defaultOutbound)) {
    const name = adapters.find(adapter => `nic_${adapter.id}` === defaultOutbound)?.name ?? defaultOutbound.slice(4);
    defaultOutboundOptions.push({ value: defaultOutbound, label: text(`不可用网卡 · ${name}`, `Unavailable adapter · ${name}`) });
  }
  const portValues = { socks_port: String(networkSettings.socks_port), http_port: String(networkSettings.http_port) };
  const portError = (value: string) => !/^\d+$/.test(value) || Number(value) < 1 || Number(value) > 65534
    ? text("请输入 1–65534 之间的整数端口。", "Enter an integer port between 1 and 65534.") : "";
  const portErrors = { socks_port: portError(portValues.socks_port), http_port: portError(portValues.http_port) };
  if (!portErrors.socks_port && !portErrors.http_port && Number(portValues.socks_port) === Number(portValues.http_port)) {
    portErrors.http_port = text("HTTP 与 SOCKS5 端口不能相同。", "HTTP and SOCKS5 ports must be different.");
  }
  const dnsErrors = dnsServers.map(value => validDNSAddress(value) ? "" : text("请输入有效的单播 IPv4 或 IPv6 地址。", "Enter a valid unicast IPv4 or IPv6 address."));
  const dohErrors = dohServers.map(value => validDoHAddress(value) ? "" : text("请输入完整 HTTPS 地址，如 https://dns.example.com/dns-query。", "Enter a full HTTPS URL, e.g. https://dns.example.com/dns-query."));
  const customDoHMissing = networkSettings.dns_policy === "custom" && dohServers.length === 0;
  const dotErrors = dotServers.map(value => validDoTAddress(value) ? "" : text("请输入 tls://域名[:端口]，如 tls://dns.alidns.com。", "Enter tls://hostname[:port], e.g. tls://dns.alidns.com."));
  const customDoTMissing = networkSettings.dns_policy === "dot" && dotServers.length === 0;
  const backgroundInput = useRef<HTMLInputElement>(null);
  const settingsPageRef = useRef<HTMLElement>(null);
  const adapterRuntimeRef = useRef(adapterRuntime);
  const adapterRuntimeKeyRef = useRef<string>(undefined);
  adapterRuntimeRef.current = adapterRuntime;

  // Serialize settings persistence and track per-field ownership: concurrent
  // saves would otherwise let an earlier response overwrite a newer optimistic
  // value, and a failed operation's recovery must not overwrite a later
  // operation's success. Operations return SaveOutcome; the queue releases
  // their ownership and merges authoritative values (see settingsQueue).
  const saveQueue = useRef(new SettingsSaveQueue<CompleteAppSettings>()).current;

  useEffect(() => {
    // Use the same defaults on save and recovery as on the initial read.
    // A partial response must not change an unrelated switch to uncontrolled.
    saveQueue.attach(updater => setSettings(current => ({ ...emptySettings, ...updater(current) })));
  }, [saveQueue]);

  useEffect(() => {
    if (loading || loadFailed) return;
    window.dispatchEvent(new CustomEvent(ADAPTER_VISIBILITY_EVENT, {
      detail: settings.hide_virtual_adapters ?? true,
    }));
  }, [loading, loadFailed, settings.hide_virtual_adapters]);

  const enqueueSave = <T,>(operation: () => Promise<SaveOutcome<T, CompleteAppSettings>>, fields: string[] | null): Promise<T> =>
    (settingsRevision.current++, saveQueue.enqueue(operation, fields)).catch((error) => {
      // Errors are already surfaced by the operation or its dialog; the
      // queue's rejection is only a control-flow signal. Swallow it here so
      // callers (React event handlers) never see an unhandled rejection.
      console.error("settings save failed:", error);
      return undefined as T;
    });

  const { notify: pushNotification } = useAppNotifications();

  const notify = useCallback((title: string, body: string, intent: "success" | "error" | "info" | "warning" = "success") => {
    pushNotification({ title, message: body, intent, dedupeKey: `settings:${intent}:${title}` });
  }, [pushNotification]);

  useEffect(() => {
    if (appearancePersistenceError) {
      notify(text("外观配置读写失败", "Could not load or save appearance"), appearancePersistenceError, "error");
    }
  }, [appearancePersistenceError, notify, locale]);

  useEffect(() => {
    if (adapterRuntime === undefined) return;
    const nextKey = adapterListKey(adapterRuntime);
    if (adapterRuntimeKeyRef.current === nextKey) return;
    adapterRuntimeKeyRef.current = nextKey;
    setAdapters([...adapterRuntime]);
  }, [adapterRuntime]);

  useEffect(() => {
    if (!pageActive) return;
    const revision = settingsRevision.current;
    let cancelled = false;
    setLoading(true);
    setLoadFailed(false);
    Promise.all([
      appServices.settings.get(),
      appServices.settings.configPath(),
      appServices.settings.migrationStatus(),
      adapterRuntimeRef.current !== undefined
        ? Promise.resolve([...adapterRuntimeRef.current])
        : appServices.adapters.list().catch(() => []),
    ])
      .then(([loaded, path, migrationStatus, loadedAdapters]) => {
        if (cancelled) return;
        if (revision === settingsRevision.current) {
          publishProxyPreferences(loaded);
          setSettings(current => saveQueue.mergeAuthoritative({ ...emptySettings, ...loaded }, current));
        }
        setConfigPath(path);
        setMigration(migrationStatus);
        setAdapters(adapterRuntimeRef.current !== undefined ? [...adapterRuntimeRef.current] : loadedAdapters ?? []);
      })
      .catch((error) => {
        if (cancelled) return;
        setLoadFailed(true);
        notify(text("设置读取失败", "Failed to load settings"), String(error), "error");
      })
      .finally(() => { if (!cancelled) setLoading(false); });
    return () => { cancelled = true; };
  }, [loadRevision, pageActive, saveQueue]);

  useEffect(() => {
    const changed = () => setLoadRevision(value => value + 1);
    window.addEventListener("hypomux:config-changed", changed);
    return () => window.removeEventListener("hypomux:config-changed", changed);
  }, []);

  const save = (next: CompleteAppSettings, success: string | undefined, fields: string[]): Promise<boolean> => {
    setSettings(next);
    return enqueueSave(async () => {
      setSaving(true);
      try {
        const persisted = await appServices.settings.update(next, fields);
        publishProxyPreferences(persisted);
        setLocale(persisted.language);
        if (fields.includes("language")) {
          notify(translate(persisted.language, "infobar_success"), translate(persisted.language, "settings_lang_saved"));
        } else {
          notify(t("infobar_success"), success ?? text("设置已保存", "Settings saved"));
        }
        return { ok: true as const, value: true, authoritative: persisted };
      } catch (error) {
        const restored = await appServices.settings.get().catch(() => settings);
        setLocale(restored.language);
        notify(text("保存失败", "Save failed"), String(error), "error");
        return {
          ok: false as const,
          error: error instanceof Error ? error : new Error(String(error)),
          restore: restored,
        };
      } finally {
        setSaving(false);
      }
    }, fields).then(Boolean);
  };

  const patchAndSave = (patch: Partial<CompleteAppSettings>, success?: string) =>
    save({ ...settings, ...patch }, success, Object.keys(patch));

  const saveNetwork = async () => {
    setNetworkValidationAttempted(true);
    if (Object.values(portErrors).some(Boolean) || dnsErrors.some(Boolean) || dohErrors.some(Boolean) || dotErrors.some(Boolean) || customDoHMissing || customDoTMissing) {
      requestAnimationFrame(() => {
        const root = settingsPageRef.current;
        const invalid = root?.querySelector<HTMLInputElement>('[aria-invalid="true"] input, input[aria-invalid="true"]')
          ?? root?.querySelector<HTMLButtonElement>(`${customDoTMissing ? ".settings-custom-dot" : ".settings-custom-doh"} .settings-address-add`);
        invalid?.focus();
        const errorEntry = invalid?.closest('.settings-address-entry, .settings-port-field')
          ?? root?.querySelector(`${customDoTMissing ? ".settings-custom-dot" : ".settings-custom-doh"} .settings-resolver-note`);
        errorEntry?.scrollIntoView?.({ block: "nearest", inline: "nearest", behavior: "instant" });
      });
      return;
    }
    const submittedDraft = networkDraft;
    const { socks_port, http_port, ...resolverDraft } = submittedDraft;
    const submitted = {
      ...(socks_port !== undefined ? { socks_port: Number(socks_port) } : {}),
      ...(http_port !== undefined ? { http_port: Number(http_port) } : {}),
      ...resolverDraft,
    };
    if (await save({ ...settings, ...submitted }, text("端口与 DNS 设置已保存，重启聚合后生效", "Proxy ports and DNS settings saved; restart aggregation to apply"), changedNetworkKeys)) {
      setNetworkDraft(current => Object.fromEntries(Object.entries(current).filter(([key, value]) => value !== submittedDraft[key as keyof typeof submittedDraft])));
      setNetworkValidationAttempted(false);
    }
  };

  const setAutostart = (enabled: boolean): Promise<void> => {
    // Optimistically mirror the backend semantics: disabling autostart also
    // clears auto_start_engine, so later full-replace payloads built from
    // this state can never revert the just-persisted autostart flag.
    setSettings((current) => ({
      ...current,
      autostart: enabled,
      auto_start_engine: enabled ? current.auto_start_engine : false,
    }));
    return enqueueSave(async () => {
      setSaving(true);
      try {
        const persisted = await appServices.settings.setAutostart(enabled);
        notify(
          enabled ? t("settings_autostart_on") : t("settings_autostart_off"),
          t("settings_autostart_hint"),
        );
        return { ok: true as const, value: undefined, authoritative: persisted };
      } catch (error) {
        const restored = await appServices.settings.get().catch(() => null);
        notify(t("settings_autostart_failed"), String(error), "error");
        return {
          ok: false as const,
          error: error instanceof Error ? error : new Error(String(error)),
          restore: restored,
        };
      } finally {
        setSaving(false);
      }
    }, ["autostart", "auto_start_engine"]);
  };

  const setAutoStartEngine = (enabled: boolean): Promise<void> => {
    setSettings((current) => ({ ...current, auto_start_engine: enabled }));
    return enqueueSave(async () => {
      setSaving(true);
      try {
        const persisted = await appServices.settings.setAutoStartEngine(enabled);
        notify(
          enabled ? t("settings_auto_start_engine_on") : t("settings_auto_start_engine_off"),
          t("settings_auto_start_engine_hint"),
        );
        return { ok: true as const, value: undefined, authoritative: persisted };
      } catch (error) {
        const restored = await appServices.settings.get().catch(() => null);
        notify(t("settings_auto_start_engine_failed"), String(error), "error");
        return {
          ok: false as const,
          error: error instanceof Error ? error : new Error(String(error)),
          restore: restored,
        };
      } finally {
        setSaving(false);
      }
    }, ["auto_start_engine"]);
  };

  const inspectWfp = async () => {
    setWfpStatus(["正在检测网络组件与 TUN 兼容性…", "Checking network components and TUN compatibility…"]);
    try {
      const result = await appServices.tun.preflight(settings.selected_adapter_ids ?? []);
      const issue = result.issues?.find((item) => item.code === "wfp_compatibility");
      if (result.wfp_ready) {
        setWfpStatus([
          "WFP 基础组件可用；严格路由将在 Core 启动时应用。",
          "WFP components are available. Core applies your strict routing setting at startup.",
        ]);
        notify(text("检测完成", "Check complete"), text("WFP 基础组件可用。", "WFP components are available."));
      } else {
        setWfpStatus(issue?.detail || result.wfp_detail || [
          "WFP 只读检测未通过；修复需由独立高权限 Core 执行。",
          "The read-only WFP check failed. Repair requires the elevated Core.",
        ]);
        const repaired = await appServices.engine.repairWfp();
        const verified = await appServices.tun.preflight(settings.selected_adapter_ids ?? []);
        if (repaired.engine_ready && verified.wfp_ready) {
          setWfpStatus([
            repaired.repaired
              ? "BFE 已由独立 Core 启动，WFP 复检通过。"
              : "独立 Core 已完成 WFP 复检，基础组件可用。",
            repaired.repaired
              ? "BFE was started by the isolated Core and WFP verification passed."
              : "The isolated Core verified that WFP components are available.",
          ]);
          notify(
            text("修复完成", "Repair complete"),
            text("WFP/BFE 组件已通过复检。", "WFP/BFE components passed verification."),
          );
          return;
        }
        notify(
          text("检测到兼容性问题", "Compatibility issue detected"),
          text(
            "独立 Core 未能恢复 WFP；已保留严格路由偏好，普通权限 UI 未修改系统网络。",
            "The isolated Core could not restore WFP. The strict-routing preference was preserved and the standard UI made no system-network changes.",
          ),
          "warning",
        );
      }
    } catch (error) {
      setWfpStatus(String(error));
      notify(text("检测失败", "Check failed"), String(error), "error");
    }
  };

  const forgetLink = (id: string) => enqueueSave(async () => {
    setPendingRemoval({ id });
    setSaving(true);
    let committed = false;
    try {
      const current = await appServices.adapters.allow(id, false);
      committed = true;
      setAdapters(current ?? []);
      setPendingRemoval(undefined);
      const authoritative = await appServices.settings.get();
      return { ok: true as const, value: undefined, authoritative };
    } catch (error) {
      if (committed) {
        // Only retry reading the saved state. Never ask for a second removal.
        setLoadRevision(value => value + 1);
        notify(text("出口已移除，正在重新读取设置", "Exit removed. Reloading settings."), String(error), "warning");
      } else {
        setPendingRemoval({ id, error: error instanceof Error ? error.message : String(error) });
      }
      return { ok: false as const, error: error instanceof Error ? error : new Error(String(error)), restore: null };
    } finally {
      setSaving(false);
    }
  }, ["allowed_adapter_ids", "selected_adapter_ids", "adapter_weights"]);

  const migrationDisabled = loading || loadFailed || saving || networkDirty;
  const runMigrationAction = (): Promise<void> => {
    if (!migrationDialog || migrationDisabled) return Promise.resolve();
    setMigrationError("");
    // Route through the save queue: a migration must not interleave with a
    // queued full-replace save, or the migration result could be overwritten
    // by an older payload.
    return enqueueSave(async () => {
      setSaving(true);
      try {
        const next = migrationDialog === "migrate"
          ? await appServices.settings.migrateLegacy()
          : await appServices.settings.rollbackLegacy();
        setLocale(next.language);
        setNetworkDraft({});
        setNetworkValidationAttempted(false);
        publishProxyPreferences(next);
        // Refresh all consumers after the commit. A failed follow-up read must
        // never prompt the user to repeat a migration that already succeeded.
        window.dispatchEvent(new CustomEvent("hypomux:config-changed"));
        notify(
          migrationDialog === "migrate"
            ? text("旧版配置迁移完成", "Legacy settings migrated")
            : text("迁移结果已回滚", "Migration rolled back"),
          text(
            "旧版配置原文件始终保留，未执行删除。",
            "The original legacy configuration remains intact and was not deleted.",
          ),
        );
        setMigrationDialogOpen(false);
        return { ok: true as const, value: undefined, authoritative: next };
      } catch (error) {
        setMigrationError(error instanceof Error ? error.message : String(error));
        return {
          ok: false as const,
          error: error instanceof Error ? error : new Error(String(error)),
          restore: null,
        };
      } finally {
        setSaving(false);
      }
    }, null);
  };

  return {
    general: {
      settings, loading, loadFailed, saving, text, patchAndSave, setAutostart,
      setAutoStartEngine, setLocale, t,
    },
    appearance: {
      text, backgroundInput, notify, t, appearance, resolvedMode, materialFallback, fixedBlur, updateAppearance, appearancePersistenceError,
      persistenceState, retryPersistence,
    },
    network: {
      settings, setNetworkDraft, networkValidationAttempted, networkSettings, dnsServers,
      dohServers, dotServers, loading, loadFailed, saving, proxyChainOpen, setProxyChainOpen,
      text, exits, portValues, portErrors, dnsErrors, dohErrors, customDoHMissing, dotErrors,
      customDoTMissing, patchAndSave, t,
    },
    advanced: {
      settings, pendingRemoval, setPendingRemoval, loading, loadFailed, saving, wfpStatus,
      text, unavailableLinks, defaultOutbound, defaultProxy, defaultOutboundOptions,
      defaultOutboundUnavailable, gatewayCatalog: catalog, refreshGatewayExits, patchAndSave, inspectWfp, forgetLink, t,
      onOpenBlockedDomains,
    },
    configuration: {
      configPath, migrationDisabled, networkDirty, migration, setMigrationDialog, setMigrationDialogOpen, text, t,
    },
    panel: {
      settingsPageRef, category, selectCategory, networkDirty, loading, saving, loadFailed,
      setLoadRevision, saveNetwork, t, text, migrationDialogOpen, setMigrationDialogOpen,
      migrationDialog, migrationDisabled, migrationError, runMigrationAction,
    },
  };
}

export type Preferences = ReturnType<typeof usePreferences>;

import { Button } from "@heroui/react";
import { Globe } from "lucide-react";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
import { appServices, type CompleteAppSettings } from "../platform/services";
import { ConfirmAction } from "./ui/ConfirmAction";
import { Notice } from "./ui/Notice";

// Apply just the default route. Never edit local policy, start TUN or replace
// unrelated preferences from the snapshot that was visible when the card opened.
export function GatewayDefault({ exit, label, eligible }: { exit: string; label: string; eligible: boolean }) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  const [settings, setSettings] = useState<CompleteAppSettings | null>();
  const [confirm, setConfirm] = useState<{ previous?: string; next: string }>();
  const [saving, setSaving] = useState(false);
  const [failed, setFailed] = useState(false);
  const [applied, setApplied] = useState(false);
  const busy = useRef(false);
  const isDefault = settings?.default_outbound === exit;
  const blocked = !isDefault && !!settings?.local_policy?.only_apps;
  const disabled = !settings || blocked || (!eligible && !isDefault) || saving;
  const [revision, setRevision] = useState(0);
  useEffect(() => {
    let active = true;
    const refresh = () => { if (!busy.current) setRevision(n => n + 1); };
    void appServices.settings.get().then(result => {
      if (active && !busy.current) setSettings(result);
    }).catch(() => { if (active && !busy.current) setSettings(null); });
    window.addEventListener("hypomux:config-changed", refresh);
    return () => { active = false; window.removeEventListener("hypomux:config-changed", refresh); };
  }, [revision]);

  async function save() {
    if (busy.current || disabled || !confirm) return;
    busy.current = true;
    setSaving(true);
    const { previous, next } = confirm;
    try {
      const current = await appServices.settings.get();
      if (current.default_outbound !== previous || (next === exit && current.local_policy?.only_apps)) {
        setSettings(current);
        setFailed(true);
        return;
      }
      const updated = await appServices.settings.update({ default_outbound: next }, ["default_outbound"]);
      if (updated.default_outbound !== next) throw new Error();
      setSettings(updated);
      setApplied(true);
      window.dispatchEvent(new Event("hypomux:config-changed"));
    } catch {
      setRevision(n => n + 1);
      setFailed(true);
    } finally {
      setConfirm(undefined);
      setSaving(false);
      busy.current = false;
    }
  }

  const message = isDefault ? t("改用本地聚合", "Use local aggregation") : t("设为全局默认", "Set as global default");
  const scope = t("未命中规则的公网 TCP / UDP 仅允许端口 80、443 和 1024–65535。保留系统例外和本地 DNS 设置，网关不可用时不会改为直连。",
    "Unmatched public TCP and UDP traffic is limited to ports 80, 443 and 1024–65535. System exceptions and local DNS settings stay in place. There is no direct fallback.");
  return <>
    <div className="mp-action gw-default">
      <div>
        <h2><Globe size={17} aria-hidden="true" />{isDefault ? t("已设为全局默认出口", "Saved global default") : t("全局云端出口", "Global cloud exit")}</h2>
        <p>{blocked ? t("请先关闭聚合策略中的「仅聚合以下应用」。", "Turn off app-list-only routing in local aggregation first.") : scope}</p>
      </div>
      <Button size="sm" variant="secondary" isDisabled={disabled}
        onPress={() => {
          setFailed(false);
          setApplied(false);
          setConfirm({ previous: settings?.default_outbound, next: isDefault ? "aggregation" : exit });
        }}>{message}</Button>
    </div>
    <Notice visible={!!applied} intent="success">{t("已保存全局默认出口，下次启动 TUN 生效。", "Default saved. The change takes effect at the next TUN start.")}</Notice>
    <Notice visible={failed || settings === null} intent="warning">{t("无法确认全局默认出口，请在「设置 → 高级网络」中核对。", "Check the current default in Settings → Advanced Network.")}</Notice>
    <ConfirmAction isOpen={!!confirm} pending={saving} disabled={disabled || confirm?.previous !== settings?.default_outbound}
      onConfirm={() => void save()} variant="primary"
      title={isDefault ? t("将全局默认出口改为本地聚合？", "Use local aggregation as the global default?") :
        t("将此网关设为全局默认出口？", "Use this gateway as the global default?")}
      confirmLabel={message} cancelLabel={t("取消", "Cancel")} onCancel={() => setConfirm(undefined)}>
      <p className="gw-delete-name"><strong>{label}</strong></p>
      <p>{isDefault ? t("未命中规则的流量将使用本地聚合。已有的网关分流规则保持不变。",
        "Unmatched traffic will use local aggregation. Existing gateway rules stay in place.") : scope}</p>
      <p>{t("这将替换当前默认出口，下次启动 TUN 时生效。", "This replaces the saved default the next time TUN starts.")}</p>
    </ConfirmAction>
  </>;
}

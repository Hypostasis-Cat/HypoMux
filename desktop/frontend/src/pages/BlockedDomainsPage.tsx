import { Panel, DialogBackdrop } from "../components/ui/Surfaces";
import { Button, Chip, Modal, Table } from "@heroui/react";
import { ArrowLeft, RefreshCw, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { appServices, type BlockedDomainSnapshot } from "../platform/services";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";

const emptySnapshot: BlockedDomainSnapshot = { enabled: false, use_expiry: true, entries: [] };

export function BlockedDomainsPage({ onBack }: { onBack: () => void }) {
  const pageActive = usePageActive();
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const remainingText = (seconds: number, permanent: boolean) => {
    if (permanent) return t("blocked_permanent");
    if (seconds >= 60) return t("blocked_expire_min", { min: Math.floor(seconds / 60) });
    return t("blocked_expire_sec", { sec: Math.max(0, seconds) });
  };
  const [snapshot, setSnapshot] = useState(emptySnapshot);
  const [loading, setLoading] = useState(true);
  const [clearOpen, setClearOpen] = useState(false);
  const requestSequence = useRef(0);
  const mounted = useRef(true);
  const { notify } = useAppNotifications();

  const refresh = useCallback(async () => {
    const sequence = ++requestSequence.current;
    setLoading(true);
    try {
      const next = await appServices.blockedDomains.list();
      if (mounted.current && sequence === requestSequence.current) setSnapshot(next);
    } catch (error) {
      notify({ title: text("读取域名记录失败", "Failed to load domain records"), message: String(error), intent: "error", dedupeKey: "blocked-domains:error:load" });
    } finally {
      if (mounted.current && sequence === requestSequence.current) setLoading(false);
    }
  }, [locale, notify]);

  useEffect(() => {
    if (!pageActive) return;
    mounted.current = true;
    void refresh();
    const stop = startSerialPoll(refresh, 3000);
    return () => {
      mounted.current = false;
      requestSequence.current += 1;
      stop();
    };
  }, [refresh, pageActive]);

  const remove = async (adapter: string, domain: string) => {
    try {
      await appServices.blockedDomains.remove(adapter, domain);
      await refresh();
    } catch (error) {
      notify({ title: text("移除失败", "Remove failed"), message: String(error), intent: "error", dedupeKey: "blocked-domains:error:remove" });
    }
  };

  const clear = async () => {
    try {
      await appServices.blockedDomains.clear();
      setClearOpen(false);
      await refresh();
      notify({ title: text("域名隔离记录已清空", "Domain-isolation records cleared"), intent: "success" });
    } catch (error) {
      notify({ title: text("清空失败", "Clear failed"), message: String(error), intent: "error", dedupeKey: "blocked-domains:error:clear" });
    }
  };

  return (
    <main className="blocked-domains-page">
      <PageHeader
        leading={<Button onPress={onBack} variant="ghost" size="sm"><ArrowLeft size={17} />{text("返回设置", "Back to settings")}</Button>}
        title={t("blocked_title")}
        description={t("blocked_hint")}
      />

      <Panel className="blocked-domains-surface">
        <div className="blocked-toolbar">
          <div>
            <Chip color={snapshot.enabled ? "success" : "default"} variant="soft" size="sm">
              {snapshot.enabled
                ? text("自动分流清单已启用", "Auto-bypass list enabled")
                : text("自动分流清单已暂停", "Auto-bypass list paused")}
            </Chip>
            <span>{t("blocked_domain_count", { count: snapshot.entries.length })}</span>
          </div>
          <div>
            <Button isDisabled={loading} onPress={refresh} variant="secondary" size="sm"><RefreshCw size={17} />{t("blocked_refresh")}</Button>
            <Modal isOpen={clearOpen} onOpenChange={open => setClearOpen(open)}>

                <Button isDisabled={snapshot.entries.length === 0} variant="secondary" size="sm"><Trash2 size={17} />{t("blocked_clear_all")}</Button>

              <DialogBackdrop><Modal.Container size="md" placement="center">
                <Modal.Dialog>

                  <Modal.Header><Modal.Heading>{text("清空全部域名隔离记录？", "Clear all domain-isolation records?")}</Modal.Heading></Modal.Header>
                  <Modal.Body>{text(
                    "此操作会删除所有网卡的已确认记录，无法撤销。新的连接失败仍可能重新生成记录。",
                    "This permanently removes confirmed records for every NIC. New comparative failures may create records again.",
                  )}</Modal.Body>
                  <Modal.Footer>
                    <Button onPress={() => setClearOpen(false)} variant="secondary" size="sm">{t("routing_dialog_cancel")}</Button>
                    <Button onPress={clear} variant="danger" size="sm">{text("确认清空", "Clear records")}</Button>
                  </Modal.Footer>
                </Modal.Dialog>
              </Modal.Container></DialogBackdrop>
            </Modal>
          </div>
        </div>

        {snapshot.entries.length === 0 ? (
          <div className="blocked-empty">{loading ? text("正在加载…", "Loading…") : t("blocked_no_data")}</div>
        ) : (
          <Table className="blocked-list"><Table.ScrollContainer>
            <Table.Content aria-label={t("blocked_title")}>
              <Table.Header>
                <Table.Column>{t("blocked_nic_label")}</Table.Column>
                <Table.Column isRowHeader>{text("域名", "Domain")}</Table.Column>
                <Table.Column>{text("状态", "Status")}</Table.Column>
                <Table.Column>{text("操作", "Actions")}</Table.Column>
              </Table.Header>
              <Table.Body>
                {snapshot.entries.map(entry => (
                  <Table.Row key={`${entry.adapter}:${entry.domain}`} textValue={entry.domain}>
                    <Table.Cell>{entry.adapter}</Table.Cell>
                    <Table.Cell>{entry.domain}</Table.Cell>
                    <Table.Cell>{remainingText(entry.remaining_seconds, entry.permanent)}</Table.Cell>
                    <Table.Cell>
                      <Button aria-label={`${t("blocked_delete_domain")} ${entry.domain}`} variant="ghost"
                        size="sm" onPress={() => remove(entry.adapter, entry.domain)}>
                        <X size={17} />{t("blocked_delete_domain")}
                      </Button>
                    </Table.Cell>
                  </Table.Row>
                ))}
              </Table.Body>
            </Table.Content>
          </Table.ScrollContainer></Table>
        )}
      </Panel>
    </main>
  );
}

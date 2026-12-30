import "../theme/table.css";
import { Panel } from "../components/ui/Surfaces";
import { ConfirmAction } from "../components/ui/ConfirmAction";
import { Notice } from "../components/ui/Notice";
import { Button, Chip, Spinner, Table } from "@heroui/react";
import { ArrowLeft, Globe, RefreshCw, Trash2, X } from "lucide-react";
import { useCallback, useEffect, useRef, useState } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { appServices, type BlockedDomainSnapshot } from "../platform/services";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";

type Entry = BlockedDomainSnapshot["entries"][number];
const entryKey = (entry: Entry) => `${entry.adapter}:${entry.domain}`;

export function BlockedDomainsPage({ onBack }: { onBack: () => void }) {
  const pageActive = usePageActive();
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const remainingText = (seconds: number, permanent: boolean) => {
    if (permanent) return t("blocked_permanent");
    if (seconds >= 60) return t("blocked_expire_min", { min: Math.floor(seconds / 60) });
    return t("blocked_expire_sec", { sec: Math.max(0, seconds) });
  };
  const [snapshot, setSnapshot] = useState<BlockedDomainSnapshot | null>(null);
  const [loadError, setLoadError] = useState("");
  const [refreshing, setRefreshing] = useState(false);
  const [clearOpen, setClearOpen] = useState(false);
  const [clearError, setClearError] = useState("");
  const [pending, setPending] = useState<string | null>(null);
  const writing = useRef(false);
  const reading = useRef(false);
  const requestSequence = useRef(0);
  const { notify } = useAppNotifications();

  // Background polls leave the current view and its focused control intact.
  const refresh = useCallback(async (manual = false) => {
    if (reading.current || writing.current) return;
    reading.current = true;
    const sequence = ++requestSequence.current;
    if (manual) setRefreshing(true);
    try {
      const next = await appServices.blockedDomains.list();
      if (sequence !== requestSequence.current) return;
      setSnapshot(next);
      setLoadError("");
    } catch (error) {
      if (sequence === requestSequence.current) setLoadError(String(error));
    } finally {
      if (sequence === requestSequence.current) {
        reading.current = false;
        setRefreshing(false);
      }
    }
  }, []);

  useEffect(() => {
    if (!pageActive) return;
    const stop = startSerialPoll(refresh, 3000, { immediate: true });
    return () => {
      requestSequence.current += 1;
      reading.current = false;
      stop();
    };
  }, [refresh, pageActive]);

  const remove = async (entry: Entry | "all") => {
    if (writing.current) return;
    writing.current = true;
    const sequence = ++requestSequence.current;
    reading.current = false;
    setRefreshing(false);
    setPending(entry === "all" ? "all" : entryKey(entry));
    setClearError("");
    try {
      if (entry === "all") await appServices.blockedDomains.clear();
      else await appServices.blockedDomains.remove(entry.adapter, entry.domain);
      if (sequence !== requestSequence.current) return;
      setSnapshot(current => current && ({
        ...current,
        entries: entry === "all" ? [] : current.entries.filter(item => entryKey(item) !== entryKey(entry)),
      }));
      if (entry === "all") {
        setClearOpen(false);
        notify({ title: text("域名隔离记录已清空", "Domain-isolation records cleared"), intent: "success" });
      }
    } catch (error) {
      if (sequence !== requestSequence.current) return;
      if (entry === "all") setClearError(String(error));
      else notify({ title: text("移除失败", "Remove failed"), message: String(error), intent: "error", dedupeKey: "blocked-domains:error:remove" });
      return;
    } finally {
      writing.current = false;
      setPending(null);
    }
    await refresh();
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
            {snapshot && <>
              <Chip color={snapshot.enabled ? "success" : "default"} variant="soft" size="sm">
                {snapshot.enabled
                  ? text("自动分流清单已启用", "Auto-bypass list enabled")
                  : text("自动分流清单已暂停", "Auto-bypass list paused")}
              </Chip>
              <span>{t("blocked_domain_count", { count: snapshot.entries.length })}</span>
            </>}
          </div>
          <div>
            <Button isPending={refreshing} isDisabled={!!pending || (!snapshot && !loadError && !refreshing)}
              onPress={() => void refresh(true)} variant="secondary" size="sm">
              {refreshing ? <Spinner aria-hidden="true" size="sm" /> : <RefreshCw size={17} />}
              {loadError ? text("重试", "Retry") : t("blocked_refresh")}
            </Button>
            <Button isDisabled={!snapshot?.entries.length || !!pending} variant="secondary" size="sm"
              onPress={() => { setClearError(""); setClearOpen(true); }}>
              <Trash2 size={17} />{t("blocked_clear_all")}
            </Button>
            <ConfirmAction isOpen={clearOpen} title={text("清空全部域名隔离记录？", "Clear all domain-isolation records?")}
              cancelLabel={t("routing_dialog_cancel")} confirmLabel={text("确认清空", "Clear records")}
              pending={pending === "all"} error={clearError} onCancel={() => setClearOpen(false)} onConfirm={() => void remove("all")}>
              {text(
                "此操作会删除所有网卡的已确认记录，无法撤销。新的连接失败仍可能重新生成记录。",
                "This permanently removes confirmed records for every NIC. New connection failures may create records again.",
              )}
            </ConfirmAction>
          </div>
        </div>

        {loadError && (
          <Notice className="blocked-error" intent={snapshot ? "warning" : "error"}>
            {snapshot
              ? text("刷新失败，当前显示上一次的记录。", "Refresh failed. Showing the last available records.")
              : text("读取域名记录失败", "Failed to load domain records")} · {loadError}
          </Notice>
        )}
        {!snapshot ? (
          !loadError && <div className="blocked-empty">
            <span className="hm-loading" role="status"><Spinner aria-hidden="true" size="sm" />{text("正在加载…", "Loading…")}</span>
          </div>
        ) : snapshot.entries.length === 0 ? (
          <div className="blocked-empty motion-state-content" role="status">
            <Globe aria-hidden="true" />
            <strong>{text("暂无域名隔离记录", "No blocked domains")}</strong>
            <span>{t("blocked_no_data")}</span>
          </div>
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
                  <Table.Row key={entryKey(entry)} textValue={entry.domain}>
                    <Table.Cell>{entry.adapter}</Table.Cell>
                    <Table.Cell>{entry.domain}</Table.Cell>
                    <Table.Cell>{remainingText(entry.remaining_seconds, entry.permanent)}</Table.Cell>
                    <Table.Cell>
                      <Button aria-label={`${t("blocked_delete_domain")} ${entry.domain} · ${entry.adapter}`} variant="ghost"
                        isPending={pending === entryKey(entry)} isDisabled={!!pending && pending !== entryKey(entry)}
                        size="sm" onPress={() => void remove(entry)}>
                        {pending === entryKey(entry) ? <Spinner aria-hidden="true" size="sm" /> : <X size={17} />}
                        {t("blocked_delete_domain")}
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

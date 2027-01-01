import { Panel } from "../ui/Surfaces";
import { memo, useCallback, useId, useState, type ComponentProps } from "react";
import { Button, Chip, Spinner, Tooltip } from "@heroui/react";
import { Check, ChevronsDownUp, ChevronsUpDown, ListChecks, LockKeyhole, RefreshCw } from "lucide-react";
import type { AppPage } from "../shell/CompactNavigation";
import type { useEngineState } from "../../state/useEngineState";
import type { ByteRates, TrafficPoint } from "../../platform/contracts";
import { useI18n } from "../../i18n/i18n";
import { NetworkAdapterItem, hasLinkIssue } from "./NetworkAdapterItem";

const noExpandedLinks = new Set<string>();

type RowProps = Omit<ComponentProps<typeof NetworkAdapterItem>,
  "onToggleDetails" | "onOpenConnections" | "onAllowedChange" | "onSelectedChange" | "onWeightChange"> &
  Pick<ReturnType<typeof useEngineState>, "setEgressAllowed" | "toggleAdapter" | "updateWeight"> & {
    toggleDetails: (id: string) => void;
    onNavigate?: (page: AppPage, adapterName?: string) => void;
    showNIC: boolean;
    nicRate?: ByteRates;
  };

// Bind callbacks inside the memoized row so another link's sample does not
// update every switch, tooltip and weight editor in the inventory.
const InventoryRow = memo(function InventoryRow({
  toggleDetails, onNavigate, setEgressAllowed, toggleAdapter, updateWeight,
  adapter, showNIC, nicRate, ...props
}: RowProps) {
  return <NetworkAdapterItem {...props}
    adapter={showNIC ? {
      ...adapter, downloadBPS: nicRate?.download_bps ?? NaN, uploadBPS: nicRate?.upload_bps ?? NaN,
    } : adapter}
    onToggleDetails={() => toggleDetails(adapter.id)}
    onOpenConnections={() => onNavigate?.("connections", adapter.name)}
    onAllowedChange={checked => void setEgressAllowed(adapter.id, checked)}
    onSelectedChange={checked => toggleAdapter(adapter.id, checked)}
    onWeightChange={value => updateWeight(adapter.id, value)}
  />;
});

export function LinkInventory({ engine, history, showNIC, onNavigate }: {
  engine: ReturnType<typeof useEngineState>;
  history: TrafficPoint[];
  showNIC: boolean;
  onNavigate?: (page: AppPage, adapterName?: string) => void;
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const aggregating = engine.phase === "running" || engine.phase === "degraded";
  const feedback = engine.adapterFeedback;
  const visibleCount = engine.visibleAdapters.filter(adapter => adapter.selected).length;
  const allVisible = visibleCount > 0 && visibleCount === engine.visibleAdapters.length;
  const keepOne = aggregating && allVisible && !engine.hiddenSelectedCount;
  const [openLinks, setOpenLinks] = useState<Set<string> | null>(null);
  const expanded = openLinks ?? (engine.visibleAdapters.some(hasLinkIssue)
    ? new Set(engine.visibleAdapters.filter(hasLinkIssue).map(link => link.id)) : noExpandedLinks);
  const allExpanded = engine.visibleAdapters.length > 0 && engine.visibleAdapters.every(link => expanded.has(link.id));
  const expandLabel = allExpanded ? text("收起全部", "Collapse all") : text("展开全部", "Expand all");
  const selectLabel = t(allVisible ? "home_deselect_all" : "home_select_all");
  const scanStatusId = useId();
  const scanResult = text(`刷新完成，已显示 ${engine.visibleAdapters.length} 张网卡`,
    `Rescan complete. ${engine.visibleAdapters.length} ${engine.visibleAdapters.length === 1 ? "adapter" : "adapters"} shown.`);
  const toggleDetails = useCallback((id: string) => {
    const next = new Set(expanded);
    if (next.has(id)) next.delete(id);
    else next.add(id);
    setOpenLinks(next);
  }, [expanded]);
  const applyingAdapters = feedback?.status === "pending" || engine.changingEgress;
  // Selection saves are serialized and coalesced. Only lock the rows that
  // are awaiting confirmation, leaving the other switches interactive.
  const affected = new Map(feedback?.changes.map(change => [change.id, change]));

  return (
    <Panel className="links-panel" aria-labelledby="network-section-title">
      <div className="links-heading">
        <div className="links-title">
          <h2 id="network-section-title">{showNIC ? text("网卡实际速率", "Adapter rates") : text("网络链路", "Network links")}</h2>
          <Chip className="link-selection" variant="soft" size="sm">{text("已选", "Selected")} {visibleCount} / {engine.visibleAdapters.length}</Chip>
          {engine.hiddenAdapterCount > 0 && (
            <Tooltip delay={460} closeDelay={0}>
              <Button variant="ghost" size="sm" className="plain hidden-links" onPress={() => onNavigate?.("settings")}>
                {text(`已隐藏 ${engine.hiddenAdapterCount} 张虚拟网卡`, `${engine.hiddenAdapterCount} virtual hidden`)}
                {engine.hiddenSelectedCount > 0 && text(` · ${engine.hiddenSelectedCount} 张已选`, ` · ${engine.hiddenSelectedCount} selected`)}
              </Button>
              <Tooltip.Content>{text(
                `已隐藏 ${engine.hiddenAdapterCount} 张虚拟网卡${engine.hiddenSelectedCount ? `，其中 ${engine.hiddenSelectedCount} 张已选中` : ""}。可在设置中关闭“首页隐藏虚拟网卡”以显示。`,
                `${engine.hiddenAdapterCount} virtual adapter(s) hidden${engine.hiddenSelectedCount ? `, including ${engine.hiddenSelectedCount} selected` : ""}. Turn off “Hide virtual adapters on Home” in Settings to show them.`,
              )}</Tooltip.Content>
            </Tooltip>
          )}
        </div>
        <div className="link-actions">
          <Tooltip delay={480} closeDelay={0}>
            <Tooltip.Trigger role="group" className="link-select-hint" tabIndex={keepOne ? 0 : -1} aria-label={keepOne ? selectLabel : undefined}>
              <Button size="sm" variant="ghost" className="link-select-all"
                isDisabled={keepOne || engine.loading || engine.refreshing || engine.transitioning || applyingAdapters || !engine.visibleAdapters.length}
                aria-label={selectLabel} onPress={() => engine.selectAll(!allVisible)}>
                {keepOne ? <LockKeyhole size={16} /> : <ListChecks size={16} />}<span>{selectLabel}</span>
              </Button>
            </Tooltip.Trigger>
            <Tooltip.Content>{keepOne ? text("运行中至少要保留一条链路，停止聚合后可取消全选。", "Stop aggregation before deselecting every link.") : selectLabel}</Tooltip.Content>
          </Tooltip>
          <Tooltip delay={480} closeDelay={0}>
            <Button size="sm" variant="ghost" className="link-expand-all"
              isDisabled={!engine.visibleAdapters.length} aria-expanded={allExpanded} aria-controls="network-links"
              aria-label={expandLabel}
              onPress={() => setOpenLinks(new Set(allExpanded ? [] : engine.visibleAdapters.map(link => link.id)))}>
              {allExpanded ? <ChevronsDownUp size={16} /> : <ChevronsUpDown size={16} />}
              <span>{expandLabel}</span>
            </Button>
            <Tooltip.Content>{expandLabel}</Tooltip.Content>
          </Tooltip>
          <Tooltip delay={480} closeDelay={0}>
            <Button size="sm" variant="secondary" className="link-rescan"
              isDisabled={engine.loading || engine.transitioning || applyingAdapters} isPending={engine.refreshing}
              aria-label={t("home_refresh_tip")} aria-describedby={scanStatusId} onPress={engine.refreshAdapters}>
              {engine.refreshing ? <Spinner size="sm" /> : engine.refreshed ? <Check size={15} aria-hidden="true" /> : <RefreshCw size={15} />}
              <span>{text("刷新", "Rescan")}</span>
            </Button>
            <Tooltip.Content>{engine.refreshed ? scanResult : t("home_refresh_tip")}</Tooltip.Content>
          </Tooltip>
          <span id={scanStatusId} role="status" className="visually-hidden">{engine.refreshing ? text("正在扫描网卡", "Scanning adapters") : engine.refreshed ? scanResult : ""}</span>
        </div>
      </div>
      <div className="links-list" id="network-links">
        {engine.loading ? (
          <div className="adapter-empty"><Spinner size="sm" />{text("正在扫描活动网络适配器", "Scanning active network adapters")}</div>
        ) : engine.visibleAdapters.length === 0 ? (
          <div className="adapter-empty">
            <strong>{engine.hiddenAdapterCount > 0
              ? text("当前活动网卡均已隐藏", "All active adapters are hidden")
              : text("未发现可参与聚合的活动网卡", "No active adapters can participate in aggregation")}</strong>
            <span>{engine.hiddenAdapterCount > 0 ? text("请在设置中关闭“首页隐藏虚拟网卡”以查看和选择。", "Turn off “Hide virtual adapters on Home” in Settings to view and select adapters.") : text(
              "请检查网卡是否已连接并具有可用的 IP 地址，然后重新扫描。",
              "Check that an adapter is connected and has a usable IP address, then scan again.",
            )}</span>
            <Button isPending={engine.refreshing} onPress={engine.refreshAdapters}>
              {engine.refreshing ? <Spinner size="sm" /> : <RefreshCw size={16} />}
              {t("home_refresh_tip")}
            </Button>
          </div>
        ) : engine.visibleAdapters.map((adapter) => (
          <InventoryRow
            history={adapter.selected || adapter.connections || adapter.downloadBPS || adapter.uploadBPS ? history : undefined}
            key={adapter.id}
            adapter={adapter}
            showNIC={showNIC}
            nicRate={showNIC && adapter.selected ? engine.nic?.links[adapter.id] : undefined}
            expanded={expanded.has(adapter.id)}
            toggleDetails={toggleDetails}
            telemetryUnavailable={Boolean(engine.telemetryError)}
            weighted={engine.weighted}
            percentage={adapter.selected && engine.totalWeight > 0 ? adapter.weight / engine.totalWeight * 100 : 0}
            disabled={engine.refreshing || engine.transitioning || engine.changingEgress ||
              (feedback?.status === "pending" && affected.get(adapter.id)?.selected !== undefined)}
            aggregating={aggregating}
            feedback={affected.has(adapter.id) ? feedback?.status : undefined}
            feedbackToken={affected.has(adapter.id) ? feedback ?? undefined : undefined}
            onNavigate={onNavigate}
            setEgressAllowed={engine.setEgressAllowed}
            toggleAdapter={engine.toggleAdapter}
            updateWeight={engine.updateWeight}
          />
        ))}
      </div>
    </Panel>
  );
}

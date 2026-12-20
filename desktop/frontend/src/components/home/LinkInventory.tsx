import { useState } from "react";
import { Button, Spinner, Tooltip } from "@fluentui/react-components";
import { ArrowSync20Regular, Options20Regular } from "@fluentui/react-icons";
import type { AppPage } from "../shell/CompactNavigation";
import type { useEngineState } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";
import { NetworkAdapterItem } from "./NetworkAdapterItem";

export function LinkInventory({ engine, onNavigate }: {
  engine: ReturnType<typeof useEngineState>;
  onNavigate?: (page: AppPage, adapterName?: string) => void;
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const aggregating = engine.phase === "running" || engine.phase === "degraded";
  const feedback = engine.adapterFeedback;
  const visibleCount = engine.visibleAdapters.filter(adapter => adapter.selected).length;
  const allVisible = visibleCount > 0 && visibleCount === engine.visibleAdapters.length;
  const [expanded, setExpanded] = useState(false);
  const applyingAdapters = feedback?.status === "pending" || engine.changingEgress;

  return (
    <section className="links-panel" data-expanded={expanded} aria-labelledby="network-section-title">
      <div className="links-heading">
        <div className="links-title">
          <h2 id="network-section-title">{text("网络链路", "Network links")}</h2>
            {engine.hiddenAdapterCount > 0 && (
              <Tooltip content={text(
                `已隐藏 ${engine.hiddenAdapterCount} 张虚拟网卡${engine.hiddenSelectedCount ? `，其中 ${engine.hiddenSelectedCount} 张已选中` : ""}。可在设置中关闭“首页隐藏虚拟网卡”以显示。`,
                `${engine.hiddenAdapterCount} virtual adapter(s) hidden${engine.hiddenSelectedCount ? `, including ${engine.hiddenSelectedCount} selected` : ""}. Turn off “Hide virtual adapters on Home” in Settings to show them.`,
              )} relationship="description">
                <button type="button" className="hidden-links" onClick={() => onNavigate?.("settings")}>
                  {text(`已隐藏 ${engine.hiddenAdapterCount} 张虚拟网卡`, `${engine.hiddenAdapterCount} virtual hidden`)}
                  {engine.hiddenSelectedCount > 0 && text(` · ${engine.hiddenSelectedCount} 张已选`, ` · ${engine.hiddenSelectedCount} selected`)}
                </button>
              </Tooltip>
            )}
        </div>
        <div className="link-actions">
          <button type="button" disabled={engine.loading || engine.transitioning || applyingAdapters || !engine.visibleAdapters.length}
            onClick={() => engine.selectAll(!allVisible)}>
            {t(allVisible ? "home_deselect_all" : "home_select_all")}
          </button>
          <button type="button" className="rescan" disabled={engine.refreshing || engine.transitioning || applyingAdapters}
            title={t("home_refresh_tip")} aria-label={t("home_refresh_tip")} onClick={engine.refreshAdapters}>
            {engine.refreshing ? <Spinner size="tiny" /> : <ArrowSync20Regular />}
          </button>
          <button type="button" className="manage-links" aria-expanded={expanded} aria-controls="network-links"
            onClick={() => setExpanded(open => !open)}>
            <Options20Regular />{expanded ? text("收起详情", "Hide details") : text("链路详情", "Link details")}
          </button>
        </div>
      </div>
      <div className="links-list" id="network-links">
        {engine.loading ? (
          <div className="adapter-empty"><Spinner label={text("正在扫描活动网络适配器", "Scanning active network adapters")} /></div>
        ) : engine.visibleAdapters.length === 0 ? (
          <div className="adapter-empty">
            <strong>{engine.hiddenAdapterCount > 0
              ? text("当前活动网卡均已隐藏", "All active adapters are hidden")
              : text("未发现可参与聚合的活动网卡", "No active adapters can participate in aggregation")}</strong>
            <span>{engine.hiddenAdapterCount > 0 ? text("请在设置中关闭“首页隐藏虚拟网卡”以查看和选择。", "Turn off “Hide virtual adapters on Home” in Settings to view and select adapters.") : text(
              "请检查网卡是否已连接并具有可用的 IP 地址，然后重新扫描。",
              "Check that an adapter is connected and has a usable IP address, then scan again.",
            )}</span>
            <Button appearance="primary" icon={<ArrowSync20Regular />} onClick={engine.refreshAdapters}>
              {t("home_refresh_tip")}
            </Button>
          </div>
        ) : engine.visibleAdapters.map((adapter) => (
          <NetworkAdapterItem
            history={engine.history}
            key={adapter.id}
            adapter={adapter}
            expanded={expanded}
            telemetryUnavailable={Boolean(engine.telemetryError)}
            weighted={engine.weighted}
            percentage={adapter.selected ? Math.round((adapter.weight / engine.totalWeight) * 100) || 0 : 0}
            disabled={engine.refreshing || engine.transitioning || applyingAdapters}
            aggregating={aggregating}
            feedback={feedback?.changes.some((change) => change.id === adapter.id) ? feedback.status : undefined}
            feedbackToken={feedback ?? undefined}
            onOpenConnections={() => onNavigate?.("connections", adapter.name)}
            onAllowedChange={(checked) => void engine.setEgressAllowed(adapter.id, checked)}
            onSelectedChange={(checked) => engine.toggleAdapter(adapter.id, checked)}
            onWeightChange={(value) => engine.updateWeight(adapter.id, value)}
          />
        ))}
      </div>
    </section>
  );
}

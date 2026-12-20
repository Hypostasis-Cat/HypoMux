import { useCallback, useEffect } from "react";
import { Button } from "@fluentui/react-components";
import { LinkInventory } from "../components/home/LinkInventory";
import { useStartCheck } from "../components/home/useStartCheck";
import { useEngineState, type EnginePhase, type HomeAdapter } from "../state/useEngineState";
import { EngineHero } from "../components/home/EngineHero";
import { SessionOptions } from "../components/home/SessionOptions";
import { RuntimeStatusBar } from "../components/home/RuntimeStatusBar";
import type { AppPage } from "../components/shell/CompactNavigation";
import { useI18n } from "../i18n/i18n";
import { useAppNotifications } from "../components/notifications/AppNotifications";

export function HomePage({
  onNavigate,
  onAdapterRuntimeChange,
  onEnginePhaseChange,
}: {
  onNavigate?: (page: AppPage, adapterName?: string) => void;
  onAdapterRuntimeChange?: (adapters: HomeAdapter[] | undefined) => void;
  onEnginePhaseChange?: (phase: EnginePhase) => void;
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const { notify } = useAppNotifications();
  const notifyError = useCallback((message: string, retry?: () => void) => {
    const informational = message.includes("Steam") || message.startsWith("提示：");
    notify({
      title: informational ? t("infobar_info") : text("操作未完成", "Operation not completed"),
      message,
      intent: informational ? "info" : "error",
      action: retry ? { label: text("重试", "Retry"), onClick: retry } : undefined,
      dedupeKey: informational ? "home:engine-info" : "home:engine-error",
    });
  }, [locale, notify, t]);
  const { confirm, dialog } = useStartCheck(notifyError);
  const engine = useEngineState(notifyError, confirm);
  useEffect(
    () => onAdapterRuntimeChange?.(engine.loading ? undefined : engine.adapters),
    [engine.adapters, engine.loading, onAdapterRuntimeChange],
  );
  useEffect(() => onEnginePhaseChange?.(engine.phase), [engine.phase, onEnginePhaseChange]);

  return (
    <main className="home-page" aria-label={text("网络聚合", "Aggregation")}>
      <EngineHero
        telemetryUnavailable={Boolean(engine.telemetryError)}
        phase={engine.phase}
        links={engine.selected}
        download={engine.totalDownload / (1024 * 1024)}
        upload={engine.totalUpload / (1024 * 1024)}
        startedAt={engine.startedAt}
        history={engine.history}
        transitioning={engine.transitioning || engine.changingEgress}
        onToggle={engine.toggleEngine}
      />

      {engine.telemetryError && <div className="live-alert" role="alert">
        <strong>{text("实时统计暂不可用", "Live telemetry unavailable")}</strong>
        <p>{text("无法读取核心统计，不能将当前速度或连接数判定为 0。", "Unable to read Core telemetry; current throughput and connection counts are unknown.")} {engine.telemetryError}</p>
        <Button onClick={() => void engine.refreshTelemetry()}>{text("重试读取统计", "Retry telemetry")}</Button>
      </div>}

      <LinkInventory engine={engine} onNavigate={onNavigate} />

      <SessionOptions
        mode={engine.mode}
        phase={engine.phase}
        transitioning={engine.transitioning || engine.changingEgress}
        weighted={engine.weighted}
        socksPort={engine.ports.socks}
        httpPort={engine.ports.http}
        systemProxyTakeover={engine.systemProxyTakeover}
        onModeChange={engine.setMode}
        onWeightedChange={engine.setWeighted}
        selectedStrategy={engine.strategy}
        onStrategyChange={engine.setStrategy}
      />

      <RuntimeStatusBar
        telemetryUnavailable={Boolean(engine.telemetryError)}
        sessionBytes={engine.sessionBytes}
        connections={engine.totalConnections}
        coreVersion={engine.coreVersion}
        preview={engine.preview}
        onOpenConnections={() => onNavigate?.("connections")}
      />

      {dialog}
    </main>
  );
}

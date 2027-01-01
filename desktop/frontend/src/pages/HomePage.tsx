import { designPreviewEnabled } from "../preview/enabled";
import { memo, useCallback, useEffect, useMemo, useState } from "react";
import { Alert, Button, Spinner } from "@heroui/react";
import { CircleCheck, RefreshCw, Unplug } from "lucide-react";
import { LinkInventory } from "../components/home/LinkInventory";
import { useStartCheck } from "../components/home/useStartCheck";
import { ServiceMessage } from "../components/ui/ServiceMessage";
import { NoticeTransition } from "../components/ui/NoticeTransition";
import { lastLinkNotice, type HealthUpdate } from "../state/adapterRuntime";
import { useEngineState, type EnginePhase, type HomeAdapter } from "../state/useEngineState";
import { useRateSource } from "../state/useRateSource";
import { useCloseBehaviorNotice } from "../state/useCloseBehaviorNotice";
import { EngineHero } from "../components/home/EngineHero";
import { nicHistory } from "../components/home/timeline";
import { SessionOptions } from "../components/home/SessionOptions";
import type { PolicySession } from "../state/adapterRuntime";
import { RuntimeStatusBar } from "../components/home/RuntimeStatusBar";
import { usePageActive } from "../components/shell/PageActivity";
import type { AppPage } from "../components/shell/CompactNavigation";
import { useI18n } from "../i18n/i18n";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { ServiceAlert } from "../components/notifications/ServiceAlert";
import { conciseDiagnosticMessage } from "../components/notifications/notificationMessage";

export type EngineStatus = { phase: EnginePhase; telemetryUnavailable: boolean };

export function HomePage({
  onNavigate,
  onAdapterRuntimeChange,
  subscribeHealth,
  onEngineStatusChange,
  onPolicySession,
}: {
  onNavigate?: (page: AppPage, adapterName?: string) => void;
  onAdapterRuntimeChange?: (adapters: HomeAdapter[] | undefined) => void;
  subscribeHealth?: (listener: (update: HealthUpdate) => void) => () => void;
  onPolicySession?: (session: PolicySession) => void;
  onEngineStatusChange?: (status: EngineStatus) => void;
}) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const { notify } = useAppNotifications();
  useCloseBehaviorNotice(() => onNavigate?.("settings"));
  const active = usePageActive();
  const notifyError = useCallback((message: string, retry?: () => void) => {
    if (message === lastLinkNotice) {
      notify({
        title: text("运行中至少保留一条链路", "One active link is required"),
        message: text("请先启用另一条链路，或停止聚合后再关闭。", "Enable another link or stop aggregation first."),
        intent: "info",
        dedupeKey: "home:last-link",
      });
      return;
    }
    const informational = message.startsWith("检测到 Steam 正在运行") || message.startsWith("提示：");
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
  useEffect(() => subscribeHealth?.(engine.applyHealthUpdate), [subscribeHealth, engine.applyHealthUpdate]);
  useEffect(
    () => onAdapterRuntimeChange?.(engine.loading ? undefined : engine.adapters),
    [engine.adapters, engine.loading, onAdapterRuntimeChange],
  );
  const telemetryUnavailable = Boolean(engine.telemetryError);
  useEffect(() => onEngineStatusChange?.({ phase: engine.phase, telemetryUnavailable }),
    [engine.phase, telemetryUnavailable, onEngineStatusChange]);
  useEffect(() => onPolicySession?.({
    phase: engine.phase, mode: engine.mode, transitioning: engine.transitioning,
    preview: engine.preview, cleanupPending: engine.cleanupPending,
    snapshot: engine.telemetryError ? undefined : engine.snapshot,
  }), [onPolicySession, engine.phase, engine.mode, engine.transitioning, engine.preview,
    engine.cleanupPending, engine.telemetryError, engine.snapshot]);

  return (
    <main className="home-page" aria-label={text("网络聚合", "Aggregation")}>
      <HomeView active={active} engine={engine} onNavigate={onNavigate} />
      {dialog}
    </main>
  );
}

// Keep the engine and confirmations alive across navigation. Offscreen samples
// should not redraw the plot, selectors or adapter rows behind another page.
const HomeView = memo(function HomeView({ engine, onNavigate }: {
  active: boolean;
  engine: ReturnType<typeof useEngineState>;
  onNavigate?: (page: AppPage, adapterName?: string) => void;
}) {
  const en = useI18n().locale === "en";
  const text = (zh: string, english: string) => en ? english : zh;
  const { notify } = useAppNotifications();
  const [selectedSource, selectSource] = useRateSource(engine.mode, engine.rateSource, error => {
    notify({
      title: text("无法保存速率来源", "Could not save speed source"),
      message: error instanceof Error ? error.message : String(error),
      intent: "error", dedupeKey: "home:rate-source",
    });
  });
  const [retrying, setRetrying] = useState(false);
  const live = engine.phase === "running" || engine.phase === "degraded";
  const recoveries = live && !engine.telemetryError ? engine.snapshot?.link_recoveries : undefined;
  const reason = engine.snapshot?.reason;
  const failure = !engine.telemetryError && (engine.phase === "failed" || engine.phase === "degraded") &&
    reason && !reason.startsWith("提示：") ? reason : "";
  const source = live ? selectedSource : "aggregate";
  // The selection can change before the Agent publishes the next sample.
  const nicTotal = source === "nic" && engine.nic?.total && Object.keys(engine.nic.links).length === engine.selected.length &&
    engine.selected.every(link => engine.nic?.links[link.id]) ? engine.nic.total : undefined;
  const core = { download_bps: engine.totalDownload, upload_bps: engine.totalUpload };
  const showNIC = source !== "aggregate";
  const history = useMemo(() => source === "aggregate" ? engine.history : nicHistory(engine.history, source),
    [source, engine.history]);
  const rates = source === "tun" ? engine.tun : source === "nic" ? nicTotal : core;
  const options = {
    mode: engine.mode, phase: engine.phase, weighted: engine.weighted, selectedStrategy: engine.strategy,
    transitioning: engine.transitioning || engine.changingEgress || engine.cleanupPending,
    socksPort: engine.ports.socks, httpPort: engine.ports.http, systemProxyTakeover: engine.systemProxyTakeover,
    onModeChange: engine.setMode, onWeightedChange: engine.setWeighted, onStrategyChange: engine.setStrategy,
  };

  return (
    <div className="home-scroll">
      <EngineHero
        phase={engine.phase}
        bindingRefresh={engine.bindingRefresh}
        cleanupPending={engine.cleanupPending}
        links={engine.selected}
        rateSource={source}
        tunMode={engine.mode === "tun"}
        onRateSourceChange={selectSource}
        download={rates && rates.download_bps / (1024 * 1024)}
        upload={rates && rates.upload_bps / (1024 * 1024)}
        startedAt={engine.startedAt}
        history={history}
        transitioning={engine.transitioning || engine.changingEgress}
        telemetryUnavailable={Boolean(engine.telemetryError)}
        onToggle={engine.toggleEngine}
        mode={<SessionOptions {...options} control="mode" />}
        strategy={<SessionOptions {...options} control="strategy" />}
        summary={
          <RuntimeStatusBar
            idle={engine.phase === "stopped"}
            showNIC={showNIC}
            telemetryUnavailable={Boolean(engine.telemetryError)}
            sessionBytes={engine.sessionBytes}
            connections={engine.totalConnections}
            coreVersion={engine.coreVersion}
            preview={engine.preview && !designPreviewEnabled()}
            onOpenConnections={() => onNavigate?.("connections")}
          />
        }
      />
      <NoticeTransition>
        {engine.telemetryError && (
          <Alert className="live-alert" role="alert" status="warning">
            <Alert.Indicator />
            <Alert.Content>
              <Alert.Title>{text("实时统计暂不可用", "Live telemetry unavailable")}</Alert.Title>
              <p>
                {text("当前速率和连接数未知。", "Current throughput and connection counts are unknown.")}
                {" "}<ServiceMessage message={engine.telemetryError} fallback="Retry to refresh the latest sample from the background service." />
              </p>
            </Alert.Content>
            <Button size="sm" variant="secondary" isPending={retrying} onPress={async () => {
              setRetrying(true);
              try { await engine.refreshTelemetry(); } finally { setRetrying(false); }
            }}>
              {retrying && <Spinner aria-hidden="true" size="sm" />}{text("重试读取统计", "Retry telemetry")}
            </Button>
          </Alert>
        )}
      </NoticeTransition>
      <ServiceAlert source="home:engine-error" message={failure} status={engine.phase === "failed" ? "danger" : "warning"}
        title={failure ? conciseDiagnosticMessage(failure, en ? "en" : "zh") : ""} />
      <NoticeTransition>
        {!!recoveries?.length && (
          <div className="link-recoveries" role="status">
            <NoticeTransition>
              {recoveries.map(({ name, phase }) => {
                const Icon = phase === "restored" ? CircleCheck : phase === "waiting" ? Unplug : RefreshCw;
                return <Alert key={name} status={phase === "waiting" ? "warning" : phase === "restored" ? "success" : "accent"}>
                  <Alert.Indicator><Icon key={phase} className="motion-inline-swap" size={16} aria-hidden="true" /></Alert.Indicator>
                  <Alert.Content>
                    <strong>{name}</strong>
                    <span key={phase} className="motion-inline-swap">{phase === "waiting" ? text("已断开，等待网络恢复", "Disconnected. Waiting for network.")
                      : phase === "restored" ? text("已恢复聚合", "Aggregation restored")
                      : text("正在恢复，等待新连接验证", "Rejoining. Waiting for a new connection to confirm.")}</span>
                  </Alert.Content>
                </Alert>;
              })}
            </NoticeTransition>
          </div>
        )}
      </NoticeTransition>
      <LinkInventory engine={engine} history={history} showNIC={showNIC} onNavigate={onNavigate} />
    </div>
  );
}, (previous, next) => !previous.active && !next.active);

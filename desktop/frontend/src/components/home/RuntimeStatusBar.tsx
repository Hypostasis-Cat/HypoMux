import { ChevronRight16Regular, DataUsage20Regular } from "@fluentui/react-icons";
import type { EnginePhase } from "../../state/useEngineState";
import { useI18n } from "../../i18n/i18n";

export function RuntimeStatusBar({
  connections,
  sessionTraffic,
  coreVersion,
  preview,
  telemetryUnavailable = false,
  onOpenConnections,
}: {
  phase: EnginePhase;
  connections: number;
  sessionTraffic: string;
  coreVersion: string;
  preview: boolean;
  telemetryUnavailable?: boolean;
  onOpenConnections?: () => void;
}) {
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  return (
    <footer className="session-bar" aria-label={text("会话运行状态", "Session runtime status")}>
      <div title={coreVersion && coreVersion !== "—" ? `Core ${coreVersion}` : undefined}>
        <DataUsage20Regular />
        {text("本次流量", "Session traffic")} <strong>{telemetryUnavailable ? "—" : sessionTraffic}</strong>
      </div>
      {preview && <span className="preview-indicator">{text("预览", "Preview")}</span>}
      <button onClick={onOpenConnections}>
        <strong>{telemetryUnavailable ? "—" : connections}</strong>
        {text("个活动连接", connections === 1 ? "active connection" : "active connections")}
        <ChevronRight16Regular />
      </button>
    </footer>
  );
}

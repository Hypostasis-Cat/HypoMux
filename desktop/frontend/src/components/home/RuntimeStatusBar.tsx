import { ArrowUpRight16Regular, DataUsage20Regular } from "@fluentui/react-icons";
import { useI18n } from "../../i18n/i18n";

const formatBytes = (value: number) => {
  if (value >= 1024 ** 3) return `${(value / 1024 ** 3).toFixed(2)} GB`;
  if (value >= 1024 ** 2) return `${(value / 1024 ** 2).toFixed(1)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(0)} KB`;
  return `${value} B`;
};

type SessionProps = {
  connections: number;
  sessionBytes: number;
  coreVersion: string;
  preview: boolean;
  telemetryUnavailable: boolean;
  onOpenConnections: () => void;
};

export function RuntimeStatusBar({ connections, sessionBytes, coreVersion, preview, telemetryUnavailable, onOpenConnections }: SessionProps) {
  const en = useI18n().locale === "en";
  return (
    <footer className="session-bar" aria-label={en ? "Session runtime status" : "会话运行状态"}>
      <div title={coreVersion && coreVersion !== "—" ? `Core ${coreVersion}` : undefined}>
        <DataUsage20Regular aria-hidden="true" />
        {en ? "Session traffic" : "本次流量"}
        <strong>{telemetryUnavailable ? "—" : formatBytes(sessionBytes)}</strong>
      </div>
      {preview && <span className="preview-indicator">{en ? "Preview" : "预览"}</span>}
      <button type="button" onClick={onOpenConnections}>
        <strong>{telemetryUnavailable ? "—" : connections}</strong>
        {en ? (connections === 1 ? "active connection" : "active connections") : "个活动连接"}
        <ArrowUpRight16Regular />
      </button>
    </footer>
  );
}

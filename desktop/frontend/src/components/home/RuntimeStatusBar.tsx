import { Hint } from "../ui/Hint";
import { Button } from "@heroui/react";
import { ArrowUpRight, Info } from "lucide-react";
import { useI18n } from "../../i18n/i18n";

const formatBytes = (value: number) => {
  if (value >= 1024 ** 3) return `${(value / 1024 ** 3).toFixed(2)} GB`;
  if (value >= 1024 ** 2) return `${(value / 1024 ** 2).toFixed(1)} MB`;
  if (value >= 1024) return `${(value / 1024).toFixed(0)} KB`;
  return `${value} B`;
};

type SessionProps = {
  idle: boolean;
  showNIC: boolean;
  connections: number;
  sessionBytes: number;
  coreVersion: string;
  preview: boolean;
  telemetryUnavailable: boolean;
  onOpenConnections: () => void;
};

export function RuntimeStatusBar({ idle, showNIC, connections, sessionBytes, coreVersion, preview, telemetryUnavailable, onOpenConnections }: SessionProps) {
  const en = useI18n().locale === "en";
  const label = en ? "Active connections" : "活动连接";
  const count = telemetryUnavailable ? "—" : connections.toLocaleString(en ? "en" : "zh-CN");
  const empty = idle && !telemetryUnavailable && !connections && !sessionBytes;
  return (
    <Hint content={coreVersion && coreVersion !== "—" ? `Core ${coreVersion}` : undefined}>
      <div className="session-bar" role="group" aria-label={en ? "Session runtime status" : "会话运行状态"}>
        {!empty && <div className="session-volume">
          <span>{showNIC ? (en ? "Session via HypoMux" : "本次聚合流量") : (en ? "Session traffic" : "本次流量")}</span>
          <strong>{telemetryUnavailable ? "—" : formatBytes(sessionBytes)}</strong>
        </div>}
        <Button variant="ghost" size="sm" className="session-connections" aria-label={empty ? label : `${label} ${count}`} onPress={onOpenConnections}>
          <span>{label}</span>
          {!empty && <strong>{count}</strong>}
          <ArrowUpRight size={14} aria-hidden="true" />
        </Button>
        {preview && <span className="preview-indicator"><Info size={15} />{en ? "Demo data" : "模拟数据"}</span>}
      </div>
    </Hint>
  );
}

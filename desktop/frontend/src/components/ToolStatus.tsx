import { Chip, Tooltip } from "@heroui/react";
import type { ReactNode } from "react";

export function ToolStatus({ label, active, error, children }: {
  label: string;
  active: boolean;
  error?: string;
  children?: ReactNode;
}) {
  return (
    <div className="toolbox-tile-status" role={error ? "alert" : "status"}>
      <Tooltip delay={450} closeDelay={0}>
        <Tooltip.Trigger role="group" className="toolbox-status-text" aria-label={label}>
          <Chip size="sm" variant="soft" color={error ? "danger" : active ? "success" : "default"}>
            <span>{label}</span>
          </Chip>
        </Tooltip.Trigger>
        <Tooltip.Content>{error || label}</Tooltip.Content>
      </Tooltip>
      {children}
    </div>
  );
}

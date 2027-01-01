import { useState } from "react";
import { Button } from "@heroui/react";
import { useI18n } from "../../i18n/i18n";
import { serviceText } from "../../i18n/serviceText";
import { conciseDiagnosticMessage } from "../notifications/notificationMessage";

// Keep raw OS/Agent evidence accessible without making it the only instruction.
export function ServiceMessage({ message, fallback }: { message: string; fallback?: string }) {
  const { locale } = useI18n();
  const copy = serviceText(message, locale, fallback ?? "");
  if (copy === message) return <>{message}</>;
  return <>
    {copy || conciseDiagnosticMessage(message, locale)}{" "}
    <OriginalMessage key={message} message={message} />
  </>;
}

export function OriginalMessage({ message, code }: { message: string; code?: string }) {
  const [expanded, setExpanded] = useState(false);
  return <>
    <Button size="sm" variant="ghost" className="service-message-toggle" aria-expanded={expanded}
      onPress={() => setExpanded(value => !value)}>
      {expanded ? "Hide original" : "Show original"}{code && ` · ${code}`}
    </Button>
    {expanded && <span className="service-message-source" data-copyable>{message}</span>}
  </>;
}

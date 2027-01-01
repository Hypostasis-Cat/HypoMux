import { Alert, Button } from "@heroui/react";
import { useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { resolveNotificationErrorCode } from "./errorCodes";
import { NotificationDetails, type DiagnosticDetails } from "./NotificationDetails";
import { NoticeTransition } from "../ui/NoticeTransition";

// A failed read is page state, not a new notification on each poll. Keep a
// snapshot of the evidence while the user reads it, even if the next poll succeeds.
export function ServiceAlert({ title, message, source, status = "warning", retry, pending }: {
  title: string;
  message: string;
  source: string;
  status?: "danger" | "warning";
  retry?: () => void;
  pending?: boolean;
}) {
  const en = useI18n().locale === "en";
  const [details, setDetails] = useState<DiagnosticDetails | null>(null);
  const code = resolveNotificationErrorCode({ title, message, dedupeKey: source });
  return <>
    <NoticeTransition>
      {message && <Alert status={status} className="service-alert" role={status === "danger" ? "alert" : "status"}>
        <Alert.Indicator />
        <Alert.Content>
          <Alert.Title>{title}</Alert.Title>
          <Alert.Description data-copyable>{code}</Alert.Description>
        </Alert.Content>
        <Button size="sm" variant="ghost" onPress={() => setDetails({ title, message, code })}>
          {en ? "Details" : "详情"}
        </Button>
        {retry && <Button size="sm" variant="secondary" isPending={pending} onPress={retry}>
          {en ? "Retry" : "重试"}
        </Button>}
      </Alert>}
    </NoticeTransition>
    <NotificationDetails details={details} onClose={() => setDetails(null)} />
  </>;
}

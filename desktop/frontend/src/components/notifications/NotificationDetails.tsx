import { Button, Modal } from "@heroui/react";
import { memo } from "react";
import { useI18n } from "../../i18n/i18n";
import { DialogBackdrop } from "../ui/Surfaces";

export type DiagnosticDetails = { title: string; message: string; code?: string };

// HeroUI keeps the dialog mounted through its exit. Keep the text in place
// until the backdrop releases it, even if the service has already recovered.
const DetailsCopy = memo(function DetailsCopy({ details }: { details: DiagnosticDetails | null }) {
  const en = useI18n().locale === "en";
  if (!details) return null;
  return <>
    <Modal.Header><Modal.Heading>{details.title}</Modal.Heading></Modal.Header>
    <Modal.Body>
      <pre tabIndex={0} data-copyable role="region" aria-label={en ? "Details" : "详情"}>
        {details.code && details.code + "\n"}{details.message}
      </pre>
    </Modal.Body>
  </>;
}, (_, next) => !next.details);

export function NotificationDetails({ details, onClose, onClear }: {
  details: DiagnosticDetails | null;
  onClose: () => void;
  onClear?: () => void;
}) {
  const en = useI18n().locale === "en";
  return (
    <DialogBackdrop isOpen={!!details} onOpenChange={open => { if (!open) onClose(); }}>
      <Modal.Container size="lg" placement="center" scroll="inside">
        <Modal.Dialog className="notification-details">
          <DetailsCopy details={details} />
          <Modal.Footer>
            {onClear && <Button variant="ghost" onPress={() => { onClear(); onClose(); }}>
              {en ? "Clear all" : "清除全部"}
            </Button>}
            <Button variant="secondary" onPress={onClose}>{en ? "Close" : "关闭"}</Button>
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </DialogBackdrop>
  );
}

import "./confirm-action.css";
import { AlertDialog, Button, Spinner } from "@heroui/react";
import { memo, useId, type ReactNode } from "react";
import { Notice } from "./Notice";
import { ServiceMessage } from "./ServiceMessage";

type Props = {
  isOpen: boolean;
  title: string;
  children: ReactNode;
  confirmLabel: string;
  cancelLabel: string;
  onCancel: () => void;
  onConfirm: () => void;
  pending?: boolean;
  disabled?: boolean;
  error?: string;
  variant?: "danger" | "primary";
};

// The backdrop outlives the selection during its exit animation. Keep names
// and counts on screen until it unmounts, without freezing event handlers.
const DialogCopy = memo(function DialogCopy({ children }: { open: boolean; children: ReactNode }) {
  return <>{children}</>;
}, (_, next) => !next.open);

/** Give consequential actions a safe first focus and keep failures in the dialog. */
export function ConfirmAction({
  isOpen, title, children, confirmLabel, cancelLabel, onCancel, onConfirm,
  pending = false, disabled = false, error, variant = "danger",
}: Props) {
  const description = useId();
  return (
    <AlertDialog.Backdrop variant="blur" isOpen={isOpen} isKeyboardDismissDisabled={pending}
      onOpenChange={open => { if (!open && !pending) onCancel(); }}>
      <AlertDialog.Container placement="center">
        <AlertDialog.Dialog aria-describedby={description}>
          <DialogCopy open={isOpen}>
            <AlertDialog.Header>
              <AlertDialog.Icon status="warning" />
              <AlertDialog.Heading>{title}</AlertDialog.Heading>
            </AlertDialog.Header>
            <AlertDialog.Body id={description}>
              {children}
              <Notice visible={!!error} intent="error"><ServiceMessage message={error ?? ""} /></Notice>
            </AlertDialog.Body>
          </DialogCopy>
          <AlertDialog.Footer>
            <Button size="sm" variant="secondary" autoFocus isDisabled={pending} onPress={isOpen ? onCancel : undefined}>{cancelLabel}</Button>
            <Button className="confirm-action" size="sm" variant={variant} isDisabled={disabled && !pending}
              isPending={pending} onPress={isOpen && !pending ? onConfirm : undefined}>
              <DialogCopy open={isOpen}>
                <span>{confirmLabel}</span>
                {pending && <Spinner aria-hidden="true" size="sm" color="current" />}
              </DialogCopy>
            </Button>
          </AlertDialog.Footer>
        </AlertDialog.Dialog>
      </AlertDialog.Container>
    </AlertDialog.Backdrop>
  );
}

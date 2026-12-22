import { AlertDialog, Card, Modal } from "@heroui/react";
import type { ComponentProps, HTMLAttributes } from "react";

// Preserve the section or article landmark while HeroUI owns the card and its field context.
type PanelProps = HTMLAttributes<HTMLElement> & { as?: "section" | "article" | "aside" };
export function Panel({ as: Element = "section", className = "", children, ...props }: PanelProps) {
  return (
    <Card className={("hm-card " + className).trim()}
      render={cardProps => <Element {...cardProps} {...props} />}>
      {children}
    </Card>
  );
}

export function DialogBackdrop(props: ComponentProps<typeof Modal.Backdrop>) {
  return <Modal.Backdrop variant="blur" {...props} />;
}

export function ConfirmationBackdrop(props: ComponentProps<typeof AlertDialog.Backdrop>) {
  return <AlertDialog.Backdrop variant="blur" {...props} />;
}

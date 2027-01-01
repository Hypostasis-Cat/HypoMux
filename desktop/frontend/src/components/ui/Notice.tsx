import { Alert } from "@heroui/react";
import type { ReactNode } from "react";
import { NoticeTransition } from "./NoticeTransition";

type Props = {
  intent?: "success" | "info" | "warning" | "error";
  className?: string;
  copyable?: boolean;
  /** Use for conditional messages so the exit can finish before unmounting. */
  visible?: boolean;
  children: ReactNode;
};

export function Notice(props: Props) {
  const { intent = "info", className, children, visible, copyable } = props;
  const alert = (
    <Alert className={className} status={intent === "error" ? "danger" : intent === "info" ? "accent" : intent}
      role={intent === "error" ? "alert" : "status"}>
      <Alert.Indicator />
      <Alert.Content data-copyable={copyable || undefined}>{children}</Alert.Content>
    </Alert>
  );
  return "visible" in props ? <NoticeTransition>{visible && alert}</NoticeTransition> : alert;
}

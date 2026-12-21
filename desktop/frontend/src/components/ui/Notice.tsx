import { Alert } from "@heroui/react";
import type { ReactNode } from "react";

type Props = {
  intent?: "success" | "info" | "warning" | "error";
  className?: string;
  children: ReactNode;
};

export function Notice({ intent = "info", className, children }: Props) {
  return (
    <Alert className={className} status={intent === "error" ? "danger" : intent === "info" ? "accent" : intent}
      role={intent === "error" ? "alert" : "status"}>
      <Alert.Indicator />
      <Alert.Content>{children}</Alert.Content>
    </Alert>
  );
}

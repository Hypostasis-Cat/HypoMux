import { Button, Tooltip, type ButtonProps } from "@heroui/react";

/** One focus target for the caption and rail, with the full label on hover. */
export function ChromeButton({ title, placement, ...props }: ButtonProps & { title: string; placement?: "right" | "bottom" }) {
  return (
    <Tooltip delay={placement === "right" ? 340 : 500} closeDelay={0}>
      <Button variant="ghost" {...props} />
      <Tooltip.Content placement={placement}>{title}</Tooltip.Content>
    </Tooltip>
  );
}

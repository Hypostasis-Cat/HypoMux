import { Button, Tooltip, type ButtonProps } from "@heroui/react";

/** Match the tooltip, keyboard focus hint and accessible name. */
export function IconAction({ label, ...props }: ButtonProps & { label: string }) {
  return (
    <Tooltip delay={390} closeDelay={0}>
      <Button variant="ghost" size="sm" isIconOnly {...props} aria-label={label} />
      <Tooltip.Content>{label}</Tooltip.Content>
    </Tooltip>
  );
}

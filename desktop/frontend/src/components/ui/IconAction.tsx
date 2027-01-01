import { Button, ToggleButton, Tooltip, type ButtonProps, type ToggleButtonProps } from "@heroui/react";

/** Match the tooltip, keyboard focus hint and accessible name. */
export function IconAction({ label, ...props }: ButtonProps & { label: string }) {
  return (
    <Tooltip delay={390} closeDelay={0}>
      <Button variant="ghost" size="sm" isIconOnly {...props} aria-label={label} />
      <Tooltip.Content>{label}</Tooltip.Content>
    </Tooltip>
  );
}

export function IconToggle({ label, ...props }: ToggleButtonProps & { label: string }) {
  return (
    <Tooltip delay={390} closeDelay={0}>
      <ToggleButton variant="ghost" size="sm" isIconOnly {...props} aria-label={label} />
      <Tooltip.Content>{label}</Tooltip.Content>
    </Tooltip>
  );
}

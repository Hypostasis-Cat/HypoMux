import { Button, Kbd, Tooltip, type ButtonProps } from "@heroui/react";

/** One focus target for the caption and rail, with the full label on hover. */
export function ChromeButton({ title, placement, shortcut, ...props }: ButtonProps & { title: string; placement?: "right" | "bottom"; shortcut?: string }) {
  return (
    <Tooltip delay={placement === "right" ? 340 : 500} closeDelay={0}>
      <Button variant="ghost" {...props} />
      <Tooltip.Content placement={placement} className="chrome-tooltip">
        {title}
        {shortcut && <Kbd><Kbd.Content>Ctrl+{shortcut}</Kbd.Content></Kbd>}
      </Tooltip.Content>
    </Tooltip>
  );
}

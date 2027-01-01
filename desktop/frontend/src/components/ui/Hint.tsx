import { Tooltip } from "@heroui/react";
import { cloneElement, type HTMLAttributes, type ReactElement } from "react";

// Attach HeroUI's hover behaviour to the existing text or container. Preserve
// its semantics and tab order, especially inside buttons and virtual rows.
// For a standalone focusable control use Tooltip directly around the control.
export function Hint({ content, children }: {
  content?: string;
  children: ReactElement<HTMLAttributes<HTMLElement>>;
}) {
  return (
    <Tooltip delay={460} closeDelay={0} isDisabled={!content}>
      <Tooltip.Trigger render={props => cloneElement(children, {
        ...props,
        ...children.props,
        role: children.props.role,
        tabIndex: children.props.tabIndex,
        className: children.props.className,
      })} />
      <Tooltip.Content className="hm-hint">{content}</Tooltip.Content>
    </Tooltip>
  );
}

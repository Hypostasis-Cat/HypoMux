import { ToggleButton, ToggleButtonGroup, Tooltip } from "@heroui/react";
import { SelectionHighlight } from "./SelectionHighlight";
import { useId, type ReactNode } from "react";
import type { LucideIcon } from "lucide-react";

type Segment<T extends string> = { value: T; label: string; icon?: LucideIcon; tooltip?: ReactNode };

export function Segments<T extends string>({ label, value, items, onChange, disabled }: {
  label: string;
  value: T;
  items: readonly Segment<T>[];
  onChange: (value: T) => void;
  disabled?: boolean;
}) {
  const id = useId();
  return (
    <ToggleButtonGroup size="sm" className="hm-segments" aria-label={label}
      selectionMode="single" disallowEmptySelection selectedKeys={[value]} isDisabled={disabled}
      onSelectionChange={keys => {
        const next = items.find(item => keys.has(item.value));
        if (next) onChange(next.value);
      }}>
      {items.map(({ value: key, label, icon: Icon, tooltip }) => {
        const button = (
          <ToggleButton className="hm-segment" id={key} key={key} aria-label={label}>
            {key === value && <SelectionHighlight className="hm-segment-highlight" id={id} />}
            {Icon && <Icon size={16} aria-hidden="true" />}
            <span className="segment-label">{label}</span>
          </ToggleButton>
        );
        return tooltip || Icon ? (
          <Tooltip key={key} delay={390} closeDelay={0}>
            {button}
            <Tooltip.Content offset={tooltip ? 8 : undefined}>{tooltip ?? label}</Tooltip.Content>
          </Tooltip>
        ) : button;
      })}
    </ToggleButtonGroup>
  );
}

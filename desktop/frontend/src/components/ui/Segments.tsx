import { ToggleButton, ToggleButtonGroup } from "@heroui/react";
import { m } from "motion/react";
import { useId } from "react";
import type { LucideIcon } from "lucide-react";
import { springs } from "../../theme/motion";

type Segment<T extends string> = { value: T; label: string; icon?: LucideIcon };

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
      {items.map(({ value: key, label, icon: Icon }) => (
        <ToggleButton className="hm-segment" id={key} key={key} aria-label={label}>
          {key === value && <m.span className="hm-segment-highlight" layoutId={id} transition={springs.snappy} aria-hidden="true" />}
          {Icon && <Icon size={16} aria-hidden="true" />}
          <span className="segment-label">{label}</span>
        </ToggleButton>
      ))}
    </ToggleButtonGroup>
  );
}

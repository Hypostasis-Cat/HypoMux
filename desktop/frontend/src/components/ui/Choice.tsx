import { Description, Label, ListBox, Select } from "@heroui/react";
import type { ReactNode, Ref } from "react";

export type ChoiceItem = { id: string; label: string; description?: string; disabled?: boolean };
type Props = {
  label: string;
  items: readonly ChoiceItem[];
  value: string;
  onChange: (value: string) => void;
  className?: string;
  icon?: ReactNode;
  disabled?: boolean;
  invalid?: boolean;
  placeholder?: string;
  descriptionId?: string;
  caption?: string;
  hint?: string;
  selectedText?: string;
  triggerRef?: Ref<HTMLButtonElement>;
};

/** A single-selection list. Keep stable IDs separate from localized display text. */
export function Choice({ label, items, value, onChange, className = "", disabled, invalid, icon, placeholder, descriptionId, caption, hint, selectedText, triggerRef }: Props) {
  const current = items.find(item => item.id === value);
  return (
    <Select className={"hm-choice " + className} aria-label={caption === label ? undefined : label} aria-describedby={descriptionId}
      value={current?.id ?? null} isDisabled={disabled} isInvalid={invalid} placeholder={placeholder}
      onChange={key => { if (key != null) onChange(String(key)); }}>
      {caption && <Label>{caption}</Label>}
      <Select.Trigger ref={triggerRef}>
        {icon}
        <Select.Value>{({ isPlaceholder }) => isPlaceholder ? placeholder : selectedText ?? current?.label}</Select.Value>
        <Select.Indicator />
      </Select.Trigger>
      {hint && <Description>{hint}</Description>}
      <Select.Popover className="hm-choice-popover">
        <ListBox>
          {items.map(({ id, label, description, disabled }) => (
            <ListBox.Item key={id} id={id} textValue={label} aria-label={description ? label : undefined} isDisabled={disabled}>
              <div>
                <Label>{label}</Label>
                {description && <Description>{description}</Description>}
              </div>
              <ListBox.ItemIndicator />
            </ListBox.Item>
          ))}
        </ListBox>
      </Select.Popover>
    </Select>
  );
}

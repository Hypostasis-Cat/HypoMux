import { Label, Switch } from "@heroui/react";
import type { ReactNode } from "react";

type Props = {
  label: string;
  checked: boolean;
  onChange: (value: boolean) => void;
  disabled?: boolean;
  readOnly?: boolean;
  children?: ReactNode;
  descriptionId?: string;
  className?: string;
};

export function Toggle({ label, checked, disabled, readOnly, onChange, children, className, descriptionId }: Props) {
  return <Switch className={className} isSelected={checked} isDisabled={disabled} isReadOnly={readOnly}
    onChange={onChange} aria-label={label} aria-describedby={descriptionId}>
    <Switch.Content>
      <Switch.Control><Switch.Thumb /></Switch.Control>
      <Label className={children ? undefined : "visually-hidden"}>{children ?? label}</Label>
    </Switch.Content>
  </Switch>;
}

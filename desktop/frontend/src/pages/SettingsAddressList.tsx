import { Button, FieldError, Input, Label, TextField } from "@heroui/react";
import { IconAction } from "../components/ui/IconAction";
import { Plus, Trash2 } from "lucide-react";
import { useEffect, useId, useRef } from "react";
import { MAX_DNS_SERVERS } from "./dnsSettings";

export function SettingsAddressList({ values, label, addLabel, removeLabel, placeholder, emptyHint, errors, disabled, minimum = 0, type = "text", onChange }: {
  values: string[];
  label: string;
  addLabel: string;
  removeLabel: string;
  placeholder: string;
  emptyHint?: string;
  errors: string[];
  disabled: boolean;
  minimum?: number;
  type?: "text" | "url";
  onChange: (values: string[]) => void;
}) {
  const id = `dns-address-list-${useId()}`;
  const items = useRef<HTMLDivElement>(null);
  const addButton = useRef<HTMLButtonElement>(null);
  const nextFocus = useRef<number | null>(null);
  useEffect(() => {
    if (nextFocus.current === null) return;
    const input = items.current?.querySelectorAll("input")[Math.min(nextFocus.current, values.length - 1)];
    nextFocus.current = null;
    // Returning to a neighbouring input prevents a second Enter from
    // removing another address and keeps the keyboard inside this list.
    (input ?? addButton.current)?.focus();
  }, [values.length]);
  return <div className="settings-address-list">
    <div className="settings-address-items" ref={items}>
      {values.length === 0 && <div className="settings-address-empty">{emptyHint}</div>}
      {values.map((value, index) => <div className="settings-address-entry" key={`${id}-${index}`}>
        <TextField className="settings-address-fields" validationBehavior="aria" isInvalid={!!errors[index]}
          name={`${label.toLowerCase()}_server_${index + 1}`} type={type} value={value} isDisabled={disabled}
          onChange={next => onChange(values.map((current, position) => position === index ? next : current))}>
          <Label className="visually-hidden">{label} {index + 1}</Label>
          <div className="settings-address-controls">
            <span className="settings-address-number" aria-hidden="true">{index + 1}</span>
            <Input placeholder={placeholder} autoComplete="off" spellCheck={false} />
            <IconAction
              isDisabled={disabled || values.length <= minimum}
              onPress={() => { nextFocus.current = index; onChange(values.filter((_, position) => position !== index)); }}
              label={`${removeLabel} ${index + 1}`}
              variant="ghost"><Trash2 size={17} /></IconAction>
          </div>
          <FieldError className="settings-address-error" aria-live="polite">{errors[index]}</FieldError>
        </TextField>
      </div>)}
    </div>
    <div className="settings-address-footer">
      <Button
        ref={addButton}
        className="settings-address-add"
        isDisabled={disabled || values.length >= MAX_DNS_SERVERS}
        onPress={() => { nextFocus.current = values.length; onChange([...values, ""]); }}
        variant="secondary"
        size="sm"><Plus size={17} />{addLabel}</Button>
      <span className="settings-address-count" aria-label={`${label}: ${values.length} / ${MAX_DNS_SERVERS}`}>{values.length} / {MAX_DNS_SERVERS}</span>
    </div>
  </div>;
}

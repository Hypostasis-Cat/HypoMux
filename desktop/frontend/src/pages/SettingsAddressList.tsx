import { Hint } from "../components/ui/Hint";
import { Button, Chip, FieldError, Input, Label, TextField } from "@heroui/react";
import { IconAction } from "../components/ui/IconAction";
import { ChevronDown, ChevronUp, GripVertical, Plus, Trash2 } from "lucide-react";
import { useEffect, useId, useRef, useState } from "react";
import { useI18n } from "../i18n/i18n";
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
  const en = useI18n().locale === "en";
  const dragging = useRef<number | null>(null);
  const [target, setTarget] = useState<number | null>(null);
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
  }, [values]);
  const move = (from: number, to: number) => {
    if (disabled || from === to || from < 0 || from >= values.length || to < 0 || to >= values.length) return;
    const next = [...values];
    next.splice(to, 0, ...next.splice(from, 1));
    nextFocus.current = to;
    onChange(next);
  };
  const endDrag = () => {
    dragging.current = null;
    setTarget(null);
  };
  return <div className="settings-address-list">
    <div className="settings-address-items" ref={items}>
      {values.length === 0 && <div className="settings-address-empty">{emptyHint}</div>}
      {values.map((value, index) => <div className="settings-address-entry" key={`${id}-${index}`}
        data-drop={target === index || undefined}
        onDragOver={event => {
          if (disabled || dragging.current === null) return;
          event.preventDefault();
          event.dataTransfer.dropEffect = "move";
          setTarget(index);
        }}
        onDrop={event => {
          if (dragging.current === null) return;
          event.preventDefault();
          move(dragging.current, index);
          endDrag();
        }}>
        <TextField className="settings-address-fields" validationBehavior="aria" isInvalid={!!errors[index]}
          name={`${label.toLowerCase()}_server_${index + 1}`} type={type} value={value} isDisabled={disabled}
          onChange={next => onChange(values.map((current, position) => position === index ? next : current))}>
          <Label className="visually-hidden">{label} {index + 1}</Label>
          <div className="settings-address-controls">
            {values.length > 1 && <Hint content={en ? "Drag to change priority" : "拖动调整优先级"}>
              <span className="dns-grip" aria-hidden="true" draggable={!disabled}
                onDragStart={event => {
                  dragging.current = index;
                  event.dataTransfer.effectAllowed = "move";
                  event.dataTransfer.setData("application/x-hypomux-dns-index", String(index));
                }}
                onDragEnd={endDrag}><GripVertical size={15} /></span>
            </Hint>}
            <span className="settings-address-number" aria-hidden="true">{index + 1}</span>
            <Input placeholder={placeholder} autoComplete="off" spellCheck={false} />
            {values.length > 1 && <>
              <IconAction label={en ? `Move ${label} ${index + 1} up` : `上移 ${label} ${index + 1}`}
                isDisabled={disabled || index === 0} onPress={() => move(index, index - 1)}><ChevronUp size={17} /></IconAction>
              <IconAction label={en ? `Move ${label} ${index + 1} down` : `下移 ${label} ${index + 1}`}
                isDisabled={disabled || index === values.length - 1} onPress={() => move(index, index + 1)}><ChevronDown size={17} /></IconAction>
            </>}
            <IconAction className="dns-remove"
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
      <Chip size="sm" variant="soft" className="settings-address-count" aria-label={`${label}: ${values.length} / ${MAX_DNS_SERVERS}`}>{values.length} / {MAX_DNS_SERVERS}</Chip>
    </div>
  </div>;
}

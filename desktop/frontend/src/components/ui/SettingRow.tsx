import "../../pages/preferences/preferences.css";
import { Choice } from "./Choice";
import { Toggle } from "./Toggle";
import { createContext, useContext, useId, type ReactNode } from "react";

type Field = { title: string; descriptionId: string };
const Label = createContext<Field | null>(null);

export function SettingRow({ title, description, children, danger, copyable, icon }: {
  title: string;
  description: ReactNode;
  icon?: ReactNode;
  children: ReactNode;
  danger?: boolean;
  copyable?: boolean;
}) {
  const labelId = useId();
  const descriptionId = useId();
  return (
    <div className="preference" data-danger={danger} role="group" aria-labelledby={labelId} aria-describedby={descriptionId}>
      {icon && <span className="pref-icon" aria-hidden="true">{icon}</span>}
      <div className="pref-copy">
        <strong id={labelId}>{title}</strong>
        <p id={descriptionId} data-copyable={copyable || undefined}>{description}</p>
      </div>
      <Label.Provider value={{ title, descriptionId }}>
        <div className="pref-value">{children}</div>
      </Label.Provider>
    </div>
  );
}

export function SettingSwitch({ checked, disabled, onChange }: {
  checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void;
}) {
  const field = useContext(Label);
  return <Toggle label={field?.title ?? ""} descriptionId={field?.descriptionId}
    checked={checked} disabled={disabled} onChange={onChange} />;
}

export function SettingDropdown({
  value,
  options,
  disabled,
  onChange,
}: {
  value: string;
  options: Array<{ value: string; label: string }>;
  disabled?: boolean;
  onChange: (value: string) => void;
}) {
  const field = useContext(Label);
  return (
    <Choice className="settings-dropdown" label={field?.title ?? ""} descriptionId={field?.descriptionId}
      items={options.map(({ value: id, label }) => ({ id, label }))} value={value} placeholder={value}
      disabled={disabled} onChange={onChange} />
  );
}

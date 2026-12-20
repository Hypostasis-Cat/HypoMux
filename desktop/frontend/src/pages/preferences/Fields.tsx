import { Dropdown, Option, Slider, TabList } from "@fluentui/react-components";
import { createContext, useContext, useId, type ReactNode } from "react";

type Field = { labelId: string; descriptionId: string };
const Label = createContext<Field | null>(null);

export function SettingGroup({ title, children }: { title: string; children: ReactNode }) {
  const heading = useId();
  return (
    <section className="pref-section" aria-labelledby={heading}>
      <h2 id={heading}>{title}</h2>
      <div className="pref-list">{children}</div>
    </section>
  );
}

export function SettingRow({ title, description, children, danger }: {
  title: string;
  description: string;
  children: ReactNode;
  danger?: boolean;
}) {
  const labelId = useId();
  const descriptionId = useId();
  return (
    <div className="preference" data-danger={danger} role="group" aria-labelledby={labelId} aria-describedby={descriptionId}>
      <div className="pref-copy">
        <strong id={labelId}>{title}</strong>
        <p id={descriptionId}>{description}</p>
      </div>
      <Label.Provider value={{ labelId, descriptionId }}>
        <div className="pref-value">{children}</div>
      </Label.Provider>
    </div>
  );
}

export function SettingSwitch({ checked, disabled, onChange }: {
  checked: boolean; disabled?: boolean; onChange: (checked: boolean) => void;
}) {
  const field = useContext(Label);
  return (
    <input type="checkbox" role="switch" className="pref-switch" aria-labelledby={field?.labelId}
      aria-describedby={field?.descriptionId} checked={checked} disabled={disabled}
      onChange={e => onChange(e.currentTarget.checked)} />
  );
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
  const accessible = useContext(Label);
  const selected = options.find((option) => option.value === value);
  return (
    <Dropdown
      className="settings-dropdown"
      value={selected?.label ?? value}
      selectedOptions={[value]}
      disabled={disabled}
      aria-labelledby={accessible?.labelId}
      aria-describedby={accessible?.descriptionId}
      onOptionSelect={(_, data) => data.optionValue && onChange(data.optionValue)}
    >
      {options.map((option) => (
        <Option key={option.value} value={option.value}>{option.label}</Option>
      ))}
    </Dropdown>
  );
}
export function SettingSlider({
  min,
  max,
  value,
  disabled,
  valueText,
  onChange,
}: {
  min: number;
  max: number;
  value: number;
  disabled?: boolean;
  valueText: string;
  onChange: (value: number) => void;
}) {
  const accessible = useContext(Label);
  return (
    <Slider
      min={min}
      max={max}
      value={value}
      disabled={disabled}
      aria-labelledby={accessible?.labelId}
      aria-describedby={accessible?.descriptionId}
      aria-valuetext={valueText}
      onChange={(_, data) => onChange(data.value)}
    />
  );
}

export function SettingTabs({
  selectedValue,
  onChange,
  children,
}: {
  selectedValue: string;
  onChange: (value: string) => void;
  children: ReactNode;
}) {
  const accessible = useContext(Label);
  return (
    <TabList
      className="settings-theme-options"
      size="small"
      selectedValue={selectedValue}
      aria-labelledby={accessible?.labelId}
      aria-describedby={accessible?.descriptionId}
      onTabSelect={(_, data) => onChange(String(data.value))}
    >
      {children}
    </TabList>
  );
}

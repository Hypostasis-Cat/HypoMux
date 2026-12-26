import { useId, type ReactNode } from "react";
import { Panel } from "../../components/ui/Surfaces";
export { SettingRow, SettingSwitch, SettingDropdown } from "../../components/ui/SettingRow";

export function SettingGroup({ title, children }: { title: string; children: ReactNode }) {
  const heading = useId();
  return (
    <section className="pref-section" aria-labelledby={heading}>
      <h2 id={heading}>{title}</h2>
      <Panel className="pref-list">{children}</Panel>
    </section>
  );
}

import { Tabs } from "@heroui/react";
import { useEffect, useState } from "react";
import { useTabReveal } from "../components/ui/useTabReveal";

const categories = ["general", "appearance", "network", "advanced", "configuration"] as const;
export type SettingsCategory = typeof categories[number];
type Translate = (zh: string, en: string) => string;

export function settingsCategories(text: Translate) {
  return [
    { id: "general", label: text("常规", "General") },
    { id: "appearance", label: text("外观", "Appearance") },
    { id: "network", label: text("网络与 DNS", "Network & DNS") },
    { id: "advanced", label: text("高级网络", "Advanced Network") },
    { id: "configuration", label: text("配置文件", "Configuration") },
  ] satisfies Array<{ id: SettingsCategory; label: string }>;
}

function readCategory(): SettingsCategory {
  const requested = new URLSearchParams(window.location.search).get("settingsCategory");
  return categories.includes(requested as SettingsCategory) ? requested as SettingsCategory : "general";
}

export function useSettingsCategory() {
  const [category, setCategory] = useState(readCategory);
  useEffect(() => {
    const restore = () => setCategory(readCategory());
    window.addEventListener("popstate", restore);
    return () => window.removeEventListener("popstate", restore);
  }, []);
  const selectCategory = (next: SettingsCategory) => {
    if (next === category) return;
    const url = new URL(window.location.href);
    url.searchParams.set("settingsCategory", next);
    window.history.pushState(null, "", url);
    setCategory(next);
  };
  return [category, selectCategory] as const;
}

export function SettingsNavigation({ category, onSelect, networkDirty, text, children }: {
  category: SettingsCategory;
  onSelect: (category: SettingsCategory) => void;
  networkDirty: boolean;
  text: Translate;
  children: React.ReactNode;
}) {
  const content = useTabReveal(categories.indexOf(category));
  return (
    <Tabs className="settings-tabs" selectedKey={category}
      onSelectionChange={key => onSelect(key as SettingsCategory)}>
      <header className="settings-heading">
        <h1>{text("设置", "Settings")}</h1>
        <Tabs.ListContainer>
          <Tabs.List aria-label={text("设置分类", "Settings categories")}>
            {settingsCategories(text).map(({ id, label }) => (
              <Tabs.Tab key={id} id={id} aria-label={label}>
                {label}
                {id === "network" && networkDirty && <i title={text("有未保存的更改", "Unsaved changes")} />}
                <Tabs.Indicator />
              </Tabs.Tab>
            ))}
          </Tabs.List>
        </Tabs.ListContainer>
      </header>
      <Tabs.Panel className="settings-category-panel" id={category}>
        <div className="preference-content" ref={content} key={category}>{children}</div>
      </Tabs.Panel>
    </Tabs>
  );
}

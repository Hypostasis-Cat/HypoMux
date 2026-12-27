import { Tabs } from "@heroui/react";
import { useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";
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

export function SettingsNavigation({ category, onSelect, generalRequest = 0, networkDirty, text, children }: {
  category: SettingsCategory;
  onSelect: (category: SettingsCategory) => void;
  generalRequest?: number;
  networkDirty: boolean;
  text: Translate;
  children: React.ReactNode;
}) {
  const content = useTabReveal(categories.indexOf(category));
  const active = usePageActive();
  const lastRequest = useRef(0);
  const heading = useRef<HTMLHeadingElement>(null);
  const panel = useRef<HTMLDivElement>(null);
  const dirtyId = useId();
  const dirtyLabel = text("有未保存的更改", "Unsaved changes");
  const categoryLabel = text("设置分类", "Settings categories");

  // Home can link to General even when a different category is retained.
  // Ordinary returns to Settings should keep the user's tab and scroll position.
  useLayoutEffect(() => {
    if (!active || generalRequest <= 0 || generalRequest === lastRequest.current) return;
    lastRequest.current = generalRequest;
    onSelect("general");
    heading.current?.focus({ preventScroll: true });
  }, [active, generalRequest, onSelect]);
  useLayoutEffect(() => {
    if (panel.current) panel.current.scrollTop = 0;
  }, [category, generalRequest]);

  return (
    <Tabs className="settings-tabs" selectedKey={category}
      onSelectionChange={key => onSelect(key as SettingsCategory)}>
      <PageHeader title={text("设置", "Settings")} titleRef={heading} titleFocusable
        segments={<nav className="page-tabs" aria-label={categoryLabel}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={categoryLabel}>
              {settingsCategories(text).map(({ id, label }) => {
                const dirty = id === "network" && networkDirty;
                return (
                  <Tabs.Tab key={id} id={id} aria-label={label} aria-describedby={dirty ? dirtyId : undefined}>
                    {label}
                    {dirty && <span className="tab-draft-dot" aria-hidden="true" />}
                    <Tabs.Indicator />
                  </Tabs.Tab>
                );
              })}
            </Tabs.List>
          </Tabs.ListContainer>
          {networkDirty && <span id={dirtyId} hidden>{dirtyLabel}</span>}
        </nav>}
      />
      <Tabs.Panel ref={panel} className="settings-category-panel" id={category}>
        <div className="preference-content" ref={content} key={category}>{children}</div>
      </Tabs.Panel>
    </Tabs>
  );
}

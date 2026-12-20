import { Document20Regular, Globe20Regular, PaintBrush20Regular, Settings20Regular, Shield20Regular } from "@fluentui/react-icons";
import { useEffect, useState } from "react";

const categories = ["general", "appearance", "network", "advanced", "configuration"] as const;
export type SettingsCategory = typeof categories[number];
type Translate = (zh: string, en: string) => string;

export function settingsCategories(text: Translate) {
  return [
    { id: "general", label: text("常规", "General"), description: text("语言、窗口与启动", "Language, window & startup"), icon: <Settings20Regular /> },
    { id: "appearance", label: text("外观", "Appearance"), description: text("主题、背景与动效", "Theme, background & motion"), icon: <PaintBrush20Regular /> },
    { id: "network", label: text("网络与 DNS", "Network & DNS"), description: text("代理端口与解析服务", "Proxy ports & resolvers"), icon: <Globe20Regular /> },
    { id: "advanced", label: text("高级网络", "Advanced Network"), description: text("TUN、路由与兼容性", "TUN, routing & compatibility"), icon: <Shield20Regular /> },
    { id: "configuration", label: text("配置文件", "Configuration"), description: text("存储位置与旧版迁移", "Location & legacy migration"), icon: <Document20Regular /> },
  ] satisfies Array<{ id: SettingsCategory; label: string; description: string; icon: React.ReactNode }>;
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

export function SettingsNavigation({ category, onSelect, networkDirty, text }: {
  category: SettingsCategory;
  onSelect: (category: SettingsCategory) => void;
  networkDirty: boolean;
  text: Translate;
}) {
  const items = settingsCategories(text);
  return (
    <nav className="preference-tabs" role="tablist" aria-label={text("设置分类", "Settings categories")}>
      {items.map(({ id, label, description, icon }, index) => (
        <button type="button" key={id} id={`settings-tab-${id}`} role="tab"
          aria-label={label} aria-controls="settings-category-panel" aria-selected={category === id}
          tabIndex={category === id ? 0 : -1} title={description} onClick={() => onSelect(id)}
          onKeyDown={event => {
            if (event.altKey || event.metaKey || event.ctrlKey || event.shiftKey) return;
            const positions: Record<string, number> = {
              ArrowLeft: index - 1, ArrowRight: index + 1, Home: 0, End: items.length - 1,
            };
            if (!Object.prototype.hasOwnProperty.call(positions, event.key)) return;
            event.preventDefault();
            const next = items[(positions[event.key] + items.length) % items.length].id;
            document.getElementById(`settings-tab-${next}`)?.focus();
            onSelect(next);
          }}>
          {icon}
          <span>{label}</span>
          {id === "network" && networkDirty && <i title={text("有未保存的更改", "Unsaved changes")} />}
        </button>
      ))}
    </nav>
  );
}

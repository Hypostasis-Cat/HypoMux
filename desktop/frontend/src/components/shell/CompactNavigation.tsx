import { useEffect, type CSSProperties } from "react";
import { Settings24Regular, WeatherMoon20Regular, WeatherSunny20Regular } from "@fluentui/react-icons";
import { useI18n } from "../../i18n/i18n";
import { useAppearance } from "../../theme/appearance.store";
import { ProductMark } from "./ProductMark";

export type AppPage = "home" | "tools" | "routing" | "health" | "connections" | "settings" | "blocked-domains" | "about" | "appearance";
type Navigate = (id: AppPage) => void;
const colours = ["#087af9", "#14b76c", "#8554f6", "#ff9014", "#f44560"];
const pages = [
  ["home", "网络聚合", "Aggregate", "M2.5 7 12 2l9.5 5-9.5 5z M2.5 12 12 17l9.5-5 M2.5 17l9.5 5 9.5-5"],
  ["connections", "活动连接", "Connections", "M10 8l3.1-3.1a4.4 4.4 0 1 1 6.2 6.2L16 14M14 16l-3.2 3.2a4.4 4.4 0 1 1-6.2-6.2L8 10M8.8 15.2l6.4-6.4"],
  ["routing", "分流规则", "Routing", "M4 17V7m0 3c0 4 3 5 8 5s7-2 7-6V7 M1.6 4.6a2.4 2.4 0 1 0 4.8 0 2.4 2.4 0 0 0-4.8 0M16.6 4.6a2.4 2.4 0 1 0 4.8 0 2.4 2.4 0 0 0-4.8 0M1.6 19a2.4 2.4 0 1 0 4.8 0 2.4 2.4 0 0 0-4.8 0"],
  ["tools", "工具箱", "Tools", "M8 7V5q0-2 2-2h4q2 0 2 2v2M5 7h14q3 0 3 3v8q0 3-3 3H5q-3 0-3-3v-8q0-3 3-3Zm-3 6h20M8 12v3m8-3v3"],
  ["health", "网络诊断", "Diagnostics", "M2 12h4l3.2-8 5.1 16 3-8H22"],
] as const;

export function windowCaption(page: AppPage, en: boolean) {
  const destination = pages.find(([id]) => id === page);
  if (destination) return destination[en ? 2 : 1];
  if (page === "about") return en ? "About HypoMux" : "关于 HypoMux";
  if (page === "appearance") return "Appearance Lab";
  if (page === "blocked-domains") return en ? "Blocked domains" : "已阻止的域名";
  return en ? "Settings" : "设置";
}

export function CompactNavigation({ page, onPageChange }: { page: AppPage; onPageChange: Navigate }) {
  const en = useI18n().locale === "en";
  const { resolvedMode, update } = useAppearance();
  const dark = resolvedMode === "dark";
  const appearance = dark ? (en ? "Switch to light mode" : "切换到浅色模式") : (en ? "Switch to dark mode" : "切换到深色模式");
  const about = en ? "About HypoMux" : "关于 HypoMux";
  const settings = en ? "Settings" : "设置";
  const selected = pages.findIndex(([id]) => id === page);
  useEffect(() => {
    const jump = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey || !(event.ctrlKey || event.metaKey) ||
        document.querySelector('[aria-modal="true"], dialog[open]')) return;
      const id = event.key === "," ? "settings" : pages[Number(event.key) - 1]?.[0];
      if (id) {
        event.preventDefault();
        onPageChange(id);
      }
    };
    window.addEventListener("keydown", jump);
    return () => window.removeEventListener("keydown", jump);
  }, [onPageChange]);

  return (
    <nav id="sidebar" className="compact-navigation" aria-label={en ? "Main navigation" : "主导航"}
      onKeyDown={event => {
        if (event.altKey || event.ctrlKey || event.metaKey || !["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
        const items = Array.from(event.currentTarget.querySelectorAll("button"));
        const index = items.indexOf(event.target as HTMLButtonElement);
        if (index < 0) return;
        const step = ["ArrowDown", "ArrowRight"].includes(event.key) ? 1 : -1;
        const destination = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : (index + step + items.length) % items.length;
        event.preventDefault();
        items[destination]?.focus();
      }}>
      <button className="app-identity" aria-label={about} title={about} onClick={() => onPageChange("about")}>
        <ProductMark /><strong>HypoMux</strong>
      </button>
      <div className="nav-track">
        <span aria-hidden="true" className="nav-lens" style={{
          transform: `translateY(calc(${Math.max(0, selected)} * var(--nav-pitch) + ${selected < 3 ? 1 : 2} * var(--nav-gap)))`,
          opacity: selected < 0 ? 0 : 1,
        }}/>
        {[pages.slice(0, 3), pages.slice(3)].map((section, index) => (
          <div className="nav-section" key={index}>
            <span>{index === 0 ? (en ? "Network" : "网络") : (en ? "Utilities" : "实用工具")}</span>
            {section.map(([id, zh, english, path], i) => {
              const label = en ? english : zh;
              const offset = index === 0 ? i : i + 3;
              return (
                <button key={id} className="nav-destination" title={`${label}   Ctrl+${offset + 1}`}
                  aria-label={label} aria-keyshortcuts={`Control+${offset + 1}`}
                  aria-current={offset === selected ? "page" : undefined} onClick={() => onPageChange(id)}>
                  <i className="nav-symbol" style={{ "--tint": colours[offset] } as CSSProperties}>
                    <svg aria-hidden="true" viewBox="0 0 24 24"><path d={path} /></svg>
                  </i>
                  <span>{label}</span>
                </button>
              );
            })}
          </div>
        ))}
      </div>
      <div className="nav-utilities">
        <button className="sidebar-settings" title={settings + "   Ctrl+,"} aria-label={settings} aria-keyshortcuts="Control+,"
          aria-current={page === "settings" || page === "blocked-domains" ? "page" : undefined}
          onClick={() => onPageChange("settings")}><i className="nav-symbol"><Settings24Regular /></i><span>{settings}</span></button>
        <button className="sidebar-theme" title={appearance} aria-label={appearance}
          onClick={() => update({ mode: dark ? "light" : "dark" })}>
          {dark ? <WeatherSunny20Regular /> : <WeatherMoon20Regular />}
        </button>
        {import.meta.env.DEV && new URLSearchParams(location.search).has("lab") &&
          <button title="Appearance Lab" onClick={() => onPageChange("appearance")}>Lab</button>}
      </div>
    </nav>
  );
}

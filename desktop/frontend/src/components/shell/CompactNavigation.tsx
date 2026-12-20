import { Settings24Regular, WeatherMoon20Regular, WeatherSunny20Regular } from "@fluentui/react-icons";
import { useEffect } from "react";
import { useI18n } from "../../i18n/i18n";
import { useAppearance } from "../../theme/appearance.store";

export type AppPage = "home" | "tools" | "routing" | "health" | "connections" | "settings" | "blocked-domains" | "about" | "appearance";

const destinations = [
  { id: "home", zh: "聚合", en: "Aggregate", path: "M3 7l9-5 9 5-9 5zM3 12l9 5 9-5M3 17l9 5 9-5" },
  { id: "connections", zh: "连接", en: "Connections", path: "M10 7l2.7-2.7a5 5 0 0 1 7 7L17 14m-3 3-2.7 2.7a5 5 0 0 1-7-7L7 10m1.5 5.5 7-7" },
  { id: "routing", zh: "分流", en: "Routing", path: "M14.6 5a2.6 2.6 0 1 1-5.2 0 2.6 2.6 0 0 1 5.2 0ZM12 7.6V10m0 0-6.1 6.2M12 10l6.1 6.2M7 18.7a2.6 2.6 0 1 1-5.2 0 2.6 2.6 0 0 1 5.2 0Zm15.2 0a2.6 2.6 0 1 1-5.2 0 2.6 2.6 0 0 1 5.2 0Z" },
  { id: "tools", zh: "工具", en: "Tools", path: "M8.5 7V5a2 2 0 0 1 2-2h3a2 2 0 0 1 2 2v2M5 7h14a3 3 0 0 1 3 3v7a3 3 0 0 1-3 3H5a3 3 0 0 1-3-3v-7a3 3 0 0 1 3-3Zm-3 5h20M8 11v3m8-3v3" },
] as const;

export function CompactNavigation({ page, onPageChange }: { page: AppPage; onPageChange: (page: AppPage) => void }) {
  const english = useI18n().locale === "en";
  const { resolvedMode, update } = useAppearance();
  const dark = resolvedMode === "dark";
  const themeLabel = dark ? (english ? "Switch to light mode" : "切换到浅色模式") : (english ? "Switch to dark mode" : "切换到深色模式");
  const active = destinations.findIndex(item => item.id === page);
  const health = english ? "Diagnostics" : "网络诊断";
  const settings = english ? "Settings" : "设置";
  useEffect(() => {
    const key = (e: KeyboardEvent) => {
      if (e.defaultPrevented || e.isComposing || !(e.metaKey || e.ctrlKey) || e.altKey || e.shiftKey ||
        document.querySelector('[aria-modal="true"], dialog[open]')) return;
      const id = e.key === "," ? "settings" : destinations[Number(e.key) - 1]?.id;
      if (!id) return;
      e.preventDefault();
      onPageChange(id);
    };
    window.addEventListener("keydown", key);
    return () => window.removeEventListener("keydown", key);
  }, [onPageChange]);

  return (
    <nav className="compact-navigation" aria-label={english ? "Main navigation" : "主导航"}
      onKeyDown={event => {
        if (!["ArrowRight", "ArrowLeft", "ArrowDown", "ArrowUp", "Home", "End"].includes(event.key)) return;
        const buttons = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>("button"));
        const current = buttons.indexOf(event.target as HTMLButtonElement);
        if (current < 0) return;
        event.preventDefault();
        const step = ["ArrowRight", "ArrowDown"].includes(event.key) ? 1 : -1;
        const next = event.key === "Home" ? 0 : event.key === "End" ? buttons.length - 1 : (current + step + buttons.length) % buttons.length;
        buttons[next]?.focus();
      }}>
      <div className="nav-track" data-no-window-drag="">
        <span className="nav-lens" aria-hidden="true" style={{
          transform: `translateX(${Math.max(0, active) * 100}%)`, opacity: active < 0 ? 0 : 1,
        }} />
        {destinations.map(({ id, zh, en, path }, i) => {
          const label = english ? en : zh;
          return (
            <button key={id} className="nav-destination" aria-label={label}
              aria-keyshortcuts={`Control+${i+1}`} title={`${label}  Ctrl+${i+1}`}
              aria-current={i === active ? "page" : undefined} onClick={() => onPageChange(id)}>
              <svg viewBox="0 0 24 24" aria-hidden="true"><path d={path} /></svg>
              <span>{label}</span>
            </button>
          );
        })}
      </div>
      <div className="nav-utilities" data-no-window-drag="">
        <button title={health} aria-label={health} aria-current={page === "health" ? "page" : undefined} onClick={() => onPageChange("health")}>
          <svg viewBox="0 0 24 24" aria-hidden="true"><path d="M2 12h4l3.2-8 5.1 16 3-8H22" /></svg>
        </button>
        <button title={themeLabel} aria-label={themeLabel} onClick={() => update({ mode: dark ? "light" : "dark" })}>
          {dark ? <WeatherSunny20Regular /> : <WeatherMoon20Regular />}
        </button>
        <button title={settings + "  Ctrl+,"} aria-label={settings} aria-keyshortcuts="Control+,"
          aria-current={page === "settings" || page === "blocked-domains" ? "page" : undefined}
          onClick={() => onPageChange("settings")}><Settings24Regular /></button>
        {import.meta.env.DEV && new URLSearchParams(location.search).has("lab") &&
          <button title="Appearance Lab" onClick={() => onPageChange("appearance")}>Lab</button>}
      </div>
    </nav>
  );
}

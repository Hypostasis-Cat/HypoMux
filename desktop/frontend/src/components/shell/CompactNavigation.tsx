import { Kbd, ToggleButton, ToggleButtonGroup, Tooltip } from "@heroui/react";
import { Activity, Gauge, Info, Layers, LayoutGrid, Monitor, Moon, Settings2, SlidersHorizontal, Sun, Waypoints, type LucideIcon } from "lucide-react";
import { SelectionHighlight } from "../ui/SelectionHighlight";
import { memo, useEffect, useId } from "react";
import { useI18n } from "../../i18n/i18n";
import { useAppearance } from "../../theme/appearance.store";
import { ChromeButton } from "./ChromeButton";
import { overlayOwnsKeyboard } from "./useListShortcuts";

export type AppPage = "home" | "policy" | "tools" | "routing" | "health" | "connections" | "settings" | "blocked-domains" | "about" | "appearance";

type Destination = readonly [id: AppPage, zh: string, english: string, icon: LucideIcon, shortcut: string];
const workspace: readonly Destination[] = [
  ["home", "网络聚合", "Aggregate", Layers, "1"],
  ["policy", "聚合策略", "Policies", SlidersHorizontal, "7"],
  ["connections", "活动连接", "Connections", Activity, "2"],
  ["routing", "分流规则", "Routing", Waypoints, "3"],
];
const utilities: readonly Destination[] = [
  ["tools", "工具箱", "Tools", LayoutGrid, "4"],
  ["health", "网络诊断", "Diagnostics", Gauge, "5"],
];
const application: readonly Destination[] = [
  ["settings", "设置", "Settings", Settings2, ","],
  ["about", "关于", "About", Info, "6"],
];
const destinations = [...workspace, ...utilities, ...application];

function ThemeControl({ collapsed }: { collapsed: boolean }) {
  const { settings, resolvedMode, update } = useAppearance();
  const en = useI18n().locale === "en";
  const id = useId();
  const dark = resolvedMode === "dark";
  const lightLabel = en ? "Switch to light mode" : "切换到浅色模式";
  const darkLabel = en ? "Switch to dark mode" : "切换到深色模式";
  const choices = [
    ["light", lightLabel, Sun],
    ["system", en ? "Use system theme" : "跟随系统主题", Monitor],
    ["dark", darkLabel, Moon],
  ] as const;
  const selected = settings?.mode ?? resolvedMode;

  const label = dark ? lightLabel : darkLabel;
  return (
    <div className="nav-theme-slot">
      <div className="nav-theme-quick" inert={!collapsed}>
        <ChromeButton className="nav-destination nav-theme-toggle" title={label} aria-label={label} placement="right"
          onPress={() => update({ mode: dark ? "light" : "dark" })}>
          {dark ? <Sun size={19} /> : <Moon size={19} />}
        </ChromeButton>
      </div>
      <div className="nav-theme-options" inert={collapsed}>
        <ToggleButtonGroup className="nav-themes" selectionMode="single" disallowEmptySelection
          aria-label={en ? "Quick theme switch" : "快速切换主题"} selectedKeys={[selected]}
          onSelectionChange={keys => {
            const next = choices.find(([key]) => keys.has(key));
            if (next) update({ mode: next[0] });
          }}>
          {choices.map(([key, label, Icon]) => (
            <Tooltip key={key} delay={340} closeDelay={0}>
              <ToggleButton id={key} isIconOnly aria-label={label} className="nav-theme">
                {selected === key && <SelectionHighlight className="nav-theme-indicator" id={id} />}
                <Icon size={17} aria-hidden="true" />
              </ToggleButton>
              <Tooltip.Content>{label}</Tooltip.Content>
            </Tooltip>
          ))}
        </ToggleButtonGroup>
      </div>
    </div>
  );
}

type NavigationProps = {
  page: AppPage;
  collapsed?: boolean;
  onPageChange: (id: AppPage) => void;
};

// Opening a label does not change a destination, its tooltip or key binding.
const NavGroup = memo(function NavGroup({ items, caption, current, markerId, onPageChange }: {
  items: readonly Destination[];
  caption?: string;
  current: AppPage;
  markerId: string;
  onPageChange: NavigationProps["onPageChange"];
}) {
  const en = useI18n().locale === "en";
  const marker = (
    <SelectionHighlight className="nav-lens" id={markerId} destination={current} />
  );

  function destination([id, zh, english, Icon, shortcut]: Destination) {
    const label = en ? english : zh;
    return (
      <ChromeButton key={id} className="nav-destination" placement="right" title={label} shortcut={shortcut}
        aria-label={label} aria-keyshortcuts={"Control+" + shortcut}
        aria-current={current === id ? "page" : undefined} onPress={() => onPageChange(id)}>
        {current === id && marker}
        <Icon size={20} aria-hidden="true" />
        <span className="nav-name">{label}</span>
        <Kbd className="nav-shortcut" variant="light" aria-hidden="true"><Kbd.Content>Ctrl+{shortcut}</Kbd.Content></Kbd>
      </ChromeButton>
    );
  }

  return (
    <div className="nav-track">
      {caption && <span className="nav-caption">{caption}</span>}
      {items.map(destination)}
    </div>
  );
});

export function CompactNavigation({ page, onPageChange, collapsed = false }: NavigationProps) {
  const en = useI18n().locale === "en";
  const current = page === "blocked-domains" || page === "appearance" ? "settings" : page;
  const markerId = useId();
  const group = { current, markerId, onPageChange };

  useEffect(() => {
    const jump = (event: KeyboardEvent) => {
      if (event.defaultPrevented || event.isComposing || event.keyCode === 229 || event.altKey || event.shiftKey ||
        !(event.ctrlKey || event.metaKey)) return;
      const id = destinations.find(item => item[4] === event.key)?.[0];
      if (id && !overlayOwnsKeyboard()) {
        event.preventDefault();
        onPageChange(id);
      }
    };
    window.addEventListener("keydown", jump);
    return () => window.removeEventListener("keydown", jump);
  }, [onPageChange]);

  return (
    <nav id="sidebar" className="compact-navigation" lang={en ? "en" : "zh-CN"} aria-label={en ? "Main navigation" : "主导航"}
      onKeyDown={event => {
        if (event.defaultPrevented || event.altKey || event.ctrlKey || event.metaKey ||
          !["ArrowUp", "ArrowDown", "ArrowLeft", "ArrowRight", "Home", "End"].includes(event.key)) return;
        const items = Array.from(event.currentTarget.querySelectorAll<HTMLButtonElement>(".nav-destination:not([inert] *)"));
        const index = items.indexOf(event.target as HTMLButtonElement);
        if (index < 0) return;
        const step = ["ArrowDown", "ArrowRight"].includes(event.key) ? 1 : -1;
        const target = event.key === "Home" ? 0 : event.key === "End" ? items.length - 1 : (index + step + items.length) % items.length;
        event.preventDefault();
        items[target]?.focus();
      }}>
      <NavGroup {...group} items={workspace} caption={en ? "Workspace" : "工作区"} />
      <NavGroup {...group} items={utilities} caption={en ? "Utilities" : "工具与诊断"} />
      <div className="nav-utilities">
        {import.meta.env.DEV && new URLSearchParams(location.search).has("lab") &&
          <ChromeButton className="nav-destination" title="Appearance Lab" onPress={() => onPageChange("appearance")}>Lab</ChromeButton>}
        <NavGroup {...group} items={application} />
        <ThemeControl collapsed={collapsed} />
      </div>
    </nav>
  );
}

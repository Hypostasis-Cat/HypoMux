import { Kbd, ToggleButton, ToggleButtonGroup, Tooltip } from "@heroui/react";
import { Activity, Cloud, Gauge, Info, Layers, LayoutGrid, Monitor, Moon, Settings2, SlidersHorizontal, Sun, Waypoints, type LucideIcon } from "lucide-react";
import { animate } from "motion/react";
import { SelectionHighlight } from "../ui/SelectionHighlight";
import { memo, useEffect, useId, useLayoutEffect, useRef, type Ref } from "react";
import { useI18n } from "../../i18n/i18n";
import { useAppearance } from "../../theme/appearance.store";
import { useMotionMode } from "../../theme/motion";
import { ChromeButton } from "./ChromeButton";
import { overlayOwnsKeyboard } from "./useListShortcuts";
import type { EnginePhase } from "../../state/useEngineState";

export type AppPage = "home" | "gateway" | "connections" | "policy" | "routing" | "tools" | "health" | "settings" | "blocked-domains" | "about" | "appearance";

type Destination = readonly [id: AppPage, zh: string, english: string, icon: LucideIcon, shortcut: string];
const monitor: readonly Destination[] = [
  ["home", "网络聚合", "Aggregate", Layers, "1"],
  ["gateway", "云端网关", "Cloud Gateway", Cloud, "8"],
  ["connections", "活动连接", "Connections", Activity, "2"],
];
const traffic: readonly Destination[] = [
  ["policy", "聚合策略", "Policies", SlidersHorizontal, "7"],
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
const groups = [
  { zh: "网络运行", en: "Network", items: monitor },
  { zh: "流量管理", en: "Traffic control", items: traffic },
  { zh: "工具与诊断", en: "Utilities", items: utilities },
];
const destinations = [...groups.flatMap(group => group.items), ...application];
// Visual order, arrow-key movement and page transitions use the same list.
// Keep the original shortcuts independent of each destination's position.
export const pageOrder = destinations.flatMap(([id]): AppPage[] =>
  id === "settings" ? [id, "blocked-domains", "appearance"] : [id]);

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
          {dark ? <Sun size={17} /> : <Moon size={17} />}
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
                <Icon size={15} aria-hidden="true" />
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
  enginePhase?: EnginePhase;
  onPageChange: (id: AppPage) => void;
};

// Read the positions of the stationary buttons. A new selection always owns
// the only highlight, even while the previous selection was still moving.
function useRailHighlight(current: AppPage) {
  const mode = useMotionMode();
  const marker = useRef<HTMLSpanElement>(null);
  const previous = useRef<HTMLElement>(null);
  useLayoutEffect(() => {
    const lens = marker.current;
    const from = previous.current;
    const to = lens?.parentElement ?? null;
    previous.current = to;
    if (mode !== "standard" || !lens || !from || !to || from === to) return;
    const { top, height } = to.getBoundingClientRect();
    const delta = from.getBoundingClientRect().top - top;
    if (!height || Math.abs(delta) < 1) return;

    // Nearby rows share a continuous elastic spring glide with subtle vertical
    // stretch. Long jumps enter directionally without sweeping across groups.
    const adjacent = Math.abs(delta) <= height * 1.5;
    const offset = adjacent ? delta : Math.sign(delta) * height * .42;
    lens.style.transform = `translateY(${offset}px)`;
    lens.style.opacity = adjacent ? "1" : ".42";
    const glide = animate(lens, {
      y: [offset, 0],
      scaleY: adjacent ? [.93, 1.04, 1] : [.86, 1.03, 1],
      opacity: [adjacent ? 1 : .42, 1],
    }, {
      y: { type: "spring", visualDuration: adjacent ? .26 : .28, bounce: adjacent ? .22 : .18 },
      scaleY: { duration: .25, ease: "easeOut" },
      opacity: { duration: .16, ease: "easeOut" },
    });
    const icon = to.querySelector("svg");
    const rebound = icon && animate(icon, {
      transform: ["scale(.84)", "scale(1.16)", "scale(.97)", "scale(1)"],
    }, { duration: .34, ease: [.22, 1.28, .36, 1] });
    return () => {
      glide.cancel();
      rebound?.cancel();
      lens.style.removeProperty("transform");
      lens.style.removeProperty("opacity");
      icon?.style.removeProperty("transform");
    };
  }, [current, mode]);
  return marker;
}

// Opening a label does not change a destination, its tooltip or key binding.
const NavGroup = memo(function NavGroup({ items, caption, current, enginePhase, marker, onPageChange }: {
  items: readonly Destination[];
  caption?: string;
  current: AppPage;
  enginePhase?: EnginePhase;
  marker: Ref<HTMLSpanElement>;
  onPageChange: NavigationProps["onPageChange"];
}) {
  const en = useI18n().locale === "en";
  const statusId = useId();

  function destination([id, zh, english, Icon, shortcut]: Destination) {
    const label = en ? english : zh;
    const liveState = id === "home" && (enginePhase === "running" || enginePhase === "degraded")
      ? enginePhase : undefined;
    const status = liveState === "running" ? (en ? "Running" : "运行中")
      : liveState === "degraded" ? (en ? "Degraded" : "部分链路异常") : undefined;
    // React Aria filters aria-keyshortcuts out of the button's forwarded props.
    const exposeShortcut = (button: HTMLButtonElement | null) => button?.setAttribute("aria-keyshortcuts", "Control+" + shortcut);
    return (
      <ChromeButton key={id} className="nav-destination" placement="right" title={status ? label + " · " + status : label} shortcut={shortcut}
        ref={exposeShortcut} aria-label={label} aria-describedby={status ? statusId : undefined}
        aria-current={current === id ? "page" : undefined} onPress={() => onPageChange(id)}>
        {current === id && <span aria-hidden="true" className="nav-lens" ref={marker} />}
        <Icon size={17} aria-hidden="true" />
        <span className="nav-name">{label}</span>
        {status && <>
          <span aria-hidden="true" className="nav-live-dot" data-state={liveState} />
          <span className="visually-hidden" id={statusId}>{status}</span>
        </>}
        <Kbd className="nav-shortcut" variant="light" aria-hidden="true"><Kbd.Content>Ctrl+{shortcut}</Kbd.Content></Kbd>
      </ChromeButton>
    );
  }

  return (
    <div className="nav-track" role="group" aria-label={caption ?? (en ? "Application" : "应用")}>
      {items.map(destination)}
    </div>
  );
});

export function CompactNavigation({ page, onPageChange, collapsed = false, enginePhase }: NavigationProps) {
  const en = useI18n().locale === "en";
  const current = page === "blocked-domains" || page === "appearance" ? "settings" : page;
  const marker = useRailHighlight(current);
  const group = { current, enginePhase, marker, onPageChange };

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
      {groups.map(({ zh, en: title, items }) =>
        <NavGroup key={zh} {...group} items={items} caption={en ? title : zh} />)}
      <div className="nav-utilities">
        {import.meta.env.DEV && new URLSearchParams(location.search).has("lab") &&
          <ChromeButton className="nav-destination" title="Appearance Lab" onPress={() => onPageChange("appearance")}>Lab</ChromeButton>}
        <NavGroup {...group} items={application} />
        <ThemeControl collapsed={collapsed} />
      </div>
    </nav>
  );
}

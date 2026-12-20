import { Events } from "@wailsio/runtime";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { desktopPlatform } from "../../platform/desktop";
import { windowCaption, type AppPage } from "./CompactNavigation";
import { attachWindowTouchDrag } from "./windowTouchDrag";

/** A Windows caption independent of the workspace and sidebar. The host
 * handles mouse dragging. Pen and touch use pointer capture. */
export function TitleBar({ page, collapsed, onToggle }: { page: AppPage; collapsed: boolean; onToggle: () => void }) {
  const strip = useRef<HTMLElement>(null);
  const en = useI18n().locale === "en";
  const [maximized, setMaximized] = useState(false);
  useEffect(() => {
    let active = true;
    const refresh = (state: boolean) => { if (active) setMaximized(state); };
    void desktopPlatform.isMaximised().then(refresh);
    const release = strip.current && attachWindowTouchDrag(strip.current, desktopPlatform);
    const unMax = Events.On("common:WindowMaximise", () => refresh(true));
    const unRestore = Events.On("common:WindowUnMaximise", () => refresh(false));
    return () => { active = false; unMax(); unRestore(); release?.(); };
  }, []);
  const sidebar = collapsed ? (en ? "Expand sidebar" : "展开侧栏") : (en ? "Collapse sidebar" : "收起侧栏");
  const maximize = maximized ? (en ? "Restore" : "还原窗口") : (en ? "Maximize" : "最大化");
  return (
    <header ref={strip} className="titlebar" onDoubleClick={event => {
      if (event.target === event.currentTarget) void desktopPlatform.toggleMaximise();
    }}>
      <button type="button" className="sidebar-toggle" aria-label={sidebar} title={sidebar}
        aria-controls="sidebar" aria-expanded={!collapsed} onClick={onToggle}>
        <svg width="19" height="19" viewBox="0 0 20 20" aria-hidden="true">
          <rect x="1.8" y="3" width="16.4" height="14" rx="3" />
          <path d="M7.5 3v14M4.4 6.6h.5m-.5 3.2h.5m-.5 3.2h.5" />
        </svg>
      </button>
      <div className="window-caption" key={page}>{windowCaption(page, en)}</div>
      <div className="titlebar-actions" role="group" aria-label={en ? "Window" : "窗口"}>
        <button type="button" className="window-minimise" aria-label={en ? "Minimize" : "最小化"}
          title={en ? "Minimize" : "最小化"} onClick={() => void desktopPlatform.minimise()}>
          <svg viewBox="0 0 12 12" aria-hidden="true"><path d="M.5 6.5h11" /></svg>
        </button>
        <button type="button" className="window-zoom" aria-label={maximize} title={maximize}
          onClick={async () => {
            await desktopPlatform.toggleMaximise();
            setMaximized(await desktopPlatform.isMaximised());
          }}>
          <svg viewBox="0 0 12 12" aria-hidden="true">
            {maximized ? <path d="M3 3V.75h8.25V9H9M.75 3.25h8v8h-8z" /> : <rect x="1" y="1" width="10" height="10" rx=".75" />}
          </svg>
        </button>
        <button type="button" className="window-close" aria-label={en ? "Close" : "关闭窗口"}
          title={en ? "Close" : "关闭窗口"} onClick={() => void desktopPlatform.close()}>
          <svg viewBox="0 0 12 12" aria-hidden="true"><path d="m1 1 10 10M11 1 1 11" /></svg>
        </button>
      </div>
    </header>
  );
}

import { ChromeButton } from "./ChromeButton";
import { Spinner } from "@heroui/react";
import { designPreviewEnabled } from "../../preview/enabled";
import { Events } from "@wailsio/runtime";
import { useEffect, useRef, useState } from "react";
import { useI18n } from "../../i18n/i18n";
import { desktopPlatform } from "../../platform/desktop";
import { useAppearance } from "../../theme/appearance.store";
import { Copy, Minus, PanelLeftClose, PanelLeftOpen, Square, X } from "lucide-react";
import { ProductMark } from "./ProductMark";
import type { AppPage } from "./CompactNavigation";
import { attachWindowTouchDrag } from "./windowTouchDrag";

/** A Windows caption independent of the workspace and sidebar. The host
 * handles mouse dragging. Pen and touch use pointer capture. */
export function TitleBar({ page, collapsed, onToggle, onAbout }: { page: AppPage; onAbout?: () => void; collapsed: boolean; onToggle: () => void }) {
  const strip = useRef<HTMLElement>(null);
  const en = useI18n().locale === "en";
  const { flushPersistence, persistenceState } = useAppearance();
  const flush = useRef(flushPersistence);
  flush.current = flushPersistence;
  const [closing, setClosing] = useState(false);
  const [maximized, setMaximized] = useState(false);
  useEffect(() => {
    let active = true;
    const refresh = (state: boolean) => { if (active) setMaximized(state); };
    void desktopPlatform.isMaximised().then(refresh);
    const release = strip.current && attachWindowTouchDrag(strip.current, desktopPlatform);
    const unMax = Events.On("common:WindowMaximise", () => refresh(true));
    const unRestore = Events.On("common:WindowUnMaximise", () => refresh(false));
    // Acknowledge the caption animation and save together. Native closes
    // without a caption click still flush the last appearance change.
    const unFlush = Events.On("hypomux:flush-appearance", async () => {
      try {
        await desktopPlatform.flushBeforeClose(flush.current);
      } finally {
        await Events.Emit("hypomux:appearance-flushed", null).catch(() => undefined);
      }
    });
    return () => { active = false; unMax(); unRestore(); unFlush(); release?.(); };
  }, []);
  const sidebar = collapsed ? (en ? "Expand sidebar" : "展开侧栏") : (en ? "Collapse sidebar" : "收起侧栏");
  const maximize = maximized ? (en ? "Restore" : "还原窗口") : (en ? "Maximize" : "最大化");
  const about = en ? "About HypoMux" : "关于 HypoMux";
  return (
    <header ref={strip} className="titlebar" data-collapsed={collapsed} onDoubleClick={event => {
      if (event.target === event.currentTarget) void desktopPlatform.toggleMaximise();
    }}>
      <ChromeButton className="app-identity" title={about} aria-label={about}
        aria-current={page === "about" ? "page" : undefined} onPress={onAbout}>
        <ProductMark /><strong>HypoMux</strong>
      </ChromeButton>
      <ChromeButton className="sidebar-toggle" aria-label={sidebar} title={sidebar}
        aria-controls="sidebar" aria-expanded={!collapsed} onPress={onToggle}>
        {collapsed ? <PanelLeftOpen size={16} /> : <PanelLeftClose size={16} />}
      </ChromeButton>
      {designPreviewEnabled() && <span className="caption-preview">{en ? "Demo data" : "模拟数据"}</span>}
      <div className="titlebar-actions" role="group" aria-label={en ? "Window" : "窗口"}>
        <ChromeButton className="window-minimise" aria-label={en ? "Minimize" : "最小化"}
          title={en ? "Minimize" : "最小化"} onPress={() => void desktopPlatform.minimise()}>
          <Minus size={16} />
        </ChromeButton>
        <ChromeButton className="window-zoom" aria-label={maximize} title={maximize}
          onPress={async () => {
            await desktopPlatform.toggleMaximise();
            setMaximized(await desktopPlatform.isMaximised());
          }}>
          {maximized ? <Copy size={14} /> : <Square size={13} />}
        </ChromeButton>
        <ChromeButton className="window-close" aria-label={en ? "Close" : "关闭窗口"} isPending={closing}
          title={en ? "Close" : "关闭窗口"} onPress={async () => {
            setClosing(true);
            try { await desktopPlatform.close(flushPersistence); }
            finally { setClosing(false); }
          }}>
          {closing && persistenceState === "saving"
            ? <Spinner size="sm" aria-label={en ? "Saving appearance" : "正在保存外观"} />
            : <X size={16} />}
        </ChromeButton>
      </div>
    </header>
  );
}

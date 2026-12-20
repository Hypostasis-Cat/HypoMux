import { Events } from "@wailsio/runtime";
import { useCallback, useEffect, useRef, useState, type PropsWithChildren } from "react";
import { useI18n } from "../../i18n/i18n";
import { desktopPlatform } from "../../platform/desktop";
import { ProductMark } from "./ProductMark";
import { attachWindowTouchDrag } from "./windowTouchDrag";

export function TitleBar({ onAbout, children }: PropsWithChildren<{ onAbout: () => void }>) {
  const titlebar = useRef<HTMLElement>(null);
  const english = useI18n().locale === "en";
  const [maximised, setMaximised] = useState(false);
  const refreshWindowState = useCallback(() => {
    void desktopPlatform.isMaximised().then(setMaximised);
  }, []);
  useEffect(() => {
    if (titlebar.current) return attachWindowTouchDrag(titlebar.current, desktopPlatform);
  }, []);
  useEffect(() => {
    refreshWindowState();
    const offMaximise = Events.On("common:WindowMaximise", () => setMaximised(true));
    const offRestore = Events.On("common:WindowUnMaximise", () => setMaximised(false));
    return () => { offMaximise(); offRestore(); };
  }, [refreshWindowState]);

  const controls = [
    { id: "close", label: english ? "Close" : "关闭窗口", action: desktopPlatform.close, path: "M4 4l6 6m0-6-6 6" },
    { id: "minimise", label: english ? "Minimize" : "最小化", action: desktopPlatform.minimise, path: "M3.5 7h7" },
    { id: "zoom", label: maximised ? (english ? "Restore" : "还原窗口") : (english ? "Maximize" : "最大化"),
      action: () => desktopPlatform.toggleMaximise().finally(refreshWindowState),
      path: maximised ? "M3 6h3V3m5 5H8v3" : "M4 7V4h3m0 6h3V7" },
  ];
  return (
    <header ref={titlebar} className="titlebar">
      <div className="titlebar-leading">
        <div className="titlebar-actions" role="group" aria-label={english ? "Window" : "窗口"}>
          {controls.map(({ id, label, action, path }) => (
            <button key={id} className={`window-control window-${id}`} title={label} aria-label={label} onClick={() => void action()}>
              <svg viewBox="0 0 14 14" aria-hidden="true"><path d={path} /></svg>
            </button>
          ))}
        </div>
        <button className="titlebar-brand" onClick={onAbout} title={english ? "About HypoMux" : "关于 HypoMux"}>
          <ProductMark />
          <strong>HypoMux</strong>
        </button>
      </div>
      {children}
    </header>
  );
}

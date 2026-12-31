import { Link, Surface } from "@heroui/react";
import { Suspense, useCallback, useDeferredValue, useEffect, useState, type PropsWithChildren, type ReactNode } from "react";
import { PageActivity } from "./PageActivity";
import { useCardGlowField } from "../material/useCardGlowField";
import { usePageReveal } from "../ui/usePageReveal";
import { CompactNavigation, type AppPage } from "./CompactNavigation";
import { TitleBar } from "./TitleBar";
import { overlayOwnsKeyboard } from "./useListShortcuts";
import { useI18n } from "../../i18n/i18n";
import type { EnginePhase } from "../../state/useEngineState";

const sidebarKey = "hypomux.sidebar";

// Even with user-select: none, WebView2 can create a document-wide range
// on Ctrl+A and extend it into a later dialog. Keep editing native and
// confine document selection to the currently focused or selected value.
function selectCurrentText(event: KeyboardEvent) {
  if (event.defaultPrevented || event.isComposing || event.altKey || event.shiftKey ||
    !(event.ctrlKey || event.metaKey) || event.key.toLowerCase() !== "a") return;
  const target = event.target;
  if (!(target instanceof HTMLElement) || target.isContentEditable ||
    target.matches('input:not([type="checkbox"], [type="radio"], [type="range"]), textarea')) return;
  event.preventDefault();
  const selection = window.getSelection();
  if (!selection) return;
  const anchor = selection.anchorNode;
  const from = anchor instanceof Element ? anchor : anchor?.parentElement;
  const source = target.closest("[data-copyable], pre") ??
    from?.closest("[data-copyable], pre, code") ??
    target.closest('[role="dialog"]')?.querySelector('[data-copyable][role="region"]');
  if (source && !source.closest("[hidden], [inert], [aria-hidden=true]")) selection.selectAllChildren(source);
}

function clearStaleSelection(event: PointerEvent) {
  if (event.button !== 0 || !(event.target instanceof Element)) return;
  const selection = window.getSelection();
  // Chromium keeps a selection when the next click lands on non-selectable
  // chrome. Clear it before the control processes that same click.
  if (selection && !selection.isCollapsed && getComputedStyle(event.target).userSelect === "none") {
    selection.removeAllRanges();
  }
}

function sidebarPreference() {
  try {
    const value = localStorage.getItem(sidebarKey);
    return value === "compact" || value === "expanded" ? value : undefined;
  } catch {
    return undefined;
  }
}

function useSidebar() {
  const [preference, setPreference] = useState(sidebarPreference);
  const [narrow, setNarrow] = useState(() => window.innerWidth < 940);
  const [narrowOpen, setNarrowOpen] = useState(false);

  useEffect(() => {
    const resize = () => {
      const small = window.innerWidth < 940;
      setNarrow(small);
      if (!small) setNarrowOpen(false);
    };
    window.addEventListener("resize", resize);
    return () => window.removeEventListener("resize", resize);
  }, []);

  const dismiss = useCallback(() => setNarrowOpen(false), []);
  useEffect(() => {
    if (!narrow || !narrowOpen) return;
    // Reflowing on pointerdown or focus would move a control before it can
    // receive its click. Escape belongs to the rail only while it has focus.
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented || event.isComposing || event.keyCode === 229 ||
        !(event.target instanceof Element) || !event.target.closest(".sidebar, .sidebar-toggle") || overlayOwnsKeyboard()) return;
      event.preventDefault();
      dismiss();
      document.querySelector<HTMLButtonElement>(".sidebar-toggle")?.focus({ preventScroll: true });
    };
    // The caption tooltip can otherwise consume the same Escape first.
    document.addEventListener("keydown", escape, true);
    return () => document.removeEventListener("keydown", escape, true);
  }, [narrow, narrowOpen, dismiss]);

  const collapsed = narrow ? !narrowOpen : preference === "compact";
  function toggle() {
    // A temporary narrow window shouldn't change the user's regular desktop layout.
    if (narrow) {
      setNarrowOpen(open => !open);
      return;
    }
    const next = collapsed ? "expanded" : "compact";
    setPreference(next);
    try {
      localStorage.setItem(sidebarKey, next);
    } catch {
      // A WebView with storage disabled can still switch layouts for this session.
    }
  }
  return { collapsed, toggle, dismiss };
}

// A rail toggle only needs to update the window chrome. Keep the live graph and
// any mounted workspaces out of the React update that starts the transition.
function WindowChrome({ page, enginePhase, onPageChange }: { page: AppPage; enginePhase?: EnginePhase; onPageChange: (page: AppPage) => void }) {
  const { collapsed, toggle, dismiss } = useSidebar();
  const navigate = useCallback((next: AppPage) => {
    dismiss();
    onPageChange(next);
  }, [dismiss, onPageChange]);
  return (
    <>
      <TitleBar page={page} onAbout={() => navigate("about")} collapsed={collapsed} onToggle={toggle} />
      <aside className="sidebar" data-collapsed={collapsed}>
        <CompactNavigation collapsed={collapsed} page={page} enginePhase={enginePhase} onPageChange={navigate} />
      </aside>
    </>
  );
}

export function AppShell({
  page,
  enginePhase,
  onPageChange,
  pageDirection,
  animatePage,
  loading,
  wallpaper,
  persistentPage,
  persistentChildren,
  renderPage,
  children,
}: PropsWithChildren<{
  page: AppPage;
  enginePhase?: EnginePhase;
  onPageChange: (page: AppPage) => void;
  pageDirection: "forward" | "backward";
  animatePage: boolean;
  loading?: ReactNode;
  wallpaper?: ReactNode;
  persistentPage?: AppPage;
  persistentChildren?: ReactNode;
  renderPage?: (page: AppPage) => ReactNode;
}>) {
  const [visited, setVisited] = useState<AppPage[]>([page]);
  // Keep one Suspense boundary mounted across destinations. While a new
  // module loads, the rail follows the latest intent and the last frame
  // stays visible but can't be clicked. Cached screens can switch directly.
  const deferred = useDeferredValue(page);
  const visible = !renderPage || page === persistentPage || visited.includes(page) ? page : deferred;
  const pending = visible !== page;
  const viewport = usePageReveal(visible, animatePage, pageDirection);
  const pages = visited.includes(visible) ? visited : [...visited, visible];
  useEffect(() => { setVisited(current => current.includes(visible) ? current : [...current, visible]); }, [visible]);
  useCardGlowField(visible);
  useEffect(() => {
    window.addEventListener("keydown", selectCurrentText);
    window.addEventListener("pointerdown", clearStaleSelection, true);
    return () => {
      window.removeEventListener("keydown", selectCurrentText);
      window.removeEventListener("pointerdown", clearStaleSelection, true);
    };
  }, []);
  const { locale } = useI18n();

  return (
    <Surface className="app-shell" data-page={visible}>
      {wallpaper}
      <Link className="skip-to-content" href="#page-content" onClick={(event) => {
        event.preventDefault();
        document.getElementById("page-content")?.focus();
      }}>{locale === "en" ? "Skip to content" : "跳转到页面内容"}</Link>
      <WindowChrome page={page} enginePhase={enginePhase} onPageChange={onPageChange} />
      <div ref={viewport} id="page-content" className="page-viewport" tabIndex={-1} inert={pending} aria-busy={pending}>
        {persistentPage && persistentChildren ? (
          <div
            className={`page-transition-layer${visible === persistentPage && animatePage ? " is-entering" : ""}`}
            data-direction={pageDirection}
            hidden={visible !== persistentPage}
          >
            <PageActivity.Provider value={page === persistentPage}>{persistentChildren}</PageActivity.Provider>
          </div>
        ) : null}
        {renderPage ? (
          <Suspense fallback={loading}>
            {pages.filter(item => item !== persistentPage).map(item => (
              <div key={item} className={`page-transition-layer${visible === item && animatePage ? " is-entering" : ""}`}
                data-direction={pageDirection} hidden={visible !== item}>
                <PageActivity.Provider value={page === item}>{renderPage(item)}</PageActivity.Provider>
              </div>
            ))}
          </Suspense>
        ) : page !== persistentPage ? (
          <div
            key={page}
            className={`page-transition-layer${animatePage ? " is-entering" : ""}`}
            data-direction={pageDirection}
          >
            {children}
          </div>
        ) : null}
      </div>
    </Surface>
  );
}

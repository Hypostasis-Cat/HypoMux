import { Link, Surface } from "@heroui/react";
import { useSurfaces } from "../ui/Surfaces";
import { useCallback, useEffect, useState, type PropsWithChildren, type ReactNode } from "react";
import { PageActivity } from "./PageActivity";
import { useCardGlowField } from "../material/useCardGlowField";
import { CompactNavigation, type AppPage } from "./CompactNavigation";
import { TitleBar } from "./TitleBar";
import { useI18n } from "../../i18n/i18n";

const sidebarKey = "hypomux.sidebar";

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
    const outside = (event: Event) => {
      if (event.target instanceof Element && !event.target.closest(".sidebar, .sidebar-toggle")) dismiss();
    };
    const escape = (event: KeyboardEvent) => {
      if (event.key !== "Escape" || event.defaultPrevented) return;
      dismiss();
      document.querySelector<HTMLButtonElement>(".sidebar-toggle")?.focus();
    };
    document.addEventListener("pointerdown", outside);
    document.addEventListener("focusin", outside);
    document.addEventListener("keydown", escape);
    return () => {
      document.removeEventListener("pointerdown", outside);
      document.removeEventListener("focusin", outside);
      document.removeEventListener("keydown", escape);
    };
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
function WindowChrome({ page, onPageChange }: { page: AppPage; onPageChange: (page: AppPage) => void }) {
  const { collapsed, toggle, dismiss } = useSidebar();
  const navigate = useCallback((next: AppPage) => {
    dismiss();
    onPageChange(next);
  }, [dismiss, onPageChange]);
  return (
    <>
      <TitleBar page={page} onAbout={() => onPageChange("about")} collapsed={collapsed} onToggle={toggle} />
      <aside className="sidebar" data-collapsed={collapsed}>
        <CompactNavigation collapsed={collapsed} page={page} onPageChange={navigate} />
      </aside>
    </>
  );
}

export function AppShell({
  page,
  onPageChange,
  pageDirection,
  animatePage,
  persistentPage,
  persistentChildren,
  renderPage,
  children,
}: PropsWithChildren<{
  page: AppPage;
  onPageChange: (page: AppPage) => void;
  pageDirection: "forward" | "backward";
  animatePage: boolean;
  persistentPage?: AppPage;
  persistentChildren?: ReactNode;
  renderPage?: (page: AppPage) => ReactNode;
}>) {
  useCardGlowField();
  const { workspaceSurface } = useSurfaces();
  const { locale } = useI18n();
  const [visited, setVisited] = useState<AppPage[]>([page]);
  const pages = visited.includes(page) ? visited : [...visited, page];
  useEffect(() => { setVisited(current => current.includes(page) ? current : [...current, page]); }, [page]);

  return (
    <div className="app-shell" data-page={page}>
      <Link className="skip-to-content" href="#page-content" onClick={(event) => {
        event.preventDefault();
        document.getElementById("page-content")?.focus();
      }}>{locale === "en" ? "Skip to content" : "跳转到页面内容"}</Link>
      <WindowChrome page={page} onPageChange={onPageChange} />
      <Surface variant={workspaceSurface} id="page-content" className="page-viewport" tabIndex={-1}>
        {persistentPage && persistentChildren ? (
          <div
            className={`page-transition-layer${page === persistentPage && animatePage ? " is-entering" : ""}`}
            data-direction={pageDirection}
            hidden={page !== persistentPage}
          >
            <PageActivity.Provider value={page === persistentPage}>{persistentChildren}</PageActivity.Provider>
          </div>
        ) : null}
        {renderPage ? pages.filter(item => item !== persistentPage).map(item => (
          <div key={item} className={`page-transition-layer${page === item && animatePage ? " is-entering" : ""}`} data-direction={pageDirection} hidden={page !== item}>
            <PageActivity.Provider value={page === item}>{renderPage(item)}</PageActivity.Provider>
          </div>
        )) : page !== persistentPage ? (
          <div
            key={page}
            className={`page-transition-layer${animatePage ? " is-entering" : ""}`}
            data-direction={pageDirection}
          >
            {children}
          </div>
        ) : null}
      </Surface>
    </div>
  );
}

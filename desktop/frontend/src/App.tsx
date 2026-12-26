import { Spinner } from "@heroui/react";
import { lazy, Suspense, useCallback, useEffect, useLayoutEffect, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import "./theme/hero.css";
import "./theme/material.tokens.css";
import "./theme/motion.tokens.css";
import "./app.css";
import "./theme/controls.css";
import "./theme/window.css";
import "./theme/workspaces.css";
import "./pages/connections.css";
import "./pages/tools.css";
import "./pages/diagnostics.css";
import "./pages/routing/rules.css";
import "./pages/preferences/preferences.css";
import "./components/home/home.css";
import "./theme/icons.css";
import "./theme/window-background.css";
import "./theme/glass.css";
import { WallpaperLayer } from "./components/material/WallpaperLayer";
import { AppShell } from "./components/shell/AppShell";
import { usePageActive } from "./components/shell/PageActivity";
import { createAdapterRuntime } from "./state/adapterRuntime";
import { LaunchOverlay } from "./components/shell/LaunchOverlay";
import { pageOrder, type AppPage } from "./components/shell/CompactNavigation";
import type { DiagnosticView } from "./pages/diagnosticViews";
import { HomePage } from "./pages/HomePage";
import { advanceConnectionsNavigation } from "./pages/connectionNavigation";
import type { EnginePhase, HomeAdapter } from "./state/useEngineState";
import { AppearanceProvider, useAppearance } from "./theme/appearance.store";
import { MotionProvider } from "./theme/MotionProvider";
import { LanguageProvider, useI18n } from "./i18n/i18n";
import { desktopPlatform } from "./platform/desktop";
import { AppNotificationCenter, AppNotificationProvider } from "./components/notifications/AppNotifications";

const AppearanceLab = lazy(() => import("./pages/AppearanceLab").then((module) => ({ default: module.AppearanceLab })));
const AboutPage = lazy(() => import("./pages/AboutPage").then((module) => ({ default: module.AboutPage })));
const BlockedDomainsPage = lazy(() => import("./pages/BlockedDomainsPage").then((module) => ({ default: module.BlockedDomainsPage })));
const PolicyPage = lazy(() => import("./pages/PolicyPage").then(module => ({ default: module.PolicyPage })));
const GatewayPage = lazy(() => import("./pages/GatewayPage").then(module => ({ default: module.GatewayPage })));
const HealthPage = lazy(() => import("./pages/HealthPage").then((module) => ({ default: module.HealthPage })));
const ConnectionsPage = lazy(() => import("./pages/ConnectionsPage").then((module) => ({ default: module.ConnectionsPage })));
const RoutingPage = lazy(() => import("./pages/RoutingPage").then((module) => ({ default: module.RoutingPage })));
const ToolsPage = lazy(() => import("./pages/ToolsPage").then((module) => ({ default: module.ToolsPage })));
const SettingsPage = lazy(() => import("./pages/SettingsPage").then((module) => ({ default: module.SettingsPage })));

const NotificationPreview = import.meta.env.DEV && new URLSearchParams(location.search).has("notification")
  ? lazy(() => import("./preview/NotificationPreview"))
  : null;

const pauseSubscription = () => () => {};
function WithAdapters({ runtime, children }: {
  runtime: ReturnType<typeof createAdapterRuntime>;
  children: (adapters: HomeAdapter[] | undefined) => ReactNode;
}) {
  const active = usePageActive();
  const adapters = useSyncExternalStore(active ? runtime.subscribe : pauseSubscription, runtime.getInventory);
  return children(adapters);
}

function HypoMuxWindow() {
  const { locale } = useI18n();
  const [page, setPage] = useState<AppPage>(() => {
    const requested = new URLSearchParams(window.location.search).get("page");
    if (import.meta.env.DEV) return pageOrder.find(id => id === requested) ?? "home";
    return "home";
  });
  const [pageDirection, setPageDirection] = useState<"forward" | "backward">("forward");
  const [navigationRevision, setNavigationRevision] = useState(0);
  const [diagnostic, setDiagnostic] = useState<{ view: DiagnosticView }>();
  const [generalRequest, setGeneralRequest] = useState(0);
  const [origin, setOrigin] = useState<{ page: "routing" | "gateway" | "tools"; trigger: Element }>();
  const restoreFocus = useRef<Element | null>(null);
  const [connectionsNavigation, setConnectionsNavigation] = useState({ adapter: "", revision: 0 });
  const [runtime] = useState(createAdapterRuntime);
  const [enginePhase, setEnginePhase] = useState<EnginePhase | undefined>(undefined);
  const [startupRevealed, setStartupRevealed] = useState(false);
  // The first page enters as the launch mark settles into the title bar.
  const [launchEntered, setLaunchEntered] = useState(false);
  const enterWindow = useCallback(() => setLaunchEntered(true), []);
  const { windowReady } = useAppearance();
  const navigate = (nextPage: AppPage, adapterName?: string, from?: typeof origin) => {
    if (nextPage === "connections") {
      setConnectionsNavigation((current) => advanceConnectionsNavigation(current, adapterName));
    }
    if (nextPage === page) return;
    setOrigin(from);
    const currentIndex = pageOrder.indexOf(page);
    const nextIndex = pageOrder.indexOf(nextPage);
    setPageDirection(nextIndex >= currentIndex ? "forward" : "backward");
    setNavigationRevision((current) => current + 1);
    setPage(nextPage);
  };

  // Shortcuts link two already-mounted pages. Preserve the initiating page's
  // draft and scroll position, then restore the control that opened the tool.
  const goBack = origin && (() => {
    restoreFocus.current = origin.trigger;
    navigate(origin.page);
  });
  useLayoutEffect(() => {
    if (restoreFocus.current instanceof HTMLElement) restoreFocus.current.focus({ preventScroll: true });
    restoreFocus.current = null;
  }, [page]);

  useEffect(() => {
    if (!windowReady) return;
    let active = true;
    let frame = 0;
    void desktopPlatform.showStartup().finally(() => {
      if (!active) return;
      // Give the visible WebView one paint before the mark starts moving.
      frame = window.requestAnimationFrame(() => {
        frame = window.requestAnimationFrame(() => setStartupRevealed(true));
      });
    });
    return () => {
      active = false;
      window.cancelAnimationFrame(frame);
    };
  }, [windowReady]);

  function renderPage(target: AppPage, connectionAdapters?: HomeAdapter[]) {
    switch (target) {
      case "appearance":
        return import.meta.env.DEV ? <AppearanceLab /> : null;
      case "about":
        return <AboutPage />;
      case "gateway":
        return <GatewayPage onBack={origin?.page === "routing" ? goBack : undefined}
          onOpenRouting={trigger => navigate("routing", undefined, { page: "gateway", trigger })} />;
      case "tools":
        return <ToolsPage onDiagnosis={(view, trigger) => { setDiagnostic({ view }); navigate("health", undefined, { page: "tools", trigger }); }} />;
      case "settings":
        return <SettingsPage generalRequest={generalRequest} adapterRuntime={connectionAdapters} onOpenBlockedDomains={() => navigate("blocked-domains")} />;
      case "blocked-domains":
        return <BlockedDomainsPage onBack={() => navigate("settings")} />;
      case "policy":
        return <PolicyPage runtime={runtime} />;
      case "health":
        return <HealthPage navigation={diagnostic} onBack={origin?.page === "tools" ? goBack : undefined}
          adapterRuntime={connectionAdapters} enginePhase={enginePhase}
          onHealthUpdate={runtime.publishHealth} />;
      case "connections":
        return (
          <ConnectionsPage
            onShowHome={() => navigate("home")}
            initialAdapter={connectionsNavigation.adapter}
            adapterRevision={connectionsNavigation.revision}
            adapterRuntime={runtime}
          />
        );
      case "routing":
        return <RoutingPage onBack={origin?.page === "gateway" ? goBack : undefined}
          onOpenGateway={trigger => navigate("gateway", undefined, { page: "routing", trigger })} />;
      case "home":
        return null; // Remains mounted to keep telemetry and pending operations alive.
    }
  }

  const loading = (
    <div className="page-loading" role="status">
      <Spinner size="sm" />{locale === "en" ? "Loading page…" : "正在加载页面…"}
    </div>
  );

  return (
    <div className="hypomux-provider">
      <AppNotificationProvider>
        {NotificationPreview && <Suspense fallback={null}><NotificationPreview /></Suspense>}
        <LaunchOverlay ready={startupRevealed} onEnter={enterWindow} />
        <AppNotificationCenter />
        <AppShell
          wallpaper={<WallpaperLayer />}
          page={page}
          onPageChange={navigate}
          pageDirection={pageDirection}
          animatePage={navigationRevision > 0 || launchEntered}
          loading={loading}
          persistentPage="home"
          persistentChildren={
            <HomePage
              onNavigate={(target, adapter) => {
                if (target === "settings") setGeneralRequest(count => count + 1);
                navigate(target, adapter);
              }}
              onAdapterRuntimeChange={runtime.publish}
              subscribeHealth={runtime.subscribeHealth}
              onEnginePhaseChange={setEnginePhase}
              onPolicySession={runtime.publishPolicySession}
            />
          }
          renderPage={target => target === "settings" || target === "health"
            ? <WithAdapters runtime={runtime}>{links => renderPage(target, links)}</WithAdapters>
            : renderPage(target)}
        />
      </AppNotificationProvider>
    </div>
  );
}

export default function App() {
  return (
    <LanguageProvider>
      <AppearanceProvider>
        <MotionProvider>
          <HypoMuxWindow />
        </MotionProvider>
      </AppearanceProvider>
    </LanguageProvider>
  );
}

import { Spinner } from "@heroui/react";
import { lazy, Suspense, useCallback, useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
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
import type { AppPage } from "./components/shell/CompactNavigation";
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
    if (import.meta.env.DEV && (
      requested === "policy" || requested === "tools" || requested === "appearance" || requested === "routing" ||
      requested === "health" || requested === "connections" || requested === "settings" ||
      requested === "blocked-domains" || requested === "about"
    )) {
      return requested;
    }
    return "home";
  });
  const [pageDirection, setPageDirection] = useState<"forward" | "backward">("forward");
  const [navigationRevision, setNavigationRevision] = useState(0);
  const [diagnostic, setDiagnostic] = useState<{ view: "link" | "nat" | "mtu" }>();
  const [multipathRequest, setMultipathRequest] = useState(0);
  const [connectionsNavigation, setConnectionsNavigation] = useState({ adapter: "", revision: 0 });
  const [runtime] = useState(createAdapterRuntime);
  const [enginePhase, setEnginePhase] = useState<EnginePhase | undefined>(undefined);
  const [startupRevealed, setStartupRevealed] = useState(false);
  // The launch handoff slides the first page in, like a navigation would.
  const [launchEntered, setLaunchEntered] = useState(false);
  const enterWindow = useCallback(() => setLaunchEntered(true), []);
  const { windowReady } = useAppearance();
  const pageOrder: AppPage[] = [
    "home",
    "policy",
    "connections",
    "routing",
    "tools",
    "health",
    "settings",
    "blocked-domains",
    "about",
    "appearance",
  ];

  const navigate = (nextPage: AppPage, adapterName?: string) => {
    if (nextPage === "connections") {
      setConnectionsNavigation((current) => advanceConnectionsNavigation(current, adapterName));
    }
    if (nextPage === page) return;
    const currentIndex = pageOrder.indexOf(page);
    const nextIndex = pageOrder.indexOf(nextPage);
    setPageDirection(nextIndex >= currentIndex ? "forward" : "backward");
    setNavigationRevision((current) => current + 1);
    setPage(nextPage);
  };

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
      case "tools":
        return <ToolsPage multipathRequest={multipathRequest}
          onDiagnosis={view => { setDiagnostic({ view }); navigate("health"); }} />;
      case "settings":
        return <SettingsPage adapterRuntime={connectionAdapters} onOpenBlockedDomains={() => navigate("blocked-domains")} />;
      case "blocked-domains":
        return <BlockedDomainsPage onBack={() => navigate("settings")} />;
      case "policy":
        return <PolicyPage runtime={runtime} />;
      case "health":
        return <HealthPage navigation={diagnostic} adapterRuntime={connectionAdapters} enginePhase={enginePhase}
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
        return <RoutingPage onOpenMultipath={() => {
          setMultipathRequest(current => current + 1);
          navigate("tools");
        }} />;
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
              onNavigate={navigate}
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

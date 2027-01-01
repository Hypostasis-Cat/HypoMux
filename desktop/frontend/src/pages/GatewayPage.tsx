import { Button, Chip, Tabs } from "@heroui/react";
import { ArrowLeft, Server, SlidersHorizontal } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { GatewayOverview } from "../components/GatewayOverview";
import { GatewaySetup } from "../components/GatewaySetup";
import { MultipathPanel } from "../components/MultipathPanel";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";
import { IconAction } from "../components/ui/IconAction";
import { Notice } from "../components/ui/Notice";
import { useTabReveal } from "../components/ui/useTabReveal";
import { useI18n } from "../i18n/i18n";
import { useGatewaySession, type GatewayTask } from "../state/useGatewaySession";
import type { GatewayExit } from "../state/multipath";
import "../components/multipath.css";

type GatewayView = "overview" | GatewayTask;

export function GatewayPage({ onBack, onOpenRouting }: {
  onBack?: () => void;
  onOpenRouting?: (trigger: Element, exit?: GatewayExit) => void;
}) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  const active = usePageActive();
  const session = useGatewaySession(active);
  const [advanced, setAdvanced] = useState(false);
  const [view, setView] = useState<GatewayView>("overview");
  const page = useTabReveal<HTMLElement>(["overview", "proxy", "test"].indexOf(view), ".gateway-tabs > .tabs__panel:not([data-inert])");
  const heading = useRef<HTMLHeadingElement>(null);
  const fromRouting = active && !!onBack;
  useLayoutEffect(() => {
    if (!fromRouting) return;
    setView("overview");
    heading.current?.focus({ preventScroll: true });
    if (page.current) page.current.scrollTop = 0;
  }, [fromRouting]);
  useLayoutEffect(() => {
    if (page.current) page.current.scrollTop = 0;
  }, [view]);

  const tabs = [
    ["overview", t("运行概览", "Overview")],
    ["proxy", t("临时代理", "Temporary proxy")],
    ["test", t("性能测试", "Performance")],
  ] as const;
  const label = t("云端网关", "Cloud Gateway");
  const openView = (next: GatewayView) => {
    setView(next);
    heading.current?.focus({ preventScroll: true });
  };
  return <main className="gateway-page" ref={page}>
      <PageHeader title={label} titleRef={heading} titleFocusable
        badge={<Chip size="sm" variant="soft" className="gateway-beta">Beta</Chip>}
        leading={onBack && <IconAction label={t("返回分流规则", "Back to routing")} onPress={onBack}><ArrowLeft size={18} /></IconAction>}
        description={t("聚合多条线路，为指定应用选择网关，或设为全局默认出口。",
          "Bond your networks and choose a gateway for selected apps or as the global default.")}
        actions={<Button variant="secondary" size="sm" onPress={() => {
          setAdvanced(!advanced);
          openView("overview");
          if (page.current) page.current.scrollTop = 0;
        }}>{advanced ? <Server size={15} /> : <SlidersHorizontal size={15} />}
          {advanced ? t("服务器设置", "Server setup") : t("高级工具", "Advanced tools")}
        </Button>} />
      <div hidden={advanced}>
        <GatewaySetup active={active && !advanced} onOpenRouting={onOpenRouting ?? onBack}
          onAdvanced={() => { setAdvanced(true); openView(session.running ?? "overview"); }}
          running={session.running} />
      </div>
      {advanced && <Tabs className="gateway-tabs" selectedKey={view} onSelectionChange={key => setView(key as GatewayView)}>
        <nav className="page-tabs" aria-label={label}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={label}>
              {tabs.map(([id, name]) => <Tabs.Tab key={id} id={id}>{name}<Tabs.Indicator /></Tabs.Tab>)}
            </Tabs.List>
          </Tabs.ListContainer>
        </nav>
      <Notice visible={session.readFailed} intent="error"><div className="mp-heading">
        {t("无法读取代理和测试状态，请检查后台服务。", "Status unavailable. Check the background service.")}
        <Button size="sm" variant="secondary" onPress={session.retry}>{t("重试", "Retry")}</Button>
      </div></Notice>
      <Tabs.Panel id="overview">
        {view === "overview" && <GatewayOverview session={session} onOpen={openView} onOpenRouting={onBack ?? onOpenRouting} />}
      </Tabs.Panel>
      {(["proxy", "test"] as const).map(task => <Tabs.Panel key={task} id={task}>
        {view === task && <MultipathPanel session={session} task={task} onOpen={openView} />}
      </Tabs.Panel>)}
    </Tabs>}
  </main>;
}

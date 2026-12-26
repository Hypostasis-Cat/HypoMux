import { Button, Chip, Tabs } from "@heroui/react";
import { ArrowLeft } from "lucide-react";
import { useLayoutEffect, useRef, useState } from "react";
import { GatewayOverview } from "../components/GatewayOverview";
import { MultipathPanel } from "../components/MultipathPanel";
import { usePageActive } from "../components/shell/PageActivity";
import { PageHeader } from "../components/shell/PageHeader";
import { IconAction } from "../components/ui/IconAction";
import { Notice } from "../components/ui/Notice";
import { useTabReveal } from "../components/ui/useTabReveal";
import { useI18n } from "../i18n/i18n";
import { useGatewaySession, type GatewayTask } from "../state/useGatewaySession";
import "../components/multipath.css";

type GatewayView = "overview" | GatewayTask;

export function GatewayPage({ onBack, onOpenRouting }: {
  onBack?: () => void;
  onOpenRouting?: (trigger: Element) => void;
}) {
  const { locale } = useI18n();
  const t = (zh: string, en: string) => locale === "en" ? en : zh;
  const active = usePageActive();
  const session = useGatewaySession(active);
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
    <Tabs className="gateway-tabs" selectedKey={view} onSelectionChange={key => setView(key as GatewayView)}>
      <PageHeader title={label} titleRef={heading} titleFocusable
        badge={<Chip size="sm" variant="soft" className="gateway-beta">Beta</Chip>}
        leading={onBack && <IconAction label={t("返回分流规则", "Back to routing")} onPress={onBack}><ArrowLeft size={18} /></IconAction>}
        description={t("通过已配对的节点，沿多条加密路径传输数据。临时代理和 TUN 分流只支持节点允许的固定 TCP 目标。",
          "Use multiple encrypted paths to a paired node. The temporary proxy and TUN rules support only the fixed TCP target allowed by the node.")}
        segments={<nav className="page-tabs" aria-label={label}>
          <Tabs.ListContainer>
            <Tabs.List aria-label={label}>
              {tabs.map(([id, name]) => <Tabs.Tab key={id} id={id}>{name}<Tabs.Indicator /></Tabs.Tab>)}
            </Tabs.List>
          </Tabs.ListContainer>
        </nav>} />
      {session.readFailed && <Notice intent="error"><div className="mp-heading">
        {t("无法读取代理和测试状态，请检查后台服务。", "Status unavailable. Check the background service.")}
        <Button size="sm" variant="secondary" onPress={session.retry}>{t("重试", "Retry")}</Button>
      </div></Notice>}
      <Tabs.Panel id="overview">
        <GatewayOverview session={session} onOpen={openView} onOpenRouting={onBack ?? onOpenRouting} />
      </Tabs.Panel>
      {(["proxy", "test"] as const).map(task => <Tabs.Panel key={task} id={task}>
        {view === task && <MultipathPanel session={session} task={task} onOpen={openView} />}
      </Tabs.Panel>)}
    </Tabs>
  </main>;
}

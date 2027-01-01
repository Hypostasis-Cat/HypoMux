import { DialogBackdrop } from "../ui/Surfaces";
import { useCallback, useEffect, useRef, useState } from "react";
import { Button, Checkbox, Chip, Label, Modal, Tooltip } from "@heroui/react";
import { ShieldAlert, TriangleAlert } from "lucide-react";
import type { TunPreflightSnapshot } from "../../platform/services";
import { useI18n } from "../../i18n/i18n";
import { startCheckText } from "./startCheckText";
import { OriginalMessage } from "../ui/ServiceMessage";
import { canDismissStartupWarnings, dismissStartupWarningsToday, startupWarningsDismissedToday } from "../../state/startupWarningReminder";

export function useStartCheck(notifyError: (message: string) => void) {
  const { locale } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [preflightDialog, setPreflightDialog] = useState<TunPreflightSnapshot | null>(null);
  const [preflightDialogOpen, setPreflightDialogOpen] = useState(false);
  const [showPreflightDetails, setShowPreflightDetails] = useState(false);
  const [dismissWarningsToday, setDismissWarningsToday] = useState(false);
  const preflightResolver = useRef<((confirmed: boolean) => void) | null>(null);
  const handleTunPreflight = useCallback((snapshot: TunPreflightSnapshot) => {
    if (canDismissStartupWarnings(snapshot) && startupWarningsDismissedToday()) {
      return Promise.resolve(true);
    }
    return new Promise<boolean>((resolve) => {
      preflightResolver.current?.(false);
      preflightResolver.current = resolve;
      setShowPreflightDetails(false);
      setDismissWarningsToday(false);
      setPreflightDialog(snapshot);
      setPreflightDialogOpen(true);
    });
  }, []);
  const closeTunPreflight = useCallback((confirmed: boolean) => {
    if (confirmed && dismissWarningsToday && preflightDialog && canDismissStartupWarnings(preflightDialog)) {
      if (!dismissStartupWarningsToday()) {
        notifyError(text("无法保存今日免提醒设置，本次仍将继续启动。", "Could not save today's reminder preference. Startup will still continue."));
      }
    }
    const resolve = preflightResolver.current;
    preflightResolver.current = null;
    setPreflightDialogOpen(false);
    resolve?.(confirmed);
  }, [dismissWarningsToday, preflightDialog, notifyError, locale]);
  useEffect(() => () => preflightResolver.current?.(false), []);
  const preflightIssues = preflightDialog?.issues ?? [];
  const blockerCount = preflightIssues.filter((issue) => issue.level === "blocker").length;
  const warningCount = preflightIssues.filter((issue) => issue.level === "warning").length;
  const dialog = (
    <DialogBackdrop isOpen={preflightDialogOpen} onOpenChange={open => !open && closeTunPreflight(false)}>
      <Modal.Container size="md" placement="center">
        <Modal.Dialog className="tun-preflight-dialog">

          <Modal.Header><Modal.Heading>
            <span className={`tun-preflight-title${blockerCount > 0 ? " is-blocked" : ""}`}>
              {blockerCount > 0 ? <ShieldAlert size={17} /> : <TriangleAlert size={17} />}
              {blockerCount > 0
                ? text("虚拟网卡暂时无法启动", "Virtual NIC cannot start yet")
                : text("检测到启动风险", "Startup risks detected")}
            </span>
          </Modal.Heading></Modal.Header>
          <Modal.Body>
            {preflightDialog && (
              <div className="tun-preflight-content">
                <div className="tun-preflight-summary">
                  <Chip color={blockerCount > 0 ? "danger" : "warning"} variant="soft" size="sm">
                    {blockerCount > 0
                      ? text(`${blockerCount} 项阻止启动`, `${blockerCount} blocking issue${blockerCount === 1 ? "" : "s"}`)
                      : text(`${warningCount} 项风险提示`, `${warningCount} warning${warningCount === 1 ? "" : "s"}`)}
                  </Chip>
                  <span>
                    {blockerCount > 0
                      ? text(
                        "检查已在网络接管前完成；系统代理、路由、WFP 和虚拟网卡均未修改。",
                        "HypoMux has not changed your system proxy, routes, WFP filters or virtual adapter.",
                      )
                      : text(
                        "可以继续，但当前网络环境可能影响独立出口、兼容性或聚合效果。",
                        "You can continue, but some links may share an exit or fail to connect.",
                      )}
                  </span>
                </div>
                {showPreflightDetails && (
                  <div className="tun-preflight-evidence" aria-label={text("预检详情", "Preflight details")}>
                    <span>{text("聚合核心", "Aggregation Core")} <strong>{preflightDialog.engine_available ? text("已找到", "Found") : text("缺失", "Missing")}</strong></span>
                    <span>{text("TUN 侧车", "TUN sidecar")} <strong>{preflightDialog.sing_box_available ? text("已找到", "Found") : text("缺失", "Missing")}</strong></span>
                    <span>WFP <strong>{preflightDialog.wfp_ready ? text("可用", "Available") : text("兼容模式", "Compatibility mode")}</strong></span>
                    <span>{text("核心通道", "Core channel")} <strong>{preflightDialog.privilege_broker_available ? text("可用", "Available") : text("不可用", "Unavailable")}</strong></span>
                  </div>
                )}
                <div className="tun-preflight-issues">
                  {preflightIssues.map((issue, index) => {
                    const copy = startCheckText(issue, locale, preflightDialog.foreign_tun);
                    return <div className={`tun-preflight-issue is-${issue.level}`} key={`${issue.code}-${index}`}>
                      <span className="tun-preflight-issue-icon">
                        {issue.level === "blocker"
                          ? <ShieldAlert size={17} />
                          : <TriangleAlert size={17} />}
                      </span>
                      <div>
                        <strong>{copy.title}</strong>
                        {(showPreflightDetails || (copy.original && issue.level === "blocker")) && <p>{copy.detail}</p>}
                        {showPreflightDetails && copy.original && (
                          <OriginalMessage message={copy.original} code={issue.code} />
                        )}
                      </div>
                    </div>;
                  })}
                </div>
                {canDismissStartupWarnings(preflightDialog) && (
                  <div>
                    <Checkbox isSelected={dismissWarningsToday} onChange={checked => setDismissWarningsToday(checked)}>
                      <Checkbox.Content>
                        <Checkbox.Control><Checkbox.Indicator /></Checkbox.Control>
                        <Label>{text("今日内不再提醒", "Don't remind me again today")}</Label>
                      </Checkbox.Content>
                    </Checkbox>
                    <p className="tun-preflight-reminder-hint">{text(
                      "勾选并点击“继续”后，今日不再弹出启动风险提示；明日自动恢复。启动检查和阻断性错误不受影响。",
                      "Select this option and choose Continue to hide warnings until tomorrow. Checks still run and blocking issues will always appear.",
                    )}</p>
                  </div>
                )}
              </div>
            )}
          </Modal.Body>
          <Modal.Footer>
            <Button onPress={() => setShowPreflightDetails((value) => !value)} variant="ghost" size="sm">
              {showPreflightDetails ? text("收起详情", "Hide details") : text("查看详情", "View details")}
            </Button>
            <Button onPress={() => closeTunPreflight(false)} variant="secondary" size="sm">
              {text("返回修改", "Go back")}
            </Button>
            {blockerCount > 0 ? (
              <Tooltip delay={250}>
                <Tooltip.Trigger role="group" aria-label={text("存在必须先处理的阻断项", "Blocking issues must be resolved first")}>
                  <Button isDisabled size="sm">
                    {text("继续", "Continue")}
                  </Button>
                </Tooltip.Trigger>
                <Tooltip.Content>{text("存在必须先处理的阻断项", "Blocking issues must be resolved first")}</Tooltip.Content>
              </Tooltip>
            ) : (
              <Button onPress={() => closeTunPreflight(true)} size="sm">
                {text("继续", "Continue")}
              </Button>
            )}
          </Modal.Footer>
        </Modal.Dialog>
      </Modal.Container>
    </DialogBackdrop>
  );
  return { confirm: handleTunPreflight, dialog };
}

import { Button, Toast, type ToastContentValue } from "@heroui/react";
import { createContext, useCallback, useContext, useEffect, useMemo, useState, type PropsWithChildren } from "react";
import { useI18n } from "../../i18n/i18n";
import { defaultAppearance } from "../../theme/appearance.presets";
import type { NotificationPlacement } from "../../theme/appearance.types";
import { useMotionMode } from "../../theme/motion";
import { resolveNotificationErrorCode } from "./errorCodes";
import { prepareNotificationMessage, type NotificationIntent, type NotificationLocale } from "./notificationMessage";
import { NotificationDetails, type DiagnosticDetails } from "./NotificationDetails";
import "./notifications.css";

export type AppNotificationInput = {
  title: string;
  message?: string;
  intent?: NotificationIntent;
  action?: { label: string; onClick: () => void };
  timeout?: number;
  dedupeKey?: string;
  code?: string;
};

type AppNotification = {
  title: string;
  summary: string;
  detail?: string;
  variant: ToastContentValue["variant"];
  code?: string;
  action?: AppNotificationInput["action"];
  occurrences: number;
};

const variants = { info: "accent", success: "success", warning: "warning", error: "danger" } as const;

// Each window owns its queue. HeroUI manages stack layout, timers, visibility and focus.
// Keep only active keys here so a retry can replace a toast even during its exit.
function createNotifications() {
  const queue = new Toast.Queue<AppNotification>({ maxVisibleToasts: 3 });
  const active = new Map<string, { key: string; occurrences: number }>();
  const isActive = (key: string) => [...active.values()].some(entry => entry.key === key);

  function send(input: AppNotificationInput, locale: NotificationLocale) {
    const { title, action, intent = "info", message = "" } = input;
    const { summary, detail } = prepareNotificationMessage(message, intent, locale);
    const id = input.dedupeKey ?? `${intent}:${title}:${summary}`;
    const previous = active.get(id);
    const occurrences = (previous?.occurrences ?? 0) + 1;
    const code = input.code ?? (intent === "error" ? resolveNotificationErrorCode({ ...input, message }) : undefined);
    const content: AppNotification = {
      title, summary, detail: detail ? message.trim() : undefined, variant: variants[intent], code, action, occurrences,
    };
    const timeout = input.timeout ?? (action ? 0 : intent === "success" ? 3200 : intent === "info" ? 4200 : 0);
    if (previous && queue.update(previous.key, content, { timeout })) {
      previous.occurrences = occurrences;
      return;
    }

    // maxVisibleToasts limits rendering only. Bound the backlog as well.
    const oldest = active.values().next().value;
    if (active.size >= 5 && oldest) queue.close(oldest.key);
    const key = queue.add(content, { timeout, onClose: () => active.delete(id) });
    active.set(id, { key, occurrences });
  }
  function actOn(key: string, action: () => void) {
    // React Aria keeps closing toasts mounted for their exit animation.
    if (!isActive(key)) return;
    queue.close(key);
    action();
  }
  return { queue, send, actOn, isActive };
}

type NotificationContext = Pick<ReturnType<typeof createNotifications>, "queue" | "actOn" | "isActive"> & {
  notify: (input: AppNotificationInput) => void;
};

const AppNotificationContext = createContext<NotificationContext | null>(null);

export function AppNotificationProvider({ children }: PropsWithChildren) {
  const { locale } = useI18n();
  const [{ queue, send, actOn, isActive }] = useState(createNotifications);
  useEffect(() => () => queue.destroy(), [queue]);
  const notify = useCallback((input: AppNotificationInput) => send(input, locale), [locale, send]);
  const value = useMemo(() => ({ notify, queue, actOn, isActive }), [notify, queue, actOn, isActive]);
  return <AppNotificationContext.Provider value={value}>{children}</AppNotificationContext.Provider>;
}

export function useAppNotifications() {
  const context = useContext(AppNotificationContext);
  if (!context) throw new Error("useAppNotifications must be used inside AppNotificationProvider");
  return context;
}

export function AppNotificationCenter({ placement = defaultAppearance.notificationPlacement }: { placement?: NotificationPlacement }) {
  const { queue, actOn, isActive } = useAppNotifications();
  const motion = useMotionMode();
  const en = useI18n().locale === "en";
  const [details, setDetails] = useState<DiagnosticDetails | null>(null);
  const detailLabel = en ? "Details" : "详情";

  useEffect(() => {
    if (!details) return;
    queue.pauseAll();
    return () => queue.resumeAll();
  }, [details, queue]);

  return <div onKeyDownCapture={event => {
    if (event.key !== "Escape" || !(event.target instanceof Element)) return;
    const key = event.target.closest<HTMLElement>("[data-toast-key]")?.dataset.toastKey;
    if (key) {
      event.stopPropagation();
      queue.close(key);
    }
  }}>
    <Toast.Provider queue={queue} placement={placement} width={348} aria-label={en ? "Notifications" : "通知"}>
      {({ toast }) => {
        // HeroUI fixes exitDuration when the queue is created. Skip departing
        // rows here so a live preference change preserves active timers.
        if (motion !== "standard" && !isActive(toast.key)) return <></>;
        const item = toast.content;
        const showDetails = () => setDetails({ title: item.title, message: item.detail ?? item.summary, code: item.code });
        const action = item.action;
        return (
          <Toast toast={toast} variant={item.variant} className="app-toast" data-toast-key={toast.key}>
            <Toast.Indicator variant={item.variant} />
            <Toast.Content>
              <Toast.Title>
                {item.title}
                {item.occurrences > 1 && <span className="toast-count"> ×{item.occurrences}</span>}
              </Toast.Title>
              {item.summary && <Toast.Description>{item.summary}</Toast.Description>}
              {(item.code || (item.detail && action)) && <div className="toast-meta">
                {item.code && <span data-copyable>{item.code}</span>}
                {item.detail && action && <Button size="sm" variant="ghost" onPress={showDetails}>
                  {detailLabel}
                </Button>}
              </div>}
            </Toast.Content>
            {action ? (
              <Toast.ActionButton size="sm" variant="secondary" onPress={event => {
                // Pointer retries must not transfer keyboard focus to the result toast.
                if (event.target instanceof HTMLElement && ["mouse", "touch", "pen"].includes(event.pointerType)) {
                  event.target.blur();
                }
                actOn(toast.key, action.onClick);
              }}>
                {action.label}
              </Toast.ActionButton>
            ) : item.detail && (
              <Toast.ActionButton size="sm" variant="secondary" onPress={showDetails}>
                {detailLabel}
              </Toast.ActionButton>
            )}
            <Toast.CloseButton aria-label={en ? "Dismiss notification" : "关闭通知"} />
          </Toast>
        );
      }}
    </Toast.Provider>
    <NotificationDetails details={details} onClose={() => setDetails(null)}
      onClear={queue.visibleToasts.length > 1 ? () => queue.clear() : undefined} />
  </div>;
}

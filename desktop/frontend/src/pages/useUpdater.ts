import { useLayoutEffect, useRef, useState } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { usePageActiveRef } from "../components/shell/PageActivity";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";
import { appServices, type UpdateCheckResult, type UpdateProgress } from "../platform/services";
import { designPreviewEnabled } from "../preview/enabled";

type Panel = { kind: "local" } | { kind: "checked"; result: UpdateCheckResult } | { kind: "failure"; detail: string };

export function useUpdater() {
  const { locale, t } = useI18n();
  const { notify } = useAppNotifications();
  const activePage = usePageActiveRef();
  const [panel, setPanel] = useState<Panel>({ kind: "local" });
  const [open, setOpen] = useState(false);
  const [checking, setChecking] = useState(false);
  const [progress, setProgress] = useState<UpdateProgress | null>(null);
  const [canRedownload, setCanRedownload] = useState(false);
  const [installError, setInstallError] = useState("");
  const generation = useRef(0);
  const busy = useRef(false);
  const stopProgress = useRef<(() => void) | null>(null);
  const offer = panel.kind === "checked" && panel.result.available ? panel.result.release : undefined;
  const errorText = (error: unknown) =>
    (error instanceof Error ? error.message : String(error ?? "")).trim() || t("about_update_unknown_error");

  useLayoutEffect(() => () => {
    generation.current++;
    stopProgress.current?.();
  }, []);

  const showNotes = () => {
    if (busy.current || progress) return;
    setPanel({ kind: "local" });
    setInstallError("");
    setOpen(true);
  };

  const close = () => {
    if (progress) return;
    // A dismissed retry must not open a dialog over a different page.
    generation.current++;
    busy.current = false;
    setChecking(false);
    setOpen(false);
  };

  const check = async () => {
    if (busy.current || progress) return;
    busy.current = true;
    const owner = ++generation.current;
    setCanRedownload(false);
    setInstallError("");
    setChecking(true);
    try {
      const result = await appServices.updater.check();
      if (owner !== generation.current || !activePage.current) return;
      setPanel({ kind: "checked", result });
      setOpen(true);
    } catch (error) {
      if (owner !== generation.current || !activePage.current) return;
      setPanel({ kind: "failure", detail: errorText(error) });
      setOpen(true);
    } finally {
      if (owner === generation.current) {
        busy.current = false;
        setChecking(false);
      }
    }
  };

  const install = async (fresh = false) => {
    if (!offer || progress || busy.current) return;
    busy.current = true;
    const owner = ++generation.current;
    setProgress({ state: "starting", downloaded: 0, total: offer.installer_size });
    setInstallError("");
    const stop = startSerialPoll(async () => {
      const current = await appServices.updater.progress();
      if (owner !== generation.current || stopProgress.current !== stop) return;
      if (current.state === "verifying" || current.state === "downloading") setProgress(current);
    }, 250, { immediate: true });
    stopProgress.current = stop;
    try {
      // Resolve a fresh agent credential on each attempt. Redownloading the
      // package itself is a separate, explicit user action.
      const artifact = fresh
        ? await appServices.updater.redownload(offer)
        : await appServices.updater.download(offer);
      if (owner !== generation.current) return;
      stopProgress.current = null;
      stop();
      setCanRedownload(true);
      setProgress({ state: "installing", downloaded: offer.installer_size, total: offer.installer_size });
      await appServices.updater.installAndQuit(artifact);
      if (owner !== generation.current) return;
      if (designPreviewEnabled()) {
        setProgress(null);
        setOpen(false);
        return;
      }
      notify({ title: locale === "en" ? "Download complete" : "下载完成", message: t("about_update_installing"), intent: "success" });
    } catch (error) {
      if (owner !== generation.current) return;
      const message = errorText(error);
      setInstallError(message);
      setProgress(null);
      notify({ title: locale === "en" ? "Update incomplete" : "更新未完成", message, intent: "error" });
    } finally {
      stop();
      if (owner === generation.current) {
        stopProgress.current = null;
        busy.current = false;
      }
    }
  };

  return { open, panel, checking, offer, progress, canRedownload, installError, showNotes, check, close, install };
}

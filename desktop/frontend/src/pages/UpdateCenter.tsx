import { Button, Modal, ProgressBar, Spinner } from "@heroui/react";
import { ArrowRight, Check, CloudOff, Download, FileText, RefreshCw, X } from "lucide-react";
import { useLayoutEffect, useRef } from "react";
import { DialogBackdrop } from "../components/ui/Surfaces";
import { ServiceMessage } from "../components/ui/ServiceMessage";
import { useI18n } from "../i18n/i18n";
import type { UpdateProgress } from "../platform/services";
import { productInfo } from "../product";
import { installedNotes, ReleaseNotes, versionNumber } from "./ReleaseNotes";
import { useUpdater } from "./useUpdater";
import "./update.css";

function size(bytes: number) {
  if (bytes < 1024) return bytes + " B";
  if (bytes < 1048576) return (bytes / 1024).toFixed(1) + " KiB";
  return (bytes / 1048576).toFixed(1) + " MiB";
}

function Transfer({ progress }: { progress: UpdateProgress }) {
  const { locale } = useI18n();
  const { state, downloaded, total, message } = progress;
  const complete = state === "verifying" || state === "installing";
  const value = complete ? 100 : total > 0 ? Math.max(0, Math.min(99, Math.floor(downloaded * 100 / total))) : undefined;
  return (
    <div className="update-transfer">
      <div>
        <span>{state === "downloading" && message && <b>{message}</b>}
          {size(complete && total ? total : downloaded)}{!complete && total > 0 && " / " + size(total)}
        </span>
        {value !== undefined && <strong>{value}%</strong>}
      </div>
      <ProgressBar aria-label={locale === "en" ? "Download progress" : "下载进度"} value={value} isIndeterminate={value === undefined}>
        <ProgressBar.Track><ProgressBar.Fill /></ProgressBar.Track>
      </ProgressBar>
    </div>
  );
}

export function UpdateCenter({ reading }: { reading: boolean }) {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const { panel, open: requested, checking, offer, progress, canRedownload, installError, showNotes, check, close, install } = useUpdater();
  // A check can finish while the user is reading a document. Keep its result until they close it.
  const open = requested && !reading;
  const titleRef = useRef<HTMLDivElement>(null);
  const bodyRef = useRef<HTMLDivElement>(null);
  const result = panel.kind === "checked" ? panel.result : undefined;
  const current = versionNumber(result?.current_version || productInfo.version);
  const version = offer ? versionNumber(offer.tag_name) : current;
  // A preview build can be ahead of the stable channel. Never label another
  // release's notes as the notes for the installed version.
  const matching = result?.release && versionNumber(result.release.tag_name) === version ? result.release : undefined;
  const notes = offer ? offer.notes : installedNotes(current, locale) || matching?.notes;
  const history = text("更新日志", "Release notes");
  const title = offer ? t("about_update_available_title")
    : panel.kind === "failure" ? text("检查更新失败", "Update check failed")
    : result ? text("已是最新版本", "You're up to date") : history;
  const Icon = offer ? Download : panel.kind === "failure" ? CloudOff : result ? Check : FileText;
  const closeLabel = text("关闭", "Close");
  const checkLabel = checking ? t("about_checking_update") : t("about_check_update");
  const stage = progress?.state === "installing" ? text("正在启动安装程序…", "Starting installer…")
    : progress?.state === "verifying" ? text("正在验证安装包…", "Verifying installer…")
    : progress?.state === "starting" ? text("正在准备下载…", "Preparing download…")
    : text("正在下载…", "Downloading…");

  useLayoutEffect(() => {
    if (!open) return;
    // Autofocusing a link near the end of a long log scrolls it past the
    // opening section. Anchor focus before paint, only on a new document.
    titleRef.current?.focus({ preventScroll: true });
    if (bodyRef.current) bodyRef.current.scrollTop = bodyRef.current.scrollLeft = 0;
  }, [open, panel]);

  function startInstall(fresh = false) {
    // Both footer actions disappear or become disabled during the transfer.
    // Keep keyboard focus in the dialog so Escape works again after a failure.
    titleRef.current?.focus({ preventScroll: true });
    void install(fresh);
  }

  const checkButton = (
    <Button className="about-update" variant="primary" isPending={checking} aria-busy={checking} onPress={check}>
      {checking ? <Spinner aria-hidden="true" color="current" size="sm" /> : <RefreshCw size={16} aria-hidden="true" />}
      {checkLabel}
    </Button>
  );

  return (
    <div className="about-actions">
      <Button variant="ghost" className="about-history" isDisabled={checking} onPress={showNotes}>
        {history}
      </Button>
      {checkButton}
      <DialogBackdrop isOpen={open} isDismissable={!progress} isKeyboardDismissDisabled={!!progress}
        onOpenChange={next => { if (!next) close(); }}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="update-dialog" data-view={offer ? "offer" : panel.kind}>
            <Modal.Header>
              <span className="update-symbol"><Icon size={23} aria-hidden="true" /></span>
              <div className="update-heading">
                <Modal.Heading ref={titleRef} tabIndex={0}>{title}</Modal.Heading>
                <div className="update-version">
                  <span>{productInfo.name} v{current}</span>
                  {offer && <>
                    <ArrowRight size={14} aria-hidden="true" />
                    <strong>v{version}</strong>
                    {offer.installer_size > 0 && <span className="update-size">{size(offer.installer_size)}</span>}
                  </>}
                </div>
              </div>
              {!progress && <Button isIconOnly variant="ghost" aria-label={closeLabel} size="sm" onPress={close}>
                <X size={17} aria-hidden="true" />
              </Button>}
            </Modal.Header>
            {panel.kind === "failure" ? (
              <Modal.Body ref={bodyRef} className="check-failure">
                <p>{text("暂时无法获取版本信息。请稍后重试，或查看本机的更新日志。", "Version information is unavailable. Try again later or read the installed release notes.")}</p>
                <p className="update-error" data-copyable><ServiceMessage message={panel.detail} fallback="Could not check for updates. Check your connection and try again." /></p>
              </Modal.Body>
            ) : (
              <Modal.Body ref={bodyRef} className="update-notes" data-copyable role="region"
                aria-label={t("about_update_notes_label")} tabIndex={0}>
                <ReleaseNotes notes={notes} version={version} pageURL={matching?.page_url} />
              </Modal.Body>
            )}
            <Modal.Footer>
              {offer ? <>
                {installError && <div className="update-error" role="alert" data-copyable>
                  <ServiceMessage message={installError} fallback="The update could not finish. Check the details before retrying." />
                </div>}
                {progress ? <Transfer progress={progress} /> : !installError && (
                  <p className="update-hint">{t("about_update_download_hint")}</p>
                )}
                {!progress && <Button variant="ghost" onPress={close}>{t("about_update_later")}</Button>}
                {!progress && canRedownload && <Button variant="secondary" onPress={() => startInstall(true)}>
                  {text("重新下载安装包", "Download again")}
                </Button>}
                <Button variant="primary" isDisabled={!!progress} aria-live="polite" aria-busy={!!progress} onPress={() => startInstall()}>
                  {progress ? <Spinner size="sm" color="current" aria-hidden="true" /> : <Download size={16} aria-hidden="true" />}
                  {progress ? stage : t("about_update_now")}
                </Button>
              </> : panel.kind === "failure" ? <>
                <Button variant="ghost" isDisabled={checking} onPress={showNotes}>{history}</Button>
                <Button className="about-update" isPending={checking} aria-busy={checking} onPress={check}>
                  {checking ? <Spinner aria-hidden="true" color="current" size="sm" /> : <RefreshCw size={16} aria-hidden="true" />}
                  {checking ? checkLabel : text("重新检查", "Try again")}
                </Button>
              </> : <>
                <Button variant="secondary" onPress={close}>{text("完成", "Done")}</Button>
                {!result && checkButton}
              </>}
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </div>
  );
}

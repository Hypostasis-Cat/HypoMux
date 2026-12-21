import { Notice } from "../components/ui/Notice";
import { Panel, DialogBackdrop } from "../components/ui/Surfaces";
import { Button, Chip, Link, Modal, Spinner } from "@heroui/react";
import { CodeXml, FileBadge, Globe, Heart, RefreshCw, ShieldCheck, type LucideIcon } from "lucide-react";
import ReactMarkdown from "react-markdown";
import remarkGfm from "remark-gfm";
import { designPreviewEnabled } from "../preview/enabled";
import "./about.css";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { desktopPlatform } from "../platform/desktop";
import { appServices, type UpdateCheckResult } from "../platform/services";
import { productInfo } from "../product";
import { useLayoutEffect, useRef, useState, type ReactNode, type RefObject } from "react";
import { useI18n } from "../i18n/i18n";
import { startSerialPoll } from "../platform/serialPoll";

function ExternalLink({ href, className, children }: { href: string; className?: string; children: ReactNode }) {
  return (
    <Link href={href} className={className} target="_blank" rel="noopener noreferrer"
      onClick={event => {
        if (designPreviewEnabled()) return;
        event.preventDefault();
        void desktopPlatform.openURL(href);
      }}>
      {children}
    </Link>
  );
}

function ProjectLink({ href, tone, icon: Icon, children }: {
  href: string;
  tone: "website" | "source" | "support";
  icon: LucideIcon;
  children: ReactNode;
}) {
  return (
    <ExternalLink href={href} className={"project-link project-" + tone}>
      <span className="project-symbol"><Icon size={18} aria-hidden="true" /></span>
      {children}
      <Link.Icon />
    </ExternalLink>
  );
}

function ReleaseNotes({
  notes,
  emptyText,
  scrollRef,
}: {
  notes?: string;
  emptyText: string;
  scrollRef: RefObject<HTMLDivElement | null>;
}) {
  const value = notes?.trim() || emptyText;
  return (
    <div ref={scrollRef} className="update-notes">
      <ReactMarkdown
        remarkPlugins={[remarkGfm]}
        skipHtml
        components={{
          // External images stay inert. Only web links can reach the desktop browser.
          img: ({ alt }) => <span>{alt || ""}</span>,
          a: ({ href, children }) =>
            /^https?:\/\//i.test(href ?? "") ? (
              <Link className="inline-link" href={href}
                onClick={(event) => {
                  event.preventDefault();
                  if (href) void desktopPlatform.openURL(href);
                }}>
                {children}
              </Link>
            ) : (
              <span>{children}</span>
            ),
        }}
      >
        {value}
      </ReactMarkdown>
    </div>
  );
}

export function AboutPage() {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const [checking, setChecking] = useState(false);
  const [downloading, setDownloading] = useState(false);
  const [downloadPercent, setDownloadPercent] = useState(0);
  const [updateStage, setUpdateStage] = useState("downloading");
  const [canRedownload, setCanRedownload] = useState(false);
  const [updateError, setUpdateError] = useState("");
  const view = useRef(0);
  const activeRequest = useRef(false);
  const stopProgress = useRef<(() => void) | null>(null);
  const [update, setUpdate] = useState<UpdateCheckResult | null>(null);
  const [updateDialogOpen, setUpdateDialogOpen] = useState(false);
  const updateDialogTitleRef = useRef<HTMLDivElement>(null);
  const updateDialogContentRef = useRef<HTMLDivElement>(null);
  const updateNotesRef = useRef<HTMLDivElement>(null);
  const { notify: pushNotification } = useAppNotifications();

  useLayoutEffect(() => () => {
    view.current++;
    stopProgress.current?.();
  }, []);

  useLayoutEffect(() => {
    if (!updateDialogOpen) return;

    // Opening a modal moves focus into it. When the first focusable
    // release-note link is far down the Markdown, that focus can scroll both
    // the dialog content and its nested notes pane to the bottom. Anchor focus
    // at the title and reset both scroll containers before the frame is shown.
    // The title must also be tabbable so the subsequent autofocus keeps it here.
    updateDialogTitleRef.current?.focus({ preventScroll: true });
    if (updateDialogContentRef.current) {
      updateDialogContentRef.current.scrollTop = 0;
      updateDialogContentRef.current.scrollLeft = 0;
    }
    if (updateNotesRef.current) {
      updateNotesRef.current.scrollTop = 0;
      updateNotesRef.current.scrollLeft = 0;
    }
  }, [updateDialogOpen, update?.release.tag_name]);

  const notify = (title: string, body: string, intent: "success" | "error" | "info" = "info") => {
    pushNotification({ title, message: body, intent, dedupeKey: `about:${intent}:${title}` });
  };

  const checkForUpdates = async () => {
    if (designPreviewEnabled()) {
      notify(t("about_check_update"), text("当前为界面预览，请在桌面应用中检查更新。", "Check for updates in the desktop app."));
      return;
    }
    if (activeRequest.current || downloading) return;
    activeRequest.current = true;
    const owner = view.current;
    setCanRedownload(false);
    setUpdateError("");
    setChecking(true);
    try {
      const result = await appServices.updater.check();
      if (owner !== view.current) return;
      if (result.available) {
        setUpdate(result);
        setUpdateDialogOpen(true);
      } else {
        setUpdateDialogOpen(false);
        setUpdate(null);
        notify(
          text("已是最新版本", "You're up to date"),
          text(`当前版本：v${result.current_version}`, `Current version: v${result.current_version}`),
          "success",
        );
      }
    } catch (error) {
      if (owner !== view.current) return;
      notify(text("检查更新失败", "Update check failed"), String(error), "error");
    } finally {
      activeRequest.current = false;
      if (owner === view.current) setChecking(false);
    }
  };

  const installUpdate = async (fresh = false) => {
    if (!update || downloading || activeRequest.current) return;
    activeRequest.current = true;
    const owner = view.current;
    setDownloading(true);
    setDownloadPercent(0);
    setUpdateStage("downloading");
    setUpdateError("");
    let polling = true;
    const stop = startSerialPoll(() =>
      appServices.updater.progress().then(progress => {
        if (!polling || owner !== view.current) return;
        if (progress.state === "verifying" || progress.state === "downloading") {
          setUpdateStage(progress.state);
        }
        if (progress.total > 0) {
          setDownloadPercent(Math.min(99, Math.floor(progress.downloaded * 100 / progress.total)));
        }
      }), 250, { immediate: true });
    stopProgress.current = stop;
    try {
      // The agent owns the verified cache. Resolve a current credential on
      // every retry so an expired or invalidated ID cannot trap this dialog.
      const artifact = fresh
        ? await appServices.updater.redownload(update.release)
        : await appServices.updater.download(update.release);
      if (owner !== view.current) return;
      polling = false;
      stop();
      setCanRedownload(true);
      setDownloadPercent(100);
      setUpdateStage("installing");
      await appServices.updater.installAndQuit(artifact);
      if (owner === view.current) notify(text("下载完成", "Download complete"), t("about_update_installing"), "success");
    } catch (error) {
      if (owner !== view.current) return;
      setUpdateError(String(error));
      notify(text("更新未完成", "Update incomplete"), String(error), "error");
      setDownloading(false);
      setDownloadPercent(0);
    } finally {
      polling = false;
      stop();
      stopProgress.current = null;
      activeRequest.current = false;
    }
  };

  return (
    <main className="about-page" aria-labelledby="about-title">
      <Panel className="about-banner">
        <div className="about-identity">
          <img src="/brand.svg" alt="" width="76" height="76" className="about-logo" />
          <div className="about-brand">
            <div className="about-name">
              <h1 id="about-title" aria-label={text("关于 HypoMux", "About HypoMux")}>{productInfo.name}</h1>
              <Chip size="sm" color="accent" variant="soft">
                <span className="visually-hidden">{text("当前版本", "Current version")} </span>v{productInfo.version}
              </Chip>
            </div>
            <p>{t("about_intro")}</p>
          </div>
          <Button className="about-update" variant="primary" isDisabled={checking} isPending={checking} onPress={checkForUpdates}>
            {checking ? <Spinner aria-hidden="true" size="sm" /> : <RefreshCw size={16} aria-hidden="true" />}
            {checking ? t("about_checking_update") : t("about_check_update")}
          </Button>
        </div>
        <nav className="about-links" aria-label={text("项目链接", "Project links")}>
          <ProjectLink href={productInfo.website} icon={Globe} tone="website">
            {text("官方网站", "Website")}
          </ProjectLink>
          <ProjectLink href={productInfo.repository} icon={CodeXml} tone="source">GitHub</ProjectLink>
          <ProjectLink href={productInfo.sponsor[locale]} icon={Heart} tone="support">
            {text("前往官网赞助", "Sponsor HypoMux")}
          </ProjectLink>
        </nav>
      </Panel>

      <div className="about-information">
        <Panel className="about-notice" aria-labelledby="about-notice-title">
          <h2 id="about-notice-title"><ShieldCheck size={20} aria-hidden="true" />{t("about_notice_title")}</h2>
          <p>{t("about_notice_text")}</p>
        </Panel>

        <Panel className="about-signing" aria-labelledby="about-signing-title">
          <header className="signing-heading">
            <h2 id="about-signing-title"><FileBadge size={20} aria-hidden="true" />{t("about_signpath_title")}</h2>
            <img src="/support/SignPath/SignPath.png" alt="SignPath" width="248" height="50" className="signing-logo" />
          </header>
          <p>
            {text("Windows 代码签名由", "Free Windows code signing is provided by")}{" "}
            <ExternalLink href="https://signpath.io/">SignPath.io</ExternalLink>
            {text(" 免费提供，证书由 ", "; the certificate is issued by ")}
            <ExternalLink href="https://signpath.org/">SignPath Foundation</ExternalLink>
            {text(" 颁发。感谢他们对 HypoMux 与开源软件的支持。", ". Thank you for supporting HypoMux and open-source software.")}
          </p>
          <p>
            {text(
              "HypoMux 的官方 Windows 发布版本均由此仓库的 GitHub Actions 构建，并提交至 SignPath 进行代码签名。请仅从官方 GitHub Releases 或 CNB Release 页面下载安装包，并确认已签名版本的发布者显示为 SignPath Foundation。",
              "Official HypoMux Windows releases are built by this repository's GitHub Actions and submitted to SignPath for code signing. Download installers only from the official GitHub Releases or CNB Release page and verify that the signed publisher is SignPath Foundation.",
            )}
          </p>
        </Panel>
      </div>

      <DialogBackdrop
        isOpen={updateDialogOpen}
        onOpenChange={open => {
          if (!open && !downloading) setUpdateDialogOpen(false);
        }}>
        <Modal.Container size="lg" placement="center">
          <Modal.Dialog className="update-dialog">
            <Modal.Header><Modal.Heading ref={updateDialogTitleRef} tabIndex={0}>{t("about_update_available_title")}</Modal.Heading></Modal.Header>
            <Modal.Body ref={updateDialogContentRef}>
              <p className="update-summary">
                {text("当前版本", "Current version")}: v{update?.current_version}<br />
                {text("最新版本", "Latest version")}: v{update?.release.tag_name.replace(/^v/i, "")}
              </p>
              <strong>{t("about_update_notes_label")}</strong>
              <ReleaseNotes notes={update?.release.notes} emptyText={t("about_update_notes_empty")} scrollRef={updateNotesRef} />
              <p>{t("about_update_download_hint")}</p>
              {updateError && <Notice intent="error">{updateError}</Notice>}
            </Modal.Body>
            <Modal.Footer>
              <Button isDisabled={downloading} onPress={() => setUpdateDialogOpen(false)} variant="secondary" size="sm">{t("about_update_later")}</Button>
              {!downloading && canRedownload && (
                <Button
                  onPress={() => void installUpdate(true)}
                  variant="secondary"
                  size="sm">{text("重新下载安装包", "Download again")}</Button>
              )}
              <Button isDisabled={downloading} onPress={() => void installUpdate()} size="sm">{downloading ? <Spinner aria-hidden="true" size="sm" /> : undefined}
                {downloading
                  ? updateStage === "installing"
                    ? text("正在启动安装程序…", "Starting installer…")
                    : updateStage === "verifying"
                      ? text("正在验证安装包…", "Verifying installer…")
                      : t("about_update_downloading", { percent: downloadPercent })
                  : t("about_update_now")}
              </Button>
            </Modal.Footer>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </main>
  );
}

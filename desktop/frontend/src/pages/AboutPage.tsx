import { Panel } from "../components/ui/Surfaces";
import { Chip, Disclosure, Link } from "@heroui/react";
import { CodeXml, FileBadge, Globe, Heart, ShieldCheck, type LucideIcon } from "lucide-react";
import type { ReactNode } from "react";
import { designPreviewEnabled } from "../preview/enabled";
import { desktopPlatform } from "../platform/desktop";
import { productInfo } from "../product";
import { useI18n } from "../i18n/i18n";
import { UpdateCenter } from "./UpdateCenter";
import interLicense from "../../Inter Font License.txt?raw";
import notoLicense from "../../Noto Sans SC License.txt?raw";
import "./about.css";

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

export function AboutPage() {
  const { locale, t } = useI18n();
  const text = (zh: string, en: string) => locale === "en" ? en : zh;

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
          <UpdateCenter />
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

      <Disclosure className="font-licenses">
        <Disclosure.Heading level={2}>
          <Disclosure.Trigger>
            <Disclosure.Indicator />{text("字体许可", "Font licenses")}
          </Disclosure.Trigger>
        </Disclosure.Heading>
        <Disclosure.Content>
          <Disclosure.Body>
            <pre data-copyable tabIndex={0} role="region" aria-label={text("字体许可全文", "Full font licenses")}>
              {notoLicense.trim()}{"\n\n"}{interLicense.trim()}
            </pre>
          </Disclosure.Body>
        </Disclosure.Content>
      </Disclosure>
    </main>
  );
}

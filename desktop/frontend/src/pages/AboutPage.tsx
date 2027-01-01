import { Button, Card, Link, Modal, Separator } from "@heroui/react";
import { BookOpen, ChevronRight, CodeXml, Copy, Globe, Heart, MessageSquareText, type LucideIcon } from "lucide-react";
import { useState, type ReactNode } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { ExternalLink } from "../components/ui/ExternalLink";
import { IconAction } from "../components/ui/IconAction";
import { DialogBackdrop, Panel } from "../components/ui/Surfaces";
import { useI18n } from "../i18n/i18n";
import { productInfo } from "../product";
import { CodeSigning, FontLicenses, PrivacyNotice, TermsOfUse } from "./AboutDocuments";
import { UpdateCenter } from "./UpdateCenter";
import "./about.css";

function Version() {
  const en = useI18n().locale === "en";
  const { notify } = useAppNotifications();
  const version = "v" + productInfo.version;
  const copy = async () => {
    try {
      await navigator.clipboard.writeText(productInfo.name + " " + version);
      notify({ title: en ? "Version copied" : "已复制版本信息", intent: "success" });
    } catch {
      notify({ title: en ? "Select the version and press Ctrl+C" : "请选中版本号并按 Ctrl+C 复制", intent: "warning" });
    }
  };
  return (
    <div className="about-version">
      <span>{en ? "Current version" : "当前版本"}</span>
      <strong data-copyable>{version}</strong>
      <IconAction label={en ? "Copy version" : "复制版本信息"} onPress={copy}><Copy size={14} /></IconAction>
    </div>
  );
}

function ProjectLink({ icon: Icon, title, href, detail }: {
  icon: LucideIcon; title: string; href: string; detail?: string;
}) {
  return (
    <ExternalLink href={href} className="about-link" aria-label={title}>
      <Icon size={17} aria-hidden="true" />
      <span>{title}</span>
      {detail && <small>{detail}</small>}
      <Link.Icon />
    </ExternalLink>
  );
}

function DocumentLink({ title, trigger, children, onOpenChange }: {
  title: string;
  trigger?: ReactNode;
  children: ReactNode;
  onOpenChange: (open: boolean) => void;
}) {
  const { locale } = useI18n();
  return (
    <Modal onOpenChange={onOpenChange}>
      <Button aria-label={title} variant="ghost" size="sm">{trigger ?? title}</Button>
      <DialogBackdrop>
        <Modal.Container size="lg" placement="center" scroll="inside">
          <Modal.Dialog className="about-document">
            <Modal.CloseTrigger aria-label={locale === "en" ? "Close" : "关闭"} />
            <Modal.Header><Modal.Heading>{title}</Modal.Heading></Modal.Header>
            <Modal.Body data-copyable role="region" aria-label={title} tabIndex={0}>
              {children}
            </Modal.Body>
          </Modal.Dialog>
        </Modal.Container>
      </DialogBackdrop>
    </Modal>
  );
}

export function AboutPage() {
  const { locale, t } = useI18n();
  const [reading, setReading] = useState(false);
  const text = (zh: string, en: string) => locale === "en" ? en : zh;
  const site = productInfo.website[locale];

  return (
    <main className="about-page" aria-labelledby="about-title">
      <header className="about-header">
        <img src="/brand.svg" alt="" width="88" height="88" />
        <div className="about-identity">
          <h1 id="about-title" aria-label={text("关于 HypoMux", "About HypoMux")}>{productInfo.name}</h1>
          <p>{t("about_intro")}</p>
        </div>
      </header>

      <Panel className="about-release" aria-label={text("版本与更新", "Version and updates")}>
        <Card.Header><Version /></Card.Header>
        <UpdateCenter reading={reading} />
      </Panel>

      <Panel className="about-project" aria-label={text("项目与支持", "Project & support")}>
        <Card.Content>
          <ProjectLink icon={Globe} title={text("官方网站", "Website")} detail="hypomux.com" href={site} />
          <Separator />
          <ProjectLink icon={BookOpen} title={text("使用文档", "Documentation")} href={site + "docs/"} />
          <Separator />
          <ProjectLink icon={CodeXml} title="GitHub" detail="Hypostasis-Cat/HypoMux" href={productInfo.repository} />
          <Separator />
          <ProjectLink icon={MessageSquareText} title={text("问题反馈", "Report an issue")} href={productInfo.repository + "/issues"} />
          <Separator />
          <ProjectLink icon={Heart} title={text("前往官网赞助", "Sponsor HypoMux")} href={productInfo.sponsor[locale]} />
        </Card.Content>
      </Panel>

      <footer className="about-footer">
        <div className="about-legal" role="group" aria-label={text("条款与许可", "Terms & licenses")}>
          <DocumentLink title={text("使用条款", "Terms of use")} onOpenChange={setReading}><TermsOfUse /></DocumentLink>
          <DocumentLink title={text("隐私说明", "Privacy notice")} onOpenChange={setReading}><PrivacyNotice /></DocumentLink>
          <DocumentLink title={text("开源许可", "Open-source license")} onOpenChange={setReading}>
            <pre lang="en">{__PROJECT_LICENSE__}</pre>
          </DocumentLink>
          <DocumentLink title={text("字体许可", "Font licenses")} onOpenChange={setReading}><FontLicenses /></DocumentLink>
        </div>
        <DocumentLink title={text("代码签名", "Code signing")} onOpenChange={setReading} trigger={<>
          {text("Windows 代码签名由", "Windows code signing by")}
          <img src="/support/SignPath/SignPath.png" alt="SignPath" width="248" height="50" />
          {text("提供", "")}
          <ChevronRight size={14} aria-hidden="true" />
        </>}>
          <CodeSigning />
        </DocumentLink>
      </footer>
    </main>
  );
}

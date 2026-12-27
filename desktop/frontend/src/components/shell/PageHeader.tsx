import { Button, Tooltip } from "@heroui/react";
import { Info } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import type { ReactNode, Ref } from "react";

type PageHeaderProps = {
  title: ReactNode;
  badge?: ReactNode;
  segments?: ReactNode;
  description?: ReactNode;
  /** Back action for a nested tool. */
  leading?: ReactNode;
  /** Right-aligned page actions; pages keep their own action wrapper. */
  actions?: ReactNode;
  /** Changing the key replays the copy's entrance when the page swaps views. */
  copyKey?: string;
  copyClassName?: string;
  titleRef?: Ref<HTMLHeadingElement>;
  /** Lets nested views move focus to the title after navigation. */
  titleFocusable?: boolean;
};

/** The one page heading used by every top-level page and tool view. */
export function PageHeader({ title, badge, segments, description, leading, actions, copyKey, copyClassName, titleRef, titleFocusable }: PageHeaderProps) {
  const { locale } = useI18n();
  return (
    <header className="page-heading">
      <div key={copyKey} className={copyClassName ? `page-heading-copy ${copyClassName}` : "page-heading-copy"}>
        {leading}
        <h1 ref={titleRef} tabIndex={titleFocusable ? -1 : undefined}>{title}</h1>
        {badge}
        {description && <Tooltip delay={250}>
          <Button className="workspace-hint" variant="ghost" size="sm" isIconOnly aria-label={locale === "en" ? "Page information" : "页面说明"}><Info size={15} /></Button>
          <Tooltip.Content placement="bottom start">{description}</Tooltip.Content>
        </Tooltip>}
      </div>
      {segments}
      {actions}
    </header>
  );
}

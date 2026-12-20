import { Tooltip } from "@fluentui/react-components";
import { Info16Regular } from "@fluentui/react-icons";
import { useI18n } from "../../i18n/i18n";
import type { ReactNode, Ref } from "react";

type PageHeaderProps = {
  title: ReactNode;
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
export function PageHeader({ title, segments, description, leading, actions, copyKey, copyClassName, titleRef, titleFocusable }: PageHeaderProps) {
  const { locale } = useI18n();
  return (
    <header className="page-heading">
      <div key={copyKey} className={copyClassName ? `page-heading-copy ${copyClassName}` : "page-heading-copy"}>
        {leading}
        <h1 ref={titleRef} tabIndex={titleFocusable ? -1 : undefined}>{title}</h1>
        {description && <Tooltip content={<>{description}</>} relationship="description" positioning="below-start">
          <button className="workspace-hint" type="button" aria-label={locale === "en" ? "Page information" : "页面说明"}><Info16Regular /></button>
        </Tooltip>}
      </div>
      {segments}
      {actions}
    </header>
  );
}

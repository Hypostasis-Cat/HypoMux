import { Link } from "@heroui/react";
import type { AriaAttributes, ReactNode } from "react";
import { designPreviewEnabled } from "../../preview/enabled";
import { desktopPlatform } from "../../platform/desktop";

type ExternalLinkProps = Pick<AriaAttributes, "aria-label"> & {
  href: string;
  className?: string;
  children: ReactNode;
};

export function ExternalLink({ href, className, children, ...aria }: ExternalLinkProps) {
  return (
    <Link {...aria} href={href} className={className} target="_blank" rel="noopener noreferrer"
      onClick={event => {
        if (designPreviewEnabled()) return;
        event.preventDefault();
        void desktopPlatform.openURL(href);
      }}>
      {children}
    </Link>
  );
}

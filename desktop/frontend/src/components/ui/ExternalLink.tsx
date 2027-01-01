import { Link } from "@heroui/react";
import type { ReactNode } from "react";
import { designPreviewEnabled } from "../../preview/enabled";
import { desktopPlatform } from "../../platform/desktop";

export function ExternalLink({ href, className, children }: { href: string; className?: string; children: ReactNode }) {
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

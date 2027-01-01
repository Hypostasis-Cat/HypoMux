import { Button, Link, Popover } from "@heroui/react";
import { BookOpen } from "lucide-react";
import { useI18n } from "../../i18n/i18n";
import { productInfo } from "../../product";
import { ExternalLink } from "../ui/ExternalLink";

export function QuickStart() {
  const { locale } = useI18n();
  const en = locale === "en";
  return (
    <Popover>
      <Button variant="ghost" size="sm" className="quick-start-trigger">
        <BookOpen size={15} aria-hidden="true" />{en ? "Quick start" : "快速开始"}
      </Button>
      <Popover.Content placement="bottom start" className="quick-start">
        <Popover.Dialog>
          <Popover.Heading>{en ? "Combine two connections" : "同时使用两条网络"}</Popover.Heading>
          <ol>
            <li>{en
              ? <>Connect Ethernet and Wi-Fi or use USB tethering for a second link. Choose <strong>Rescan</strong> and enable both links.</>
              : <>同时连接有线和 Wi-Fi，也可以用手机 USB 共享网络。点击<strong>刷新</strong>，勾选两条链路。</>}</li>
            <li>{en
              ? <>Check both links in <strong>Diagnostics</strong>. Use Virtual NIC (TUN) for most apps or System proxy for apps that support it.</>
              : <>在<strong>网络诊断</strong>中检查每条链路。大多数应用可用虚拟网卡（TUN），支持代理的应用也可以用系统代理。</>}</li>
            <li>{en
              ? <>Choose <strong>Start</strong> before downloading. Restart Steam if it was already open. Choose <strong>Stop</strong> when done.</>
              : <>点击<strong>启动聚合</strong>，再开始下载。若 Steam 已打开，请重启 Steam。用完后点击<strong>停止聚合</strong>。</>}</li>
          </ol>
          <p>{en
            ? "Use a multi-connection download to see both links in action. Closing the window keeps aggregation running by default."
            : "使用多连接下载可观察两条链路同时工作。默认情况下，关闭窗口后聚合仍在后台运行。"}</p>
          <ExternalLink href={productInfo.website[locale] + "docs/getting-started"}>
            {en ? "Open the full guide" : "查看完整教程"}<Link.Icon />
          </ExternalLink>
        </Popover.Dialog>
      </Popover.Content>
    </Popover>
  );
}

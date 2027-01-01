import type { TunPreflightIssue } from "../../platform/contracts";
import type { Locale } from "../../i18n/i18n";

// The Agent's stable codes carry meaning across versions. Its original
// evidence stays available for support, including interface names and IPs.
const checks: Record<string, readonly [string, string]> = {
  no_adapter: ["No active adapter selected",
    "Connect an adapter with a valid IPv4 or IPv6 address, choose Rescan, then enable the link."],
  duplicate_source_ip: ["Two links share the same source IP",
    "Select just one of these adapters. If Windows shows different addresses, rescan and export the support logs."],
  default_outbound_unavailable: ["The default route is unavailable",
    "Choose an available default in Settings → Advanced Network, or enable the selected adapter."],
  network_plan_invalid: ["Check routing rules and DNS",
    "Make sure the selected exits for rules and DNS are available before starting again."],
  engine_missing: ["HypoMux Core is unavailable",
    "The app could not load hypomux-engine.exe. Run the official HypoMux installer again."],
  sing_box_missing: ["The TUN helper is unavailable",
    "The app could not load sing-box.exe. Run the official HypoMux installer again."],
  elevated_ui_host: ["The window is running as administrator",
    "This compatibility mode does not block TUN. Core still handles privileged network operations."],
  privilege_broker_unavailable: ["Cannot reach the privileged Core service",
    "TUN needs the service to configure the virtual adapter and routes. Check the HypoMux Core service or repair the installation."],
  stale_hypomux_tun: ["A previous HypoMux TUN route is still active",
    "Core will try to remove the old route and adapter. Startup will stop if cleanup fails."],
  foreign_tun: ["Another tunnel controls network routes",
    "You can continue. If you lose connectivity, stop HypoMux or adjust the other tunnel’s routes."],
  route_scan_failed: ["Some route checks could not finish",
    "The completed checks are still valid. An incomplete check alone does not mean there is a conflict."],
  foreign_network_risk: ["Virtual network or connection sharing detected",
    "This alone does not indicate a conflict. You can keep virtual adapters and sharing services enabled."],
  wfp_compatibility: ["Strict routing is unavailable",
    "This session will use TUN compatibility mode. Your strict routing setting is unchanged. Run the WFP check again after repairs."],
  shared_lan_gateway: ["Selected links share a subnet and gateway",
    "You can continue, but Windows may use a single exit. Use independent networks to combine bandwidth."],
  force_start: ["Force start is on",
    "HypoMux will skip DNS and connectivity probes before, during and after startup. Check connectivity in your apps."],
};

export function startCheckText(issue: TunPreflightIssue, locale: Locale, tunnel?: string) {
  const { title, detail, code } = issue;
  if (locale !== "en" || !/\p{Script=Han}/u.test(title + detail)) return { title, detail };
  const copy = Object.prototype.hasOwnProperty.call(checks, code) ? checks[code] : undefined;
  const heading = copy?.[0] ?? (issue.level === "blocker" ? "Startup blocked" : "Review the startup check");
  const guidance = copy?.[1] ?? "Review the original diagnostic before continuing.";
  return {
    title: code === "foreign_tun" && tunnel ? `${heading} (${tunnel})` : heading,
    detail: guidance,
    original: [title, detail].filter(Boolean).join(" · "),
  };
}

// The toolbox shortcuts and diagnostic tabs point to the same views.
export const diagnosticViews = ["link", "nat", "mtu", "transfer"] as const;
export type DiagnosticView = typeof diagnosticViews[number];

export const diagnosticLabels = (text: (zh: string, en: string) => string): Record<DiagnosticView, string> => ({
  link: text("链路体检", "Link check"),
  nat: text("NAT 类型", "NAT type"),
  mtu: text("路径 MTU", "Path MTU"),
  transfer: text("测速与下载", "Speed & download"),
});

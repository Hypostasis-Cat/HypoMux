import type { ProxyServer } from "../../platform/services";

export function proxyRoute(outbound: string) {
  const match = /^proxy_([0-9a-f]{24})_(.+)$/.exec(outbound);
  return match ? { proxy: match[1], base: match[2] } : { proxy: "", base: outbound };
}

export function proxyRouteLabel(
  outbound: string,
  proxies: readonly ProxyServer[] | undefined,
  label: (base: string) => string,
  text: (zh: string, en: string) => string,
) {
  const { base, proxy } = proxyRoute(outbound);
  if (!proxy) return label(base);
  const name = proxies?.find(server => server.id === proxy)?.name?.trim();
  const egress = base === "direct" ? text("系统默认网卡", "System interface") : label(base);
  return egress + " → " + (name || text("代理不可用", "Proxy unavailable"));
}

export const allowsProxy = (base: string) => base === "direct" || base === "aggregation" || base.startsWith("nic_");

export const proxyOutbound = (base: string, proxy: string) =>
  proxy && proxy !== "none" && allowsProxy(base) ? `proxy_${proxy}_${base}` : base;

export const isLocalProxy = (address: string) =>
  /^(?:localhost$|127\.|\[?::1\]?$|\[?::ffff:127\.)/i.test(address.trim());

export const proxyEndpoint = (p: ProxyServer) =>
  (p.address.includes(":") ? "[" + p.address + "]" : p.address) + ":" + p.port;

export const proxyType = (p: ProxyServer) =>
  p.protocol === "http" ? "HTTP CONNECT · TCP" : p.tcp_only ? "SOCKS5 · TCP" : "SOCKS5 · TCP / UDP";

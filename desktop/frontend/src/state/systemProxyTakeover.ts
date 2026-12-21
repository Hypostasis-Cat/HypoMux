import type { ProxySettings } from "../platform/contracts";

export const PROXY_PREFERENCES_EVENT = "hypomux:proxy-preferences-changed";

export function publishProxyPreferences({ http_port, socks_port, system_proxy_takeover }: ProxySettings) {
  window.dispatchEvent(new CustomEvent<ProxySettings>(PROXY_PREFERENCES_EVENT, {
    detail: { http_port, socks_port, system_proxy_takeover },
  }));
}

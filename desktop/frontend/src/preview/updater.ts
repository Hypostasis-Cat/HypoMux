import type { appServices, UpdateProgress } from "../platform/services";
import { productInfo } from "../product";

const delay = (ms: number) => new Promise<void>(resolve => setTimeout(resolve, ms));

// This service is only installed by ?fixture=design. It never downloads a
// file or calls the host. Use an older client and the real, bundled notes.
export function previewUpdater(en: boolean): typeof appServices.updater {
  const mode = new URLSearchParams(location.search).get("update");
  const total = 42 * 1024 * 1024;
  let started = 0;
  let attempt = 0;
  const download = async () => {
    started = performance.now();
    await delay(3000);
    if (mode === "download-error" && attempt++ === 0) throw new Error(en ? "Download interrupted" : "网络连接中断，请重试。");
    await delay(1250);
    return "preview";
  };
  return {
    check: async () => {
      await delay(650);
      if (mode === "error" && attempt++ === 0) throw new Error(en ? "Connection timed out" : "连接更新服务器超时。");
      const available = !!mode && mode !== "current" && mode !== "error";
      return {
        available, current_version: available ? "2.8.2" : productInfo.version,
        release: {
          name: productInfo.name, tag_name: "v" + productInfo.version,
          notes: mode === "empty" ? "" : __CURRENT_RELEASE_NOTES__[en ? "en" : "zh"],
          page_url: productInfo.releases, installer_urls: [], installer_name: "", installer_size: total, installer_digest: "",
        },
      };
    },
    download, redownload: download,
    progress: async (): Promise<UpdateProgress> => {
      if (!started) return { state: "idle", total, downloaded: 0 };
      const elapsed = performance.now() - started;
      if (elapsed >= 3000) return { state: "verifying", total, downloaded: total };
      return { state: "downloading", total, downloaded: Math.round(total * elapsed / 3000), message: "GitHub" };
    },
    installAndQuit: async () => {
      await delay(1200);
      if (mode === "install-error" && attempt++ === 0) throw new Error(en ? "Unable to open the installer" : "无法启动安装程序，请重试或重新下载安装包。");
    },
  };
}

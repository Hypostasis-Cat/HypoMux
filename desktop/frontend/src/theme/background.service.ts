import type { AppearancePersistence, AppearanceSettings } from "./appearance.types";
import { appServices } from "../platform/services";
import { isDesktopRuntime } from "../platform/runtime";
import { isStoredPhoto } from "./wallpaper";

const STORAGE_KEY = "hypomux.appearance.v1";
let persistedLocalBackgroundURL: string | undefined;
// Only the initially loaded photo has a versioned URL. Later file selections
// already carry their own data in the editor's undo snapshots.
let previousPhoto: { url: string; image: Blob } | undefined;
let appearanceSaveQueue: Promise<void> = Promise.resolve();

const rememberPersistedBackground = (settings: AppearanceSettings) => {
  persistedLocalBackgroundURL = settings.backgroundSource === "local"
    ? settings.localBackgroundUrl
    : undefined;
};

const enqueueAppearanceSave = (operation: () => Promise<void>) => {
  const pending = appearanceSaveQueue.then(operation);
  appearanceSaveQueue = pending.catch(() => undefined);
  return pending;
};

const removeLegacyBrowserAppearance = () => {
  try {
    localStorage.removeItem(STORAGE_KEY);
  } catch {
    // Go persistence is authoritative even when WebView storage is unavailable.
  }
};

export const loadLegacyBrowserAppearance = (): AppearanceSettings | null => {
  try {
    const value = localStorage.getItem(STORAGE_KEY);
    return value ? (JSON.parse(value) as AppearanceSettings) : null;
  } catch {
    return null;
  }
};

const saveBrowserPreview = (settings: AppearanceSettings) => {
  try {
    const safeSettings = settings.localBackgroundUrl?.startsWith("data:") || settings.localBackgroundUrl?.startsWith("blob:")
      ? { ...settings, localBackgroundUrl: undefined,
          backgroundSource: settings.backgroundSource === "local" ? "system" : settings.backgroundSource }
      : settings;
    localStorage.setItem(STORAGE_KEY, JSON.stringify(safeSettings));
  } catch {
    // Browser-only visual QA has no durable Go configuration service.
  }
};

export const appearancePersistence: AppearancePersistence = {
  async load() {
    const legacy = loadLegacyBrowserAppearance();
    if (!isDesktopRuntime()) return legacy;
    persistedLocalBackgroundURL = undefined;
    previousPhoto = undefined;
    const payload = await appServices.appearance.load();
    if (payload) {
      const loaded = JSON.parse(payload) as AppearanceSettings;
      removeLegacyBrowserAppearance();
      // If backgroundSource is "local" but localBackgroundUrl is missing,
      // reset to system background to prevent visual corruption
      if (loaded.backgroundSource === "local" && !loaded.localBackgroundUrl) {
        loaded.backgroundSource = "system";
      }
      rememberPersistedBackground(loaded);
      return loaded;
    }
    if (legacy) {
      const migrated = await appServices.appearance.save(JSON.stringify(legacy));
      if (migrated) {
        removeLegacyBrowserAppearance();
        const loaded = JSON.parse(migrated) as AppearanceSettings;
        rememberPersistedBackground(loaded);
        return loaded;
      }
      return legacy;
    }
    return null;
  },
  async save(settings) {
    if (!isDesktopRuntime()) {
      saveBrowserPreview(settings);
      return;
    }
    return enqueueAppearanceSave(async () => {
      // A freshly selected image must be sent once regardless of its size.
      // Only omit it after this exact URL has been saved successfully or was
      // rehydrated from the backend during load.
      const settingsToSave = { ...settings };
      const localBackgroundURL = settings.backgroundSource === "local"
        ? settings.localBackgroundUrl
        : undefined;
      const stored = persistedLocalBackgroundURL;
      // The desktop removes its old file as soon as the new settings commit.
      // Keep the original in memory for undo, before allowing that write.
      if (stored && stored !== localBackgroundURL && isStoredPhoto(stored) && previousPhoto?.url !== stored) {
        try {
          const response = await fetch(stored);
          if (response.ok) previousPhoto = { url: stored, image: await response.blob() };
        } catch {
          // A missing file can disable undo, but must not prevent replacing it.
        }
      }
      if (!localBackgroundURL || localBackgroundURL === stored) {
        delete settingsToSave.localBackgroundUrl;
      } else if (isStoredPhoto(localBackgroundURL)) {
        if (previousPhoto?.url !== localBackgroundURL) throw new Error("无法恢复原背景，请重新选择图片");
        settingsToSave.localBackgroundUrl = await backgroundService.fromFile(previousPhoto.image);
      }

      try {
        await appServices.appearance.save(JSON.stringify(settingsToSave));
      } catch (error) {
        // The original may have disappeared after the upload. Let an explicit
        // retry include the bytes still available in the current editor.
        if (localBackgroundURL === stored && stored?.startsWith("data:")) persistedLocalBackgroundURL = undefined;
        throw error;
      }
      persistedLocalBackgroundURL = localBackgroundURL;
    });
  },
};

export const backgroundService = {
  async readImage(file: File, unsupported: string): Promise<string> {
    // Match the native store, even if the file association or extension is
    // wrong. A WebView can display formats the desktop cannot persist.
    const data = await this.fromFile(file);
    const start = data.indexOf(",") + 1;
    const header = atob(data.slice(start, start + 40));
    const type = header.startsWith("\x89PNG\r\n\x1a\n") ? "png"
      : header.startsWith("\xff\xd8\xff") ? "jpeg"
      : header.length >= 26 && header.startsWith("BM") ? "bmp"
      : header.length >= 30 && header.startsWith("RIFF") && header.slice(8, 12) === "WEBP" ? "webp"
      : undefined;
    if (!type) throw new Error(unsupported);
    return "data:image/" + type + ";base64," + data.slice(start);
  },
  fromFile(file: Blob): Promise<string> {
    return new Promise((resolve, reject) => {
      if (file.size < 1 || file.size > 20 * 1024 * 1024) {
        reject(new Error("背景图片为空或超过 20 MiB"));
        return;
      }
      const reader = new FileReader();
      reader.onload = () => resolve(String(reader.result));
      reader.onerror = () => reject(new Error("无法读取该图片"));
      reader.readAsDataURL(file);
    });
  },
  release(url?: string) {
    if (url?.startsWith("blob:")) {
      URL.revokeObjectURL(url);
    }
  },
};

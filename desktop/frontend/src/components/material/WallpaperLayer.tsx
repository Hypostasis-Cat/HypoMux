import { useEffect, useRef } from "react";
import { useI18n } from "../../i18n/i18n";
import { useAppNotifications } from "../notifications/AppNotifications";
import { useAppearance } from "../../theme/appearance.store";
import { resolveWallpaperBackground } from "../../theme/wallpaper";
import type { AppearanceSettings } from "../../theme/appearance.types";

// Keep wallpaper below content, without overriding the HeroUI Surface or Card.
export function WallpaperArtwork({ settings }: { settings: AppearanceSettings }) {
  return (
    <div className="wallpaper-layer" aria-hidden="true">
      <div className="wallpaper-image" style={{ background: resolveWallpaperBackground(settings) }} />
      <div className="wallpaper-overlay" />
    </div>
  );
}

export function WallpaperLayer() {
  const { settings, backgroundUnavailable } = useAppearance();
  const { notify } = useAppNotifications();
  const { locale } = useI18n();
  const reported = useRef(false);
  useEffect(() => {
    if (!backgroundUnavailable || reported.current) return;
    reported.current = true;
    notify({
      title: locale === "en" ? "Using the default background" : "已改用默认背景",
      message: locale === "en"
        ? "The saved image is missing or damaged. Choose it again in Settings → Appearance → Background."
        : "原图片已丢失或损坏，请在设置 → 外观 → 背景中重新选择。",
      intent: "warning",
      dedupeKey: "appearance:unavailable",
    });
  }, [backgroundUnavailable, locale, notify]);
  return <WallpaperArtwork settings={settings} />;
}

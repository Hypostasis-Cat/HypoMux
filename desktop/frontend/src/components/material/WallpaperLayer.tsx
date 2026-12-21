import { useEffect, useRef } from "react";
import { useI18n } from "../../i18n/i18n";
import { useAppNotifications } from "../notifications/AppNotifications";
import { useAppearance } from "../../theme/appearance.store";
import { resolveWallpaperBackground } from "../../theme/wallpaper";

export function WallpaperLayer() {
  const { settings, nativeResult, backgroundUnavailable } = useAppearance();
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
  const useNativeMica = nativeResult.applied && !nativeResult.fallback && settings.backgroundSource === "system" && settings.material === "mica";
  const background = resolveWallpaperBackground(settings);

  return (
    <div className={`wallpaper-layer${useNativeMica ? " is-native-mica" : ""}`} aria-hidden="true">
      {!useNativeMica && <div className="wallpaper-image" style={{ background }} />}
      <div className="wallpaper-overlay" />
      <div className="wallpaper-noise" />
    </div>
  );
}

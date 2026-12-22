import { useRef } from "react";
import { useAppNotifications } from "../components/notifications/AppNotifications";
import { useI18n } from "../i18n/i18n";
import { useAppearance } from "../theme/appearance.store";
import { AppearancePreferences } from "./preferences/AppearancePreferences";

/** Developer entry for exercising the same builder used in Settings. */
export function AppearanceLab() {
  const { settings, resolvedMode, materialFallback, fixedBlur, update, persistenceError, persistenceState, retryPersistence } = useAppearance();
  const { locale, t } = useI18n();
  const { notify } = useAppNotifications();
  const backgroundInput = useRef<HTMLInputElement>(null);
  return (
    <main className="appearance-lab">
      <AppearancePreferences appearance={{
        t, backgroundInput, appearance: settings, resolvedMode, materialFallback, fixedBlur, updateAppearance: update,
        appearancePersistenceError: persistenceError,
        persistenceState, retryPersistence,
        text: (zh, en) => locale === "en" ? en : zh,
        notify: (title, message, intent = "success") => notify({ title, message, intent }),
      }} />
    </main>
  );
}

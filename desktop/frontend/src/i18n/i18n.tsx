import {
  createContext,
  useCallback,
  useContext,
  useEffect,
  useMemo,
  useRef,
  useState,
  type PropsWithChildren,
} from "react";
import { appServices } from "../platform/services";
import legacyMessages from "./legacy.messages.json";

export type Locale = "zh" | "en";
type MessageValues = Record<string, string | number>;

type I18nContextValue = {
  locale: Locale;
  setLocale: (locale: Locale) => void;
  t: (key: string, values?: MessageValues) => string;
};

const storageKey = "hypomux.language";
const messages = legacyMessages as Record<Locale, Record<string, string>>;
const I18nContext = createContext<I18nContextValue | null>(null);

export function cachedLocale(): Locale {
  try {
    const cached = window.localStorage.getItem(storageKey);
    if (cached === "zh" || cached === "en") return cached;
  } catch { /* Use the language resolved by the native boot page. */ }
  const preferred = document.documentElement.lang || navigator.language;
  return /^zh(?:[-_]|$)/i.test(preferred) ? "zh" : "en";
}

export function translate(locale: Locale, key: string, values?: MessageValues) {
  const template = messages[locale][key] ?? messages.zh[key] ?? key;
  if (!values) return template;
  return template.replace(/\{(\w+)(?::[^}]+)?\}/g, (placeholder, name: string) =>
    Object.prototype.hasOwnProperty.call(values, name) ? String(values[name]) : placeholder,
  );
}

export function LanguageProvider({ children }: PropsWithChildren) {
  const [locale, setLocaleState] = useState<Locale>(cachedLocale);
  const localeResolved = useRef(false);

  const setLocale = useCallback((next: Locale) => {
    localeResolved.current = true;
    setLocaleState(next);
    try {
      window.localStorage.setItem(storageKey, next);
    } catch {
      // The cache only affects first paint. The Agent still saves the selection.
    }
  }, []);

  useEffect(() => {
    document.documentElement.lang = locale === "en" ? "en" : "zh-CN";
  }, [locale]);

  useEffect(() => {
    let active = true;
    void appServices.settings.get()
      .then((settings) => {
        // A slow startup read must not undo a more recent language change.
        if (active && !localeResolved.current && (settings.language === "zh" || settings.language === "en")) {
          setLocale(settings.language);
        }
      })
      .catch(() => undefined);
    return () => {
      active = false;
    };
  }, [setLocale]);

  const t = useCallback((key: string, values?: MessageValues) => translate(locale, key, values), [locale]);

  const value = useMemo(() => ({ locale, setLocale, t }), [locale, setLocale, t]);
  return <I18nContext.Provider value={value}>{children}</I18nContext.Provider>;
}

export function useI18n() {
  const context = useContext(I18nContext);
  if (!context) throw new Error("useI18n must be used inside LanguageProvider");
  return context;
}

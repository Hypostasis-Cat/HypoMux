import type { Locale } from "./i18n";

// A chart sweep or a connection refresh can format many times in one frame.
// Keep one formatter per view and language, without caching individual dates.
export function createClockFormatter(locale: Locale) {
  const clock = new Intl.DateTimeFormat(locale === "en" ? "en-US" : "zh-CN", {
    hour: "numeric", minute: "numeric", second: "numeric", hour12: false,
  });
  return (time: number) => Number.isFinite(time) ? clock.format(time) : "—";
}

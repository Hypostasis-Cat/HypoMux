import { isDesktopRuntime } from "../platform/runtime";

// Only this explicit Vite URL gets the interactive fixtures. Never opt in a WebView.
export function designPreviewEnabled() {
  return import.meta.env.DEV && typeof window !== "undefined" &&
    new URLSearchParams(location.search).get("fixture") === "design" && !isDesktopRuntime();
}

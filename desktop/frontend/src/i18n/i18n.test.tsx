// @vitest-environment jsdom
import { act, cleanup, renderHook } from "@testing-library/react";
import { afterEach, expect, it, vi } from "vitest";
import { LanguageProvider, useI18n } from "./i18n";
import messages from "./legacy.messages.json";

const get = vi.hoisted(() => vi.fn());
vi.mock("../platform/services", () => ({ appServices: { settings: { get } } }));

afterEach(() => {
  cleanup();
  vi.restoreAllMocks();
  get.mockReset();
  localStorage.clear();
  document.documentElement.removeAttribute("lang");
});

it("provides both languages with the same message keys and placeholders", () => {
  const keys = Object.keys(messages.zh).sort();
  expect(Object.keys(messages.en).sort()).toEqual(keys);
  const parameters = (text: string) => [...text.matchAll(/\{(\w+)(?::[^}]+)?\}/g)].map(match => match[1]).sort();
  for (const key of keys) {
    const zh = messages.zh[key as keyof typeof messages.zh];
    const en = messages.en[key as keyof typeof messages.en];
    expect(parameters(en), key).toEqual(parameters(zh));
  }
});

it("can start and change language with WebView storage disabled", async () => {
  vi.spyOn(window, "localStorage", "get").mockImplementation(() => {
    throw new DOMException("Storage blocked", "SecurityError");
  });
  get.mockResolvedValue({ language: "en" });
  const { result } = renderHook(useI18n, { wrapper: LanguageProvider });
  await act(async () => {});
  expect(result.current.locale).toBe("en");
  act(() => result.current.setLocale("zh"));
  expect(document.documentElement.lang).toBe("zh-CN");
});

it("keeps a new selection when the startup read finishes late", async () => {
  let finish!: (value: { language: string }) => void;
  get.mockReturnValue(new Promise(resolve => { finish = resolve; }));
  const { result } = renderHook(useI18n, { wrapper: LanguageProvider });
  act(() => result.current.setLocale("en"));
  await act(async () => finish({ language: "zh" }));
  expect(result.current.locale).toBe("en");
  expect(localStorage.getItem("hypomux.language")).toBe("en");
});

it("keeps the cached language if the desktop settings are unavailable", async () => {
  localStorage.setItem("hypomux.language", "en");
  get.mockRejectedValue(new Error("offline"));
  const { result } = renderHook(useI18n, { wrapper: LanguageProvider });
  await act(async () => {});
  expect(document.documentElement.lang).toBe("en");
  vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => {
    throw new DOMException("No space", "QuotaExceededError");
  });
  act(() => result.current.setLocale("zh"));
  expect(result.current.locale).toBe("zh");
});

// @vitest-environment jsdom
import { expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { defaultAppearance } from "./appearance.presets";
import { HOME_TELEMETRY_POLL_MS } from "../state/useEngineState";

// Inspect declarations, not formatting, selector order, or specific palette choices.
const sheet = document.createElement("style");
const css = ["src/theme/hero.css", "src/theme/material.tokens.css", "src/theme/motion.tokens.css", "src/app.css", "src/components/home/home.css", "src/theme/window.css", "src/theme/window-background.css"]
  .map(path => readFileSync(path, "utf8")).join("\n");
// jsdom drops a variable-backed background shorthand when longhands follow it.
// Preserve the declared shorthand for inspection alongside the longhands.
sheet.textContent = css.replace(/(^|[;{])\s*background\s*:/gm, "$1--test-background:");
document.head.appendChild(sheet);
const rules = Array.from(sheet.sheet!.cssRules);
sheet.remove();

function value(selector: string, property: string, from = rules) {
  const matches = from.filter((rule): rule is CSSStyleRule =>
    rule instanceof CSSStyleRule && rule.selectorText.split(",").some(part => part.trim() === selector));
  const values = matches.map(rule => rule.style.getPropertyValue(property).trim()).filter(Boolean);
  expect(values.length, selector + " " + property).toBeGreaterThan(0);
  return values[values.length - 1];
}

it("starts with an opaque white base without a custom wallpaper", () => {
  expect(defaultAppearance).toMatchObject({
    schemaVersion: 3, presetId: "aqua", mode: "light",
    interfaceStyle: "default", backgroundSource: "system",
  });
  expect(value(".app-shell", "isolation")).toBe("isolate");
  expect(value(".page-viewport", "--test-background")).toBe("transparent");
  expect(value(".app-shell::after", "pointer-events")).toBe("none");
  expect(value(".wallpaper-layer", "z-index")).toBe("-1");
  for (const legacy of ["[data-glass", "[data-material", ".page-viewport::before", "--hm-panel-opacity", "--hm-panel-blur"]) {
    expect(css).not.toContain(legacy);
  }
  const reduced = rules.flatMap(rule => rule instanceof CSSMediaRule &&
    /prefers-reduced-transparency/.test(rule.conditionText) ? Array.from(rule.cssRules) : []);
  expect(value(".wallpaper-layer", "display", reduced)).toBe("none");
});

it("keeps the light default window white without covering any other HeroUI surface or wallpaper", () => {
  expect(value("html", "--test-background").replace(/\s/g, "")).toBe("var(--palette-window,var(--palette-paper))");
  expect(value(":root", "--hm-system-background")).toBe("transparent");
  expect(value(':root[data-appearance="light"][data-background-source="system"]', "--surface")).toBe("var(--palette-paper)");
  expect(value(".launch-backdrop", "--test-background")).toBe("var(--palette-paper)");
});

it("fades the rail divider in below the caption without widening the rail", () => {
  expect(value(".app-shell::after", "width")).toBe("1px");
  expect(value(".app-shell::after", "--test-background")).toMatch(/^linear-gradient\(transparent,\s*var\(--hairline\)/);
});

it("uses the same black canvas at boot and in the default window, with lighter cards", () => {
  expect(value(':root[data-appearance="dark"]', "--palette-window")).toBe("#000");
  expect(value(':root[data-appearance="dark"]', "--palette-paper")).toBe("#121315");
  expect(value(':root[data-appearance="dark"] .launch-backdrop', "--test-background")).toBe("var(--palette-window)");
  expect(css).not.toMatch(/--hm-system-background:\s*[^;]*gradient/);
  expect(readFileSync("index.html", "utf8")).toContain('html[data-appearance="dark"] .boot-placeholder { background: #000; }');
});

it("synchronizes chart layers within a sample and respects reduced motion", () => {
  const layers = [".throughput-line", ".throughput-line-glow", ".throughput-fill"];
  const transitions = layers.map(layer => value(layer, "transition"));
  expect(new Set(transitions).size).toBe(1);
  expect(transitions[0]).toBe("d var(--hm-transition-sample)");
  expect(value('.plot-point[data-follow="true"]', "transition")).toBe("top var(--hm-transition-sample)");
  const duration = value(":root", "--hm-transition-sample").match(/^([\d.]+)(ms|s)\b/);
  expect(duration).toBeTruthy();
  const ms = Number(duration![1]) * (duration![2] === "s" ? 1000 : 1);
  expect(ms).toBeGreaterThan(0);
  expect(ms).toBeLessThanOrEqual(HOME_TELEMETRY_POLL_MS);
  const reduced = rules.flatMap(rule => rule instanceof CSSMediaRule &&
    /prefers-reduced-motion:\s*reduce/.test(rule.conditionText) ? Array.from(rule.cssRules) : []);
  for (const layer of layers) {
    expect(value(layer, "transition-duration", reduced)).toMatch(/^(0m?s|var\(--hm-motion-instant\))$/);
  }
});

it("uses the HeroUI surface palette for stacked notices without a second wallpaper", () => {
  expect(value(".global-notification-region.has-stack-2", "box-shadow")).toContain("var(--surface-tertiary)");
  expect(css).not.toContain("--hm-wallpaper-background");
  // The default theme stays free of filters, even on live traffic updates.
  expect(css).not.toContain("backdrop-filter:");
  const glass = readFileSync("src/theme/glass.css", "utf8");
  expect(glass).toContain("prefers-reduced-transparency");
  expect(glass).toContain("forced-colors: none");
  expect(glass).toContain("backdrop-filter: blur(var(--glass-blur))");
});

it("keeps the accent hover visible on fine pointers without forcing a strength or radius", () => {
  const hover = rules.flatMap(rule => rule instanceof CSSMediaRule &&
    /hover:\s*hover/.test(rule.conditionText) && /pointer:\s*fine/.test(rule.conditionText)
    ? Array.from(rule.cssRules) : []);
  const strength = Number(value(".hm-card:hover:not(:has(.hm-card:hover))", "--hm-card-light-strength", hover));
  expect(strength).toBeGreaterThan(0);
  expect(strength).toBeLessThanOrEqual(1);
  expect(value(":root", "--hm-card-glow-border")).toContain("var(--hm-accent)");
  expect(value(".hm-card::before", "--test-background")).toContain("--hm-card-glow-border");
  expect(value(".hm-card::after", "filter")).toContain("--hm-card-glow-far");
});

// @vitest-environment jsdom
import { expect, it } from "vitest";
import { readFileSync } from "node:fs";
import { defaultAppearance } from "./appearance.presets";
import { HOME_TELEMETRY_POLL_MS } from "../state/useEngineState";

// Inspect declarations, not formatting, selector order, or specific palette choices.
const sheet = document.createElement("style");
const css = ["src/theme/material.tokens.css", "src/app.css"]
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

it("keeps the initial material in sync with the application defaults", () => {
  expect(defaultAppearance).toMatchObject({ schemaVersion: 3, presetId: "aqua", mode: "light", material: "mica" });
  expect(Number(value(":root", "--hm-panel-opacity"))).toBe(defaultAppearance.panelOpacity / 100);
  expect(value(":root", "--hm-panel-blur")).toBe(defaultAppearance.panelBlur + "px");
  for (const token of ["--hm-window-base", "--hm-solid-chrome"]) {
    expect(value('[data-appearance="light"]', token)).not.toBe(value('[data-appearance="dark"]', token));
  }
  const solid = '[data-material="solid"][data-background-source="system"]';
  const mica = '[data-material="mica"][data-background-source="system"]';
  const base = value(solid + " .app-shell", "--test-background");
  expect(base).toContain("var(--hm-window-base)");
  expect(value(mica + " .app-shell", "--test-background")).not.toBe(base);
  expect(value(solid + " .wallpaper-noise", "opacity")).toBe("0");
});

it("keeps the photo blur behind the page heading after entry animations finish", () => {
  const page = ':root[data-background-source="local"]:not([data-workspace="transparent"]) .page-viewport';
  expect(value(page, "isolation")).toBe("isolate");
  expect(Number(value(page + "::before", "z-index"))).toBeLessThan(0);
  expect(value(page + "::before", "backdrop-filter")).toContain("blur(");
});

it("synchronizes chart layers within a sample and respects reduced motion", () => {
  const layers = [".throughput-line", ".throughput-line-glow", ".throughput-fill"];
  const transitions = layers.map(layer => value(layer, "transition"));
  expect(new Set(transitions).size).toBe(1);
  const duration = transitions[0].match(/^d\s+([\d.]+)(ms|s)\b/);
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

it("keeps the WebView wallpaper mirror and blur for floating notifications", () => {
  const frost = ".global-notification-frost";
  expect(value(frost, "backdrop-filter")).toContain("blur(");
  expect(value(frost + "::before", "--test-background")).toContain("--hm-wallpaper-background");
  expect(value(frost + "::before", "filter")).toContain("blur(");
  for (const source of ["local", "builtin", "gradient"]) {
    expect(value('[data-background-source="' + source + '"] ' + frost + "::before", "display")).not.toBe("none");
  }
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

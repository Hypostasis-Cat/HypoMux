import { mkdtempSync, readFileSync, rmdirSync, unlinkSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { join } from "node:path";
import { pathToFileURL } from "node:url";
import { expect, it } from "vitest";
import { inventory } from "./hero-usage.mjs";

const { root, views, native } = inventory(new URL("../src/", import.meta.url));

it("tracks aliased and compound HeroUI tags alongside native controls in TSX", () => {
  const dir = mkdtempSync(join(tmpdir(), "hero-usage-"));
  const file = join(dir, "sample.tsx");
  writeFileSync(file, [
    'import { Button as Action } from "@heroui/react";',
    'import * as UI from "@heroui/react";',
    'const label: string = "中文";',
    'const view = <UI.Card.Header><Action /><a className={nativeLink()}>{label}</a></UI.Card.Header>;',
  ].join("\r\n"));
  try {
    const sample = inventory(pathToFileURL(dir));
    expect([...sample.components].sort()).toEqual(["Button", "Card"]);
    expect(sample.native).toEqual([{ file: "sample.tsx", line: 4, tag: "a", recipe: "nativeLink" }]);
  } finally {
    unlinkSync(file);
    rmdirSync(dir);
  }
});

it("loads each HeroUI style with the shell or the view that uses it", () => {
  // Walk static imports separately for every entry, including lazy pages.
  // Visiting another page first must never be necessary for correct styling.
  const entries = new Set(views.keys());
  const styles = new Map();
  for (const view of views.values()) {
    for (const dep of view.imports) {
      if (dep.endsWith(".css")) styles.set(dep, readFileSync(join(root, dep), "utf8"));
      else entries.delete(dep + ".tsx");
    }
  }
  const missing = [];
  for (const entry of entries) {
    const reachable = new Set(["App.tsx", entry]);
    const used = new Set();
    let css = "";
    for (const file of reachable) {
      const view = views.get(file);
      for (const name of view.components) used.add(name);
      for (const dep of view.imports) {
        if (styles.has(dep)) css += styles.get(dep);
        if (views.has(dep + ".tsx")) reachable.add(dep + ".tsx");
      }
    }
    for (const name of used) {
      const file = name === "TextField" ? "textfield" : name === "TextArea" ? "textarea"
        : name.replace(/([a-z])([A-Z])/g, "$1-$2").toLowerCase();
      if (!css.includes(`@heroui/styles/components/${file}.css`)) missing.push([entry, name]);
    }
  }
  expect(missing, "Import missing HeroUI styles from the affected view or theme/hero.css").toEqual([]);
});

it("uses HeroUI or shared wrappers for desktop controls", () => {
  // ReactMarkdown provides the original table rows and header associations.
  const unexpected = native.filter(({file, tag}) =>
    !(file === join("pages", "ReleaseNotes.tsx") && tag === "table"));
  expect(unexpected, "Check components/ui and @heroui/react before adding a native control").toEqual([]);
});

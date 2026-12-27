import { join } from "node:path";
import { readFileSync } from "node:fs";
import { expect, it } from "vitest";
import { inventory } from "./hero-usage.mjs";

const { components, native } = inventory(new URL("../src/", import.meta.url));

it("includes styles for the HeroUI components used in desktop views", () => {
  const css = readFileSync(new URL("../src/theme/hero.css", import.meta.url), "utf8");
  const missing = [...components].filter(name => {
    const file = name === "TextField" ? "textfield" : name === "TextArea" ? "textarea"
      : name.replace(/([a-z])([A-Z])/g, "$1-$2").toLowerCase();
    return !css.includes(`@heroui/styles/components/${file}.css`);
  });
  expect(missing, "Import the component and any nested primitives in theme/hero.css").toEqual([]);
});

it("uses HeroUI or shared wrappers for desktop controls", () => {
  // ReactMarkdown provides the original table rows and header associations.
  const unexpected = native.filter(({file, tag}) =>
    !(file === join("pages", "ReleaseNotes.tsx") && tag === "table"));
  expect(unexpected, "Check components/ui and @heroui/react before adding a native control").toEqual([]);
});

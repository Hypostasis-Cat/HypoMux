import { join } from "node:path";
import { expect, it } from "vitest";
import { inventory } from "./hero-usage.mjs";

it("uses HeroUI or shared wrappers for desktop controls", () => {
  const {native} = inventory(new URL("../src/", import.meta.url));
  // ReactMarkdown provides the original table rows and header associations.
  const unexpected = native.filter(({file, tag}) =>
    !(file === join("pages", "ReleaseNotes.tsx") && tag === "table"));
  expect(unexpected, "Check components/ui and @heroui/react before adding a native control").toEqual([]);
});

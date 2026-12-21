// Run from desktop/frontend. Uses only the opt-in Vite fixture and a temporary
// browser profile. Set PLAYWRIGHT_CORE to an existing module path if needed.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { join } from "node:path";
import { createServer } from "vite";

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_CORE || "playwright-core");
const output = process.env.HYPOMUX_QA_DIR;
const server = await createServer({
  server: { host: "127.0.0.1", port: 4288, strictPort: false, hmr: false },
  logLevel: "error",
});

async function exercise(browser, { width, height, en, engine, density }) {
  const page = await browser.newPage({ viewport: { width, height }, locale: en ? "en-US" : "zh-CN" });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(({ en, density }) => {
    localStorage.setItem("hypomux.language", en ? "en" : "zh");
    localStorage.setItem("hypomux.appearance.v1", JSON.stringify({
      accentPreset: "purple", mode: en ? "dark" : "light", density, fieldOutline: en,
    }));
  }, { en, density });
  const first = selector => page.locator(selector).first();
  const visit = async (workspace, ready) => {
    await page.goto(server.resolvedUrls.local[0] + "?fixture=design&adapters=3&engine=" + engine + "&page=" + workspace);
    await first(ready).waitFor();
    await first(".launch-overlay").waitFor({ state: "hidden" });
    await page.evaluate(() => document.fonts.ready);
    await page.waitForFunction(() => !document.querySelector(".page-transition-layer.is-entering")?.getAnimations().some(a => a.playState === "running"));
  };
  const save = async name => {
    if (output) await page.screenshot({ path: join(output, width + "-" + name + ".png"), animations: "disabled" });
  };
  const selection = () => page.evaluate(() => getSelection().toString());
  const drag = async selector => {
    const element = first(selector);
    await element.scrollIntoViewIfNeeded();
    const r = await element.boundingBox();
    await page.mouse.move(r.x + 2, r.y + 8);
    await page.mouse.down();
    await page.mouse.move(r.x + r.width - 2, r.y + r.height - 8, { steps: 12 });
    await page.mouse.up();
    return selection();
  };

  await visit("home", ".link-toggle");
  const toggle = first(".link-toggle .switch__control");
  await toggle.scrollIntoViewIfNeeded();
  const positions = () => page.locator(".link-row, .link-toggle .switch__control, .route-core, .link-select-all")
    .evaluateAll(items => items.map(el => {
      const { x, y, width, height } = el.getBoundingClientRect();
      return [x, y, width, height];
    }));
  const initial = await positions();
  for (const selected of [false, true]) {
    await toggle.click();
    const row = ".link-row:first-child[data-selected=" + selected + "]";
    await first(row).waitFor();
    assert.deepEqual(await positions(), initial, "selection displaced a row or a control");
    await first(row + '[aria-busy="false"]').waitFor();
    assert.deepEqual(await positions(), initial, "the saved result moved the controls");
    await page.mouse.move(6, 6);
    await page.waitForFunction(selector => getComputedStyle(document.querySelector(selector), "::before").opacity === "0", row);
    if (!selected) await save("link-off");
  }
  assert.match(await drag(".device-address [data-copyable]"), /\d+\./);
  await first(".device-title strong").click();
  await first(".link-row:first-child[data-selected=false]").waitFor();
  assert.equal(await selection(), "");

  for (const workspace of ["connections", "routing"]) {
    const input = first(".hm-search input");
    await visit(workspace, ".hm-search input");
    await page.keyboard.press("Control+f");
    await page.waitForFunction(() => document.activeElement.matches(".hm-search input"));
    assert.equal(await input.evaluate(el => getComputedStyle(el).outlineStyle), "none");
    assert.equal(await input.evaluate(el => getComputedStyle(el.closest(".search-field__group")).outlineStyle), "solid");
    await input.fill("出口 search 123");
    await input.press("Control+a");
    assert(await input.evaluate(el => el.selectionEnd - el.selectionStart === el.value.length));
    await input.press("End");
    await save(workspace);
    await first(".search-field__clear-button").click();
    assert.equal(await input.inputValue(), "");
  }

  await visit("tools", ".toolbox-grid");
  const blocked = first("[data-tool=hotspot] .switch[data-disabled] .switch__control");
  if (await blocked.isVisible()) {
    const box = await blocked.boundingBox();
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    assert(await first(".toolbox-grid").isVisible(), "a disabled switch opened its card");
  }
  for (const selector of [".toolbox-tile-open", ".diagnostic-list .button"]) {
    const item = first(selector);
    await item.hover();
    const before = await item.boundingBox();
    await page.mouse.down();
    // Sample the sustained pressed state after the default button animation.
    await page.waitForTimeout(230);
    assert.deepEqual(await item.boundingBox(), before, "pressed action resized");
    await page.mouse.move(width - 12, height - 12);
    await page.mouse.up();
  }
  await first("[data-tool=steam] .switch__control").click();
  await first("[data-tool=steam] .switch[data-selected]").waitFor();
  assert(await first(".toolbox-grid").isVisible());
  const heading = await first("[data-tool=steam] h2").boundingBox();
  await page.mouse.click(heading.x + 8, heading.y + 8);
  await first(".steam-tool-card").waitFor();
  await first(".tool-view .page-heading-copy button").click();
  await first(".toolbox-tile-open:focus").waitFor();

  await visit("about&update=available", ".about-notice");
  assert.equal(await drag(".about-notice p"), "");
  await page.keyboard.press("Control+a");
  assert.equal(await selection(), "");
  await first(".about-history").click();
  const log = first(".update-notes");
  await log.waitFor();
  assert.equal(await selection(), "", "an old selection leaked into a later dialog");
  assert.equal(await log.evaluate(el => el.scrollTop), 0);
  assert((await log.innerText()).length > 100);
  await log.focus();
  await page.keyboard.press("Control+a");
  assert((await selection()).includes(await log.locator("h3").last().innerText()));
  await page.keyboard.press("Escape");
  await log.waitFor({ state: "hidden" });
  const check = first(".about-update");
  const before = await check.boundingBox();
  await check.click();
  await first(".about-update[data-pending]").waitFor();
  assert.deepEqual(await check.boundingBox(), before, "pending check displaced the action");
  await first(".update-dialog[data-view=offer] .update-notes").waitFor();
  await log.evaluate(el => { el.scrollTop = el.scrollHeight; });
  assert(await log.evaluate(el => el.scrollTop > 0 && el.scrollWidth <= el.clientWidth + 1));
  assert(await first(".modal__footer").evaluate(el => el.getBoundingClientRect().bottom <= innerHeight));
  await save("notes-end");
  assert.deepEqual(errors, []);
  await page.close();
  console.log(width + "x" + height, engine, density, en ? "en / dark" : "zh / light", "OK");
}

let browser;
try {
  if (output) await mkdir(output, { recursive: true });
  await server.listen();
  browser = await chromium.launch({ channel: "msedge", headless: true, ignoreDefaultArgs: ["--hide-scrollbars"] });
  await exercise(browser, { width: 1120, height: 800, en: false, engine: "stopped", density: "standard" });
  await exercise(browser, { width: 960, height: 680, en: true, engine: "running", density: "compact" });
} finally {
  await browser?.close();
  await server.close();
}

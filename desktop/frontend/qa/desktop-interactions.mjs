// Run from desktop/frontend. Uses only the opt-in Vite fixture and a temporary
// browser profile. An installed website workspace can supply Playwright.
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { join, resolve, sep } from "node:path";

const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_CORE || require.resolve("playwright-core", { paths: [".", "../../website"] }));
const appearanceOnly = process.argv.includes("--appearance");
const output = process.env.HYPOMUX_QA_DIR || (process.argv.includes("--visual") ? "../../.cache/desktop-ui" : "");
// Keep the opt-in fixture separate from the Wails production bundle. This also
// lets the browser run offline without a dev server or a listening socket.
const fixtureDir = resolve("../../.cache/desktop-fixture");
if (process.argv.includes("--build-fixture")) {
  await (await import("vite")).build({
    mode: "development",
    define: { "import.meta.env.DEV": "true" },
    build: { outDir: fixtureDir, emptyOutDir: false, minify: false },
  });
  process.exit(0);
}
const offline = appearanceOnly || process.argv.includes("--offline");
const server = offline ? null : await (await import("vite")).createServer({
  server: { host: "127.0.0.1", port: 4288, strictPort: false, hmr: false },
  logLevel: "error",
});

async function preview(browser, { width, height, en, engine, density, touch = false, adapters = 3 }) {
  const page = await browser.newPage({
    viewport: { width, height }, locale: en ? "en-US" : "zh-CN", serviceWorkers: "block",
    hasTouch: touch, acceptDownloads: false, offline, reducedMotion: "no-preference",
  });
  const origin = server ? server.resolvedUrls.local[0] : "http://127.0.0.1/";
  await page.context().route("**/*", route => {
    const url = new URL(route.request().url());
    if (url.origin + "/" !== origin) return route.abort();
    if (!offline) return route.continue();
    // The native Wails host can provide an optional script. In browser mode
    // its HEAD probe must look absent, not fail the local fixture file read.
    if (url.pathname === "/wails/custom.js") return route.fulfill({ status: 404, body: "" });
    const path = resolve(fixtureDir, url.pathname === "/" ? "index.html" : "." + decodeURIComponent(url.pathname));
    return path.startsWith(fixtureDir + sep) ? route.fulfill({ path }) : route.abort();
  });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(({ en, density, touch }) => {
    localStorage.setItem("hypomux.language", en ? "en" : "zh");
    if (localStorage.getItem("hypomux.appearance.v1")) return;
    localStorage.setItem("hypomux.appearance.v1", JSON.stringify({
      accentPreset: "purple", mode: en ? "dark" : "light", density, fieldOutline: en, glassWindow: false,
      ...(touch ? { mode: "light", accentPreset: "custom", customAccent: "#fffef4", uploadColor: "#fffef4" } : {}),
    }));
  }, { en, density, touch });
  const first = selector => page.locator(selector).first();
  const visit = async (workspace, ready) => {
    await page.goto(origin + "?fixture=design&adapters=" + adapters + "&engine=" + engine + "&page=" + workspace);
    await first(ready).waitFor();
    await first(".launch-overlay").waitFor({ state: "hidden" });
    await page.evaluate(() => document.fonts.ready);
    await page.waitForFunction(() => !document.querySelector(".page-transition-layer.is-entering")?.getAnimations().some(a => a.playState === "running"));
  };
  const save = async name => {
    if (output) await page.screenshot({ path: join(output, page.viewportSize().width + "-" + name + ".png"), animations: "disabled" });
  };
  return { page, first, visit, save, errors };
}

async function checkSurfaces({ page, first, visit, save }, en, touch = false) {
  await visit("settings&settingsCategory=appearance", ".builder-tabs");
  await page.getByRole("tab", { name: en ? "Surfaces" : "材质", exact: true }).click();
  const panel = first(".surface-fields");
  await panel.waitFor();
  assert.equal(await panel.locator("[role=switch], input[type=range]").count(), 0);
  assert.equal(await panel.locator(".surface-swatch").count(), 8);
  const frame = () => page.locator(".app-shell, .titlebar, .sidebar, .page-viewport").evaluateAll(nodes =>
    nodes.map(node => {
      const { x, y, width, height } = node.getBoundingClientRect();
      return [x, y, width, height, node.closest("[data-slot=surface]")?.matches(".app-shell")];
    }));
  const before = await frame();
  assert.equal(before.length, 4);
  assert(before.every(row => row[4]), "the caption, sidebar and page must share one HeroUI Surface");
  if (!en) {
    const defaultWindow = () => page.evaluate(() => {
      const shell = document.querySelector(".app-shell");
      const wallpaper = getComputedStyle(shell.querySelector(".wallpaper-image"));
      return [getComputedStyle(shell).backgroundColor, wallpaper.backgroundColor, wallpaper.backgroundImage];
    });
    const white = ["rgb(255, 255, 255)", "rgba(0, 0, 0, 0)", "none"];
    assert.deepEqual(await defaultWindow(), white);
    await page.getByRole("tab", { name: "背景", exact: true }).click();
    await page.getByRole("button", { name: "紫雾薄荷", exact: true }).click();
    await first("html[data-background-source=builtin]").waitFor();
    assert.notEqual((await defaultWindow())[2], "none");
    await page.getByRole("button", { name: "默认背景", exact: true }).click();
    await first("html[data-background-source=system]").waitFor();
    assert.deepEqual(await defaultWindow(), white);
    await page.getByRole("tab", { name: "材质", exact: true }).click();
  }
  const choose = async (type, variant) => {
    const option = panel.locator(".surface-swatch." + type + "--" + variant);
    if (touch) await option.tap();
    else await option.click();
    await first((type === "surface" ? ".app-shell." : ".builder-demo .") + type + "--" + variant).waitFor();
    assert.deepEqual(await frame(), before);
    assert(await panel.evaluate(node => [node, ...node.querySelectorAll(".surface-swatch")]
      .every(el => el.scrollWidth <= el.clientWidth + 1)), "surface choices overflowed");
  };
  const colors = new Set();
  for (const variant of ["secondary", "tertiary", "transparent", "default"]) {
    await choose("surface", variant);
    colors.add(await first(".app-shell").evaluate(node => getComputedStyle(node).backgroundColor));
  }
  assert.equal(colors.size, 4);
  await choose("surface", "secondary");
  await choose("card", "tertiary");
  await choose("card", "transparent");
  await page.getByRole("button", { name: en ? "Undo" : "撤销", exact: true }).click();
  await first(".builder-demo .card--tertiary").waitFor();
  await save("surfaces");
  await panel.locator(".backdrop-options").getByRole("radio", { name: en ? "Dim" : "遮暗", exact: true }).click();
  await panel.getByRole("button", { name: en ? "Preview modal" : "预览弹窗" }).click();
  await first(".modal__backdrop--opaque [role=dialog]").waitFor();
  await page.keyboard.press("Escape");
  await first("[role=dialog]").waitFor({ state: "hidden" });
  await page.waitForFunction(() => {
    const value = JSON.parse(localStorage.getItem("hypomux.appearance.v1"));
    return value?.dialogBackdrop === "opaque" && !("glassWindow" in value) && !("material" in value);
  });
  await visit("home", ".app-shell.surface--secondary .traffic-card.card--tertiary");
}

async function exercise(browser, settings) {
  const { width, height, en, engine, density } = settings;
  const { page, first, visit, save, errors } = await preview(browser, settings);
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
  const details = first(".link-row:nth-child(2) .link-details-toggle button");
  const measureControls = () => page.locator(".links-heading, .session-controls, .link-row:nth-child(2) .link-toggle")
    .evaluateAll(elements => elements.map(el => [el.getBoundingClientRect().x, el.getBoundingClientRect().width]));
  const collapsedLayout = await measureControls();
  await details.click();
  await first(".link-addresses").waitFor();
  assert.equal(await page.locator(".link-addresses code").count(), 2);
  assert.deepEqual(await measureControls(), collapsedLayout, "showing a scrollbar shifted controls");
  await save("dual-stack");
  await details.click();
  assert.match(await drag(".device-address [data-copyable]"), /\d+\./);
  await first(".device-title strong").click();
  await first(".link-row:first-child[data-selected=false]").waitFor();
  assert.equal(await selection(), "");
  await first(".link-row:first-child[aria-busy=false]").waitFor();
  await first(".session-strategy .select__trigger").click();
  await page.locator('.hm-choice-popover [role=option][data-key=weighted]').click();
  const weight = first('.link-row[data-selected=true] .number-field__input');
  await weight.click();
  assert.equal(await weight.inputValue(), "2");
  await weight.press("Control+a");
  await weight.pressSequentially("12");
  await weight.press("Enter");
  await weight.press("ArrowUp");
  await first(".link-row:nth-child(2)[aria-busy=false]").waitFor();
  assert.equal(await weight.inputValue(), "13");
  await weight.hover();
  await page.mouse.wheel(0, -100);
  await weight.press("Tab");
  assert.equal(await weight.inputValue(), "13", "scrolling must not change the weight");
  await weight.fill("");
  await weight.press("Tab");
  assert.equal(await weight.inputValue(), "13", "blur should restore a cleared weight");
  assert.ok(await first(".link-row:first-child .number-field__input").isDisabled());
  await toggle.click();
  await first(".link-row:first-child[data-selected=true][aria-busy=false]").waitFor();
  const shares = await page.locator(".link-weight > span").allTextContents();
  assert.deepEqual(shares.map(label => label.split(" · ").at(-1)), ["18.75%", "81.25%", "0%"]);
  const weightPositions = await page.locator(".link-weight .number-field__input")
    .evaluateAll(inputs => inputs.map(input => input.getBoundingClientRect().left));
  assert.ok(Math.max(...weightPositions) - Math.min(...weightPositions) < 1, "weight fields must align");
  await save("weights");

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
    if (workspace === "connections" && engine === "running") {
      const action = first(".connection-process-action");
      await action.click();
      await first(".connection-rule-menu [role=menuitem]").waitFor();
      await save("connection-actions");
      await page.keyboard.press("Escape");
      await first(".connection-process-action:focus").waitFor();
    }
  }

  await first(".routing-compose").click();
  const draft = first(".routing-add-row input");
  const chooseProcess = first(".routing-process-button");
  const processDialog = first(".process-dialog");
  const candidate = page.getByRole("option", { name: "OneDrive.exe" });
  await draft.fill("unsaved.exe");
  await chooseProcess.click();
  await candidate.click();
  await page.locator('.process-list [aria-selected="true"]').waitFor();
  const pickerPosition = await processDialog.boundingBox();
  const filter = processDialog.getByRole("searchbox");
  await filter.fill("does-not-match.exe");
  await first(".process-message").waitFor();
  assert.deepEqual(await processDialog.boundingBox(), pickerPosition, "filtering displaced the dialog");
  await filter.clear();
  await candidate.waitFor();
  await save("process-selection");
  await page.keyboard.press("Escape");
  await processDialog.waitFor({ state: "hidden" });
  assert.equal(await draft.inputValue(), "unsaved.exe");
  await chooseProcess.click();
  await candidate.dblclick();
  await processDialog.waitFor({ state: "hidden" });
  await page.locator('.routing-cell-input[value="OneDrive.exe"]').waitFor();
  await chooseProcess.click();
  const steam = page.getByRole("option", { name: "steam.exe" });
  await steam.click();
  await page.keyboard.press("ArrowLeft");
  await page.locator(".process-list [aria-selected=true]:focus").waitFor();
  await page.keyboard.press("ArrowRight");
  await page.keyboard.press("Enter");
  await processDialog.waitFor({ state: "hidden" });
  await page.locator('.routing-cell-input[value="steam.exe"]').waitFor();
  await first(".routing-compose").click();
  const check = first(".routing-grid tbody .checkbox__content");
  await check.click();
  await first(".routing-grid .checkbox[data-indeterminate=true]").waitFor();
  const remove = first(".routing-delete");
  await remove.click();
  const alert = page.getByRole("alertdialog");
  await alert.getByRole("button", { name: en ? "Cancel" : "取消" }).waitFor();
  await page.waitForFunction(() => document.activeElement?.matches('[role=alertdialog] .button--secondary'));
  await save("confirm-cancel");
  await page.keyboard.press("Escape");
  await alert.waitFor({ state: "hidden" });
  await first(".routing-delete:focus").waitFor();
  assert.equal(await page.locator(".routing-grid tbody .is-selected").count(), 1);

  await visit("settings&settingsCategory=network", ".settings-address-items");
  const doh = first(".settings-custom-doh");
  await doh.locator(".settings-address-add").click();
  const address = doh.locator("input");
  await address.fill("http://invalid.example");
  await page.keyboard.press("Control+s");
  await doh.locator("input[aria-invalid=true]:focus").waitFor();
  assert.ok(await address.evaluate(node => node.getAttribute("aria-describedby")?.split(" ").some(id => document.getElementById(id)?.textContent?.trim())));
  await save("invalid-address");
  await doh.locator(".settings-address-controls button").click();
  await doh.locator(".settings-address-add:focus").waitFor();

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
  const license = first(".font-licenses .disclosure__trigger");
  await license.focus();
  await page.keyboard.press("Enter");
  await first(".font-licenses pre").waitFor();
  await page.keyboard.press("Tab");
  await first(".font-licenses pre:focus").waitFor();
  await page.keyboard.press("Control+a");
  assert.match(await selection(), /OPEN FONT LICENSE/i);
  await license.click();
  await first(".font-licenses pre").waitFor({ state: "hidden" });
  await first(".about-page").evaluate(main => { main.scrollTop = 0; });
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
  const update = first(".about-update");
  const before = await update.boundingBox();
  await update.click();
  await first(".about-update[data-pending]").waitFor();
  assert.deepEqual(await update.boundingBox(), before, "pending check displaced the action");
  await first(".update-dialog[data-view=offer] .update-notes").waitFor();
  await log.evaluate(el => { el.scrollTop = el.scrollHeight; });
  assert(await log.evaluate(el => el.scrollTop > 0 && el.scrollWidth <= el.clientWidth + 1));
  assert(await first(".modal__footer").evaluate(el => el.getBoundingClientRect().bottom <= innerHeight));
  await save("notes-end");
  await checkSurfaces({ page, first, visit, save }, en);
  if (engine === "stopped") {
    await first(".session-mode .select__trigger").click();
    await first(".hm-choice-popover [role=option][data-key=tun]").click();
    const start = page.getByRole("button", { name: en ? "Start network service" : "启动网络服务" });
    const stop = page.getByRole("button", { name: en ? "Stop network service" : "停止网络服务" });
    await start.click();
    await stop.click();
    await start.waitFor();
  }
  assert.deepEqual(errors, []);
  await page.close();
  console.log(width + "x" + height, engine, density, en ? "en / dark" : "zh / light", "OK");
}

async function checkColorPickers(page) {
  const popup = page.locator(".palette-popover");
  const triggers = page.locator(".theme-fields .palette-trigger");
  assert.equal(await triggers.count(), 2);
  for (const trigger of await triggers.all()) {
    await trigger.click();
    await popup.locator(".color-field input").waitFor();
    await popup.evaluate(node => Promise.allSettled(node.getAnimations().map(a => a.finished)));
    const box = await popup.boundingBox();
    const size = page.viewportSize();
    assert.ok(box.x >= 0 && box.y >= 0 && box.x + box.width <= size.width && box.y + box.height <= size.height,
      "Compact color picker " + JSON.stringify(box));
    const tops = await popup.locator(".color-swatch-picker__item").evaluateAll(items => items.map(item => item.offsetTop));
    if (tops.length) assert.equal(new Set(tops).size, 1, "Keep all six accent swatches on one row");
    await page.keyboard.press("Escape");
    await popup.waitFor({ state: "detached" });
  }
}

async function checkEnglishThemes({ page, first, visit }) {
  await visit("settings&settingsCategory=appearance", ".theme-options");
  await first(".sidebar-toggle").tap();
  await first('.sidebar[data-collapsed="false"]').waitFor();
  await page.waitForFunction(() => !document.querySelector(".sidebar").getAnimations().length);
  await checkColorPickers(page);
  for (const width of [640, 800, 1024, 1075, 1100, 1180, 1440]) {
    await page.setViewportSize({ width, height: width < 940 ? 480 : 820 });
    await page.waitForFunction(() => !document.querySelector(".sidebar").getAnimations().length);
    const gaps = await page.locator(".theme-options .radio__content").evaluateAll(options => options.map(option =>
      option.querySelector(".lucide-check").getBoundingClientRect().left - option.querySelector(".label").getBoundingClientRect().right));
    assert.equal(gaps.length, 6);
    assert.ok(Math.min(...gaps) >= 2, "Theme name touches check mark at " + width + "px: " + gaps);
  }
  await page.setViewportSize({ width: 640, height: 480 });
}

async function smallWindow(browser) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 640, height: 480, en: true, engine: "running", density: "comfortable", touch: true,
  });
  for (const [workspace, toolbar] of [["connections", ".page-heading"], ["routing", ".routing-type-bar"]]) {
    await visit(workspace, ".hm-search input");
    await save(workspace + "-compact");
    const size = await first(toolbar).evaluate(element => {
      const { height } = element.getBoundingClientRect();
      return { height, overflow: element.scrollWidth - element.clientWidth };
    });
    assert.ok(size.overflow <= 2 && size.height < 70, workspace + " toolbar " + JSON.stringify(size));
    if (workspace === "connections") {
      const menu = first(".sidebar-toggle");
      for (const expanded of [false, true]) {
        if (expanded) {
          await menu.tap();
          await page.waitForFunction(() => document.querySelector(".sidebar-toggle").ariaExpanded === "true"
            && !document.querySelector(".sidebar").getAnimations().length);
        }
        await first(".connection-row").waitFor();
        const bounds = await page.evaluate(() => {
          const columns = selector => [...document.querySelector(selector).children].map(column => column.getBoundingClientRect().x);
          const header = columns(".connection-table-head");
          const row = columns(".connection-row");
          const list = document.querySelector(".connection-list");
          return { offset: Math.max(...header.map((x, i) => Math.abs(x - row[i]))), overflow: list.scrollWidth - list.clientWidth };
        });
        if (expanded) await save("connections-expanded");
        assert.ok(bounds.offset <= 1 && bounds.overflow <= 1, "Connection columns " + JSON.stringify(bounds));
      }
      await menu.tap();
    }
  }
  if (appearanceOnly) {
    await checkEnglishThemes({ page, first, visit });
    assert.deepEqual(errors, []);
    await page.close();
    console.log("640x480 touch toolbar geometry and table alignment OK");
    return;
  }
  await first(".routing-compose").tap();
  await first(".routing-process-button").tap();
  const picker = first(".process-dialog");
  const choice = picker.getByRole("option", { name: "OneDrive.exe" });
  await choice.tap();
  await picker.locator('[aria-selected="true"]').waitFor();
  await save("touch-selection");
  const add = picker.getByRole("button", { name: "Add process rule" });
  assert.ok(await add.evaluate(el => {
    const rect = el.getBoundingClientRect();
    return rect.top >= 0 && rect.bottom <= innerHeight && rect.left >= 0 && rect.right <= innerWidth;
  }), "touch confirmation must stay inside the window");
  await add.tap();
  await picker.waitFor({ state: "hidden" });
  await first('.routing-cell-input[value="OneDrive.exe"]').waitFor();
  await checkEnglishThemes({ page, first, visit });
  await checkSurfaces({ page, first, visit, save }, true, true);
  assert.deepEqual(errors, []);
  await page.close();
  console.log("640x480 en / light touch selection and compact toolbars OK");
}

// Same two-link session at every width. Verify the rail, divider and content
// share one layout throughout a transition, including a quick reversal.
async function checkWindow(browser) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 800, height: 600, en: false, engine: "stopped", density: "standard", adapters: 2,
  });
  const menu = first(".sidebar-toggle");
  const settle = () => page.waitForFunction(() => !document.querySelector(".sidebar")
    .getAnimations().some(animation => animation.playState === "running"));
  const snapshot = async name => {
    await page.mouse.move(3, 3);
    await settle();
    if (!output) return;
    // Wait for the live preview and the automatic save status to settle.
    await page.waitForFunction(() => !document.querySelector('.settings-page:not([hidden]) .preference-status[data-busy="true"]'));
    await page.waitForTimeout(310);
    await save(name);
  };
  await visit("home&tun=1&preset=purple", ".power-control");
  await page.locator(".link-row").nth(1).waitFor();
  assert.equal(await page.locator(".link-row").count(), 2);
  for (const [width, height] of [[800, 600], [640, 480], [880, 660], [960, 680], [1120, 800], [1440, 900]]) {
    await page.setViewportSize({ width, height });
    await page.waitForFunction(wide => document.querySelector(".sidebar-toggle").ariaExpanded === String(wide), width >= 940);
    await settle();
    const start = await menu.boundingBox();
    const compact = width < 940;
    if (width === 800) await snapshot("compact");
    const frames = await page.evaluate(async () => {
      const button = document.querySelector(".sidebar-toggle");
      const rail = document.querySelector(".sidebar");
      const workspace = document.querySelector(".page-viewport");
      const heading = document.querySelector(".session-heading");
      const frames = [];
      const record = async () => {
        await new Promise(resolve => requestAnimationFrame(resolve));
        frames.push([rail.getBoundingClientRect().right, workspace.getBoundingClientRect().left,
          heading.getBoundingClientRect().left, button.getBoundingClientRect().left]);
      };
      button.click();
      await record();
      await record();
      button.click();
      await record();
      button.click();
      for (let i = 0; i < 30; i++) {
        await record();
        if (!rail.getAnimations().length) break;
      }
      return frames;
    });
    await settle();
    assert.ok(frames.every(([edge, left, title, x]) => Math.abs(edge - left) < 0.6 && title >= left &&
      Math.abs(x - start.x) < 0.6), width + " sidebar or caption shifted out of alignment");
    assert.equal(await menu.getAttribute("aria-expanded"), String(compact));
    if (!compact) await menu.click();
    await snapshot("expanded");
    const layout = await page.evaluate(() => {
      const workspace = document.querySelector(".page-viewport").getBoundingClientRect();
      const targets = document.querySelectorAll(".session-heading, .session-controls, .device-name, .link-toggle, .power-control");
      const gaps = [...targets].map(el => {
        const box = el.getBoundingClientRect();
        return Math.min(box.left - workspace.left, workspace.right - box.right);
      });
      return Math.min(...gaps);
    });
    assert.ok(layout >= -1, width + " rail obscures content");
    if (width === 800) {
      assert(await first(".link-model").isVisible(), "the two-link preview has room for the adapter model");
      await first(".session-mode .select__trigger").click();
      await page.getByRole("listbox").waitFor();
      await page.keyboard.press("Escape");
      await page.getByRole("listbox").waitFor({ state: "hidden" });
      // Wait until HeroUI releases the focus scope, not just the first fade frame.
      await page.locator(".select__popover").waitFor({ state: "detached" });
      assert.equal(await menu.getAttribute("aria-expanded"), "true");
    }
    if (compact) {
      await menu.press("Escape");
      await page.waitForFunction(() => document.querySelector(".sidebar-toggle").ariaExpanded === "false");
      await settle();
      assert.equal(await menu.getAttribute("aria-expanded"), "false");
    }
  }
  await page.setViewportSize({ width: 1180, height: 860 });
  await visit("settings&settingsCategory=appearance&preset=purple&tun=1", ".theme-options");
  const selectTab = async name => page.getByRole("tab", { name, exact: true }).click();
  const themes = first(".theme-options");
  assert.equal(await themes.getByRole("radio").count(), 6);
  for (const theme of ["hypomux", "jade", "clay", "camellia", "graphite", "purple"]) {
    const choice = themes.locator(".radio").filter({ has: page.locator('input[value="' + theme + '"]') });
    await choice.locator(".radio__content").click();
    await choice.locator("input:checked").waitFor({ state: "attached" });
    await snapshot("theme-" + theme);
  }
  const picker = first(".accent-control .palette-trigger");
  const swatch = await picker.textContent();
  assert.equal(await page.locator(".color-control .color-slider").count(), 0);
  await picker.click();
  const popup = first(".palette-popover");
  await popup.waitFor();
  await popup.locator(".color-area").waitFor();
  const hue = popup.locator(".color-slider input[type=range]");
  await hue.press("ArrowRight");
  assert.notEqual(await picker.textContent(), swatch);
  await snapshot("picker");
  await page.keyboard.press("Escape");
  await popup.waitFor({ state: "detached" });
  await page.getByRole("button", { name: "撤销", exact: true }).click();
  assert.equal(await picker.textContent(), swatch);
  await selectTab("材质");
  const group = first(".surface-pairs");
  await group.getByText("突出卡片").click();
  await first(".app-shell.surface--secondary .builder-demo .card--default").waitFor();
  await snapshot("materials");
  await first('.nav-theme[aria-label="切换到深色模式"]').click();
  await first('.builder-actions [aria-label="撤销"]').click();
  await first('html[data-appearance="dark"] .app-shell.surface--default').waitFor();
  await first('.builder-actions [aria-label="重做"]').click();
  await first('html[data-appearance="dark"] .app-shell.surface--secondary').waitFor();
  await first('.nav-theme[aria-label="切换到浅色模式"]').click();
  await group.getByText("融入背景").click();
  await first(".app-shell.surface--transparent .builder-demo .card--transparent").waitFor();
  // Verify the actual computed fill on each workspace. A page-specific
  // background can hide the HeroUI variant even when the class is correct.
  for (const variant of ["transparent", "tertiary", "secondary", "default"]) {
    if (variant !== "transparent") await first(".surface-swatch.card--" + variant).click();
    const sample = first(".builder-demo .hm-card.card--" + variant);
    await sample.waitFor();
    const color = await sample.evaluate(node => getComputedStyle(node).backgroundColor);
    assert.equal(color === "rgba(0, 0, 0, 0)", variant === "transparent");
    for (const [key, surface] of [["2", ".connections-surface"], ["3", ".routing-workspace"]]) {
      await page.keyboard.press("Control+" + key);
      const card = first(surface + ".card--" + variant);
      await card.waitFor();
      assert.equal(await card.evaluate(node => getComputedStyle(node).backgroundColor), color, surface + " " + variant);
    }
    await page.keyboard.press("Control+,");
    await group.waitFor();
  }
  await page.getByRole("button", { name: "恢复材质" }).click();
  await first(".app-shell.surface--default .builder-demo .card--default").waitFor();
  await page.getByRole("button", { name: "预览弹窗" }).click();
  const dialog = page.getByRole("dialog");
  for (const [name, variant] of [["遮暗", "opaque"], ["透明", "transparent"], ["模糊", "blur"]]) {
    await dialog.getByRole("radio", { name }).click();
    await first(".modal__backdrop--" + variant + " [role=dialog]").waitFor();
    await snapshot("preview-" + variant);
  }
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "hidden" });
  await first('.builder-toolbar [aria-label="深色"]').click();
  await first('html[data-appearance="dark"]').waitFor();
  await snapshot("materials-dark");
  const canvas = async () => first(".app-shell").evaluate(node => getComputedStyle(node).backgroundColor);
  assert.equal(await canvas(), "rgb(0, 0, 0)");
  assert.equal(await first(".builder-stage").evaluate(node => getComputedStyle(node).backgroundColor), await canvas());
  assert.notEqual(await first(".builder-demo .card").evaluate(node => getComputedStyle(node).backgroundColor), await canvas());
  await first(".surface-choices .surface-swatch.surface--tertiary").click();
  assert.notEqual(await canvas(), "rgb(0, 0, 0)");
  await page.getByRole("button", { name: "恢复材质" }).click();
  assert.equal(await canvas(), "rgb(0, 0, 0)");
  await selectTab("主题");
  await snapshot("themes-dark");
  for (const size of [{ width: 640, height: 480 }, { width: 800, height: 600 }, { width: 1120, height: 800 }]) {
    await page.setViewportSize(size);
    await settle();
    await first(".theme-options").scrollIntoViewIfNeeded();
    await snapshot("themes-dark");
    if (size.width === 640) await checkColorPickers(page);
    await selectTab("材质");
    await first(".backdrop-options").scrollIntoViewIfNeeded();
    await snapshot("materials-dark");
    await selectTab("主题");
  }
  await themes.locator(".radio").filter({ hasText: "石墨" }).locator(".radio__content").click();
  await page.keyboard.press("Control+1");
  await first(".session-heading").waitFor();
  await snapshot("graphite");
  assert.equal(await canvas(), "rgb(0, 0, 0)");
  await page.keyboard.press("Control+,");
  await first(".builder-tabs").waitFor();
  await selectTab("布局与动效");
  const preference = page.getByRole("radiogroup", { name: "界面动效" });
  for (const [label, mode] of [["减少", "reduced"], ["关闭", "off"], ["完整", "standard"]]) {
    await preference.getByRole("radio", { name: label }).click();
    await first('html[data-motion="' + mode + '"]').waitFor();
    const transition = await first(".sidebar").evaluate(node => getComputedStyle(node).transitionDuration);
    assert.equal(transition === "0s", mode !== "standard");
    if (mode === "standard") {
      const replaying = await page.evaluate(() => [...document.querySelectorAll(
        ".page-transition-layer:not([hidden]), .builder-demo, .builder-panel > *")].some(
          node => node.getAnimations().some(animation => animation.playState === "running")));
      assert.equal(replaying, false, "Re-enabling motion replayed the current page");
    }
  }
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.waitForFunction(() => getComputedStyle(document.querySelector(".sidebar")).transitionDuration === "0s");
  await first(".motion-preference-note").waitFor();
  assert.ok(await page.getByRole("switch", { name: "悬停光效" }).isDisabled());
  await menu.click();
  assert.equal(await first(".sidebar").evaluate(node => node.getAnimations().length), 0);
  assert.deepEqual(errors, []);
  await page.close();
  console.log("Rail reflow & reversal, theme pairs, modal backdrops and motion preferences OK");
}

async function checkNight(browser) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 1248, height: 830, en: false, engine: "running", density: "standard", adapters: 2,
  });
  for (const [theme, name] of [["graphite", "black"], ["purple", "live"]]) {
    await visit("home&tun=1&mode=dark&preset=" + theme, ".traffic-curves .throughput-line");
    assert.equal(await first(".app-shell").evaluate(node => getComputedStyle(node).backgroundColor), "rgb(0, 0, 0)");
    const colors = await page.locator(".traffic-curves .throughput-line").evaluateAll(
      lines => lines.map(node => getComputedStyle(node).stroke));
    assert.equal(new Set(colors).size, 2);
    assert.equal(await page.locator(".link-row").count(), 2);
    await page.mouse.move(3, 3);
    if (output) await page.waitForTimeout(500);
    await save(name);
    const plot = page.getByRole("slider", { name: "网络速率历史" });
    await plot.press("ArrowLeft");
    await first(".plot-readout").waitFor();
    assert.match(await plot.getAttribute("aria-valuetext"), /下载.+上传/);
    await plot.press("Escape");
    await first(".plot-readout").waitFor({ state: "hidden" });
  }
  assert.deepEqual(errors, []);
  await page.close();
  console.log("Graphite and wisteria black workspaces, dual curves and keyboard history OK");
}

let browser;
try {
  if (output) await mkdir(output, { recursive: true });
  await server?.listen();
  browser = await chromium.launch({
    channel: "msedge", headless: true, chromiumSandbox: true,
    ignoreDefaultArgs: ["--hide-scrollbars"],
  });
  await smallWindow(browser);
  await checkWindow(browser);
  await checkNight(browser);
  if (!appearanceOnly) {
    await exercise(browser, { width: 1120, height: 800, en: false, engine: "stopped", density: "standard" });
    await exercise(browser, { width: 960, height: 680, en: true, engine: "running", density: "compact" });
  }
} finally {
  await browser?.close();
  await server?.close();
}

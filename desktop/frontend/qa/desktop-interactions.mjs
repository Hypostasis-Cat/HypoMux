// Run from desktop/frontend. Uses only the opt-in Vite fixture and a temporary
// browser profile.
import assert from "node:assert/strict";
import { access, mkdir } from "node:fs/promises";
import { createRequire } from "node:module";
import { join, resolve, sep } from "node:path";
import { checkMotion } from "./motion-interactions.mjs";
import { checkKeyboardNavigation, checkNotifications, checkUpdateFocus, checkWorkspaceLayout } from "./workspace-interactions.mjs";
import { checkWorkspaceMatrix } from "./workspace-matrix.mjs";

const appearanceOnly = process.argv.includes("--appearance");
const matrixOnly = process.argv.includes("--matrix");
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
const offline = matrixOnly || appearanceOnly || process.argv.includes("--offline") || process.argv.includes("--motion");
if (offline) {
  try {
    await access(join(fixtureDir, "index.html"));
  } catch (cause) {
    throw new Error("Run node qa/desktop-interactions.mjs --build-fixture before using the offline fixture.", { cause });
  }
}
const require = createRequire(import.meta.url);
const { chromium } = require(process.env.PLAYWRIGHT_CORE || "playwright-core");
const server = offline ? null : await (await import("vite")).createServer({
  server: { host: "127.0.0.1", port: 4288, strictPort: false, hmr: false },
  logLevel: "error",
});

async function preview(browser, {
  width, height, en, engine, density, touch = false, adapters = 3, beforeAsset, storageDisabled,
  deviceScaleFactor = 1, appearance, freshLanguage = false, browserLanguage,
}) {
  const page = await browser.newPage({
    viewport: { width, height }, locale: browserLanguage ?? (en ? "en-US" : "zh-CN"), serviceWorkers: "block",
    deviceScaleFactor, hasTouch: touch, acceptDownloads: false, offline, reducedMotion: "no-preference",
  });
  const origin = server ? server.resolvedUrls.local[0] : "http://127.0.0.1/";
  await page.context().route("**/*", async route => {
    const url = new URL(route.request().url());
    if (url.origin + "/" !== origin) return route.abort();
    if (!offline) return route.continue();
    if (beforeAsset) await beforeAsset(url.pathname);
    // The native Wails host can provide an optional script. In browser mode
    // its HEAD probe must look absent, not fail the local fixture file read.
    if (url.pathname === "/wails/custom.js") return route.fulfill({ status: 404, body: "" });
    const path = resolve(fixtureDir, url.pathname === "/" ? "index.html" : "." + decodeURIComponent(url.pathname));
    return path.startsWith(fixtureDir + sep) ? route.fulfill({ path }) : route.abort();
  });
  page.setDefaultTimeout(12000);
  const errors = [];
  page.on("pageerror", e => errors.push(e.message));
  await page.addInitScript(({ en, density, touch, storageDisabled, appearance, freshLanguage }) => {
    if (storageDisabled) {
      Object.defineProperty(window, "localStorage", {
        get() { throw new DOMException("Storage blocked", "SecurityError"); },
      });
      return;
    }
    if (!freshLanguage) localStorage.setItem("hypomux.language", en ? "en" : "zh");
    if (localStorage.getItem("hypomux.appearance.v1")) return;
    localStorage.setItem("hypomux.appearance.v1", JSON.stringify({
      accentPreset: "purple", mode: en ? "dark" : "light", density, fieldOutline: en, glassWindow: false,
      ...(touch ? { mode: "light", accentPreset: "custom", customAccent: "#fffef4", uploadColor: "#fffef4" } : {}),
      ...appearance,
    }));
  }, { en, density, touch, storageDisabled, appearance, freshLanguage });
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

// Presets tint the base palette. Resolve the expected token independently of
// the actual surface so the check also catches an unintended transparent fill.
async function paletteColor(page, token) {
  return page.evaluate(token => {
    const swatch = document.createElement("span");
    swatch.style.backgroundColor = "var(" + token + ")";
    document.body.append(swatch);
    const color = getComputedStyle(swatch).backgroundColor;
    swatch.remove();
    return color;
  }, token);
}

async function checkSurfaces({ page, first, visit, save }, en, touch = false) {
  await visit("settings&settingsCategory=appearance", ".style-options");
  const panel = first(".style-options");
  assert.equal(await panel.getByRole("radio").count(), 4);
  const frame = () => page.locator(".app-shell, .titlebar, .sidebar, .page-viewport").evaluateAll(nodes =>
    nodes.map(node => {
      const { x, y, width, height } = node.getBoundingClientRect();
      return [x, y, width, height, node.closest("[data-slot=surface]")?.matches(".app-shell")];
    }));
  const before = await frame();
  assert.equal(before.length, 4);
  assert(before.every(row => row[4]), "the caption, sidebar and page must share one HeroUI Surface");
  const sidebarPaint = material => first(".sidebar").evaluate((node, material) => {
    // Emulate an accepted Windows backdrop for this style read only.
    const root = document.documentElement;
    if (material) root.dataset.nativeBackdrop = material;
    const paint = style => [style.backgroundColor, style.backgroundImage, style.backdropFilter];
    const rail = paint(getComputedStyle(node));
    const caption = paint(getComputedStyle(document.querySelector(".titlebar"), "::before"));
    if (material) delete root.dataset.nativeBackdrop;
    return { rail, caption };
  }, material);
  const railPaint = color => ({ rail: [color, "none", "none"], caption: [color, "none", "none"] });
  const transparent = railPaint("rgba(0, 0, 0, 0)");
  assert.deepEqual(await sidebarPaint(), railPaint(await paletteColor(page, "--chrome")));
  const themeTrack = () => first(".nav-themes").evaluate(node => getComputedStyle(node).backgroundColor);
  assert.equal(await themeTrack(), await paletteColor(page, "--wash"));
  if (!en) {
    const defaultWindow = () => page.evaluate(() => {
      const shell = document.querySelector(".app-shell");
      const wallpaper = getComputedStyle(shell.querySelector(".wallpaper-image"));
      return [getComputedStyle(shell).backgroundColor, wallpaper.backgroundColor, wallpaper.backgroundImage];
    });
    const canvas = [await paletteColor(page, "--window"), "rgba(0, 0, 0, 0)", "none"];
    assert.deepEqual(await defaultWindow(), canvas);
    await page.getByRole("button", { name: "紫雾薄荷", exact: true }).click();
    await first("html[data-background-source=builtin]").waitFor();
    assert.notEqual((await defaultWindow())[2], "none");
    assert.deepEqual(await sidebarPaint(), transparent, "sidebar obscured the wallpaper");
    await page.getByRole("button", { name: "默认背景", exact: true }).click();
    await first("html[data-background-source=system]").waitFor();
    assert.deepEqual(await defaultWindow(), canvas);
  }
  const choose = async style => {
    const option = panel.locator('[data-style="' + style + '"]');
    if (touch) await option.tap();
    else await option.click();
    await panel.locator("input:checked[value=" + style + "]").waitFor({ state: "attached" });
    assert.deepEqual(await frame(), before);
    assert(await panel.evaluate(node => [node, ...node.querySelectorAll(".radio__content")]
      .every(el => el.scrollWidth <= el.clientWidth + 1)), "style choices overflowed");
  };
  // Browser previews have no DWM compositor. Both Windows choices must keep
  // an opaque host and a readable, adjustable in-app fallback.
  for (const style of ["mica", "acrylic"]) {
    await choose(style);
    await first(".material-note").waitFor();
    assert.equal(await page.locator("html[data-native-backdrop]").count(), 0);
    await first(".background-heading .slider").waitFor();
    assert.deepEqual(await sidebarPaint(style), transparent, "sidebar obscured " + style);
    assert.equal(await themeTrack(), await paletteColor(page, "--field-background"), "opaque theme switch on " + style);
  }
  await choose("glass");
  await first(".material-note").waitFor({ state: "hidden" });
  assert.deepEqual(await sidebarPaint(), transparent, "sidebar obscured the in-app glass background");
  assert.equal(await themeTrack(), await paletteColor(page, "--field-background"));
  const transparency = page.getByRole("slider", { name: en ? "Transparency" : "透明度", exact: true });
  assert.equal(await transparency.inputValue(), "80");
  await transparency.press("ArrowLeft");
  await page.getByRole("slider", { name: en ? "Blur" : "模糊程度", exact: true }).press("ArrowRight");
  await page.waitForFunction(() => getComputedStyle(document.querySelector(".wallpaper-overlay")).backdropFilter.includes("blur(21px)"));
  await save("glass-settings");
  await page.waitForFunction(() => {
    const value = JSON.parse(localStorage.getItem("hypomux.appearance.v1"));
    return value?.interfaceStyle === "glass" && value.glassBlur === 21 && value.glassTransparency === 79 &&
      !("glassWindow" in value) && !("material" in value) && !("cardSurface" in value);
  });
  await visit("home", ".traffic-card");
  assert.equal(await first("html").evaluate(n => n.style.getPropertyValue("--glass-transparency")), "0.79");
  assert.equal(await first(".traffic-card").evaluate(n => getComputedStyle(n).backdropFilter), "blur(21px) saturate(1.4)");
  await save("glass-home");
}

async function exercise(browser, settings) {
  const { width, height, en, engine, density } = settings;
  const { page, first, visit, save, errors } = await preview(browser, settings);
  // Check the held state, before releasing the pointer or key clears it.
  const checkUnfilledPress = async (selector, keyboard = false) => {
    const action = first(selector);
    const fill = () => action.evaluate(node => getComputedStyle(node).backgroundColor);
    const idle = await fill();
    if (keyboard) {
      await action.focus();
      await page.keyboard.down("Space");
    } else {
      await action.hover();
      await page.mouse.down();
    }
    try {
      await first(selector + "[data-pressed=true]").waitFor();
      await action.evaluate(node => Promise.allSettled(node.getAnimations()
        .filter(animation => animation.transitionProperty === "background-color").map(animation => animation.finished)));
      assert.equal(await fill(), idle, selector + " gained a background on press");
    } finally {
      if (keyboard) await page.keyboard.up("Space");
      else {
        await page.mouse.move(3, 3);
        await page.mouse.up();
      }
    }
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
  const linkAddress = first(".device-address span[data-copyable]");
  await page.mouse.move(4, 6);
  await linkAddress.hover();
  const addressTip = first(".hm-hint[role=tooltip]");
  await addressTip.waitFor();
  assert.ok((await addressTip.innerText()).includes(await linkAddress.innerText()));
  assert.equal(await linkAddress.getAttribute("title"), null, "native and HeroUI tooltips must not overlap");
  await page.mouse.move(4, 6);
  await addressTip.waitFor({ state: "hidden" });
  await checkUnfilledPress(".nav-destination[aria-current]");
  await checkUnfilledPress(".link-expand-all");
  if (engine === "running") await checkUnfilledPress(".history-toggle");
  const toggle = first(".link-toggle .switch__control");
  await toggle.scrollIntoViewIfNeeded();
  const positions = () => page.locator(".link-row, .link-toggle .switch__control, .route-core, .link-select-all")
    .evaluateAll(items => items.map(el => {
      const { x, y, width, height } = el.getBoundingClientRect();
      return [x, y, width, height];
    }));
  const initial = await positions();
  const thumbOffset = () => toggle.evaluate(track =>
    Math.round(track.querySelector(".switch__thumb").getBoundingClientRect().left - track.getBoundingClientRect().left));
  const selectedOffset = await thumbOffset();
  assert.ok(selectedOffset > 12);
  for (const selected of [false, true]) {
    await toggle.click();
    const row = ".link-row:first-child[data-selected=" + selected + "]";
    await first(row).waitFor();
    assert.deepEqual(await positions(), initial, "selection displaced a row or a control");
    await first(row + '[aria-busy="false"]').waitFor();
    await toggle.evaluate(track => Promise.all(track.querySelector(".switch__thumb").getAnimations()
      .map(animation => animation.finished.catch(() => {}))));
    assert.equal(await thumbOffset(), selected ? selectedOffset : 2, "thumb stopped outside its track position");
    assert.deepEqual(await positions(), initial, "the saved result moved the controls");
    await page.mouse.move(6, 6);
    await page.waitForFunction(selector => getComputedStyle(document.querySelector(selector), "::before").opacity === "0", row);
    if (!selected) await save("link-off");
  }
  const details = first(".link-row:nth-child(2) .link-details-toggle button");
  const measureControls = () => page.locator(".links-heading, .session-controls, .link-row:nth-child(2) .link-toggle")
    .evaluateAll(elements => elements.map(el => [el.getBoundingClientRect().x, el.getBoundingClientRect().width]));
  const collapsedLayout = await measureControls();
  const switchTop = () => first(".link-row:nth-child(2) .link-toggle").evaluate(el =>
    el.getBoundingClientRect().top - el.closest(".link-row").getBoundingClientRect().top);
  const collapsedTop = await switchTop();
  await details.click();
  await first(".link-addresses").waitFor();
  await page.waitForFunction(() => {
    const wrap = document.querySelector(".link-row:nth-child(2) .link-details-wrap");
    return !wrap || wrap.clientHeight >= wrap.scrollHeight - 1;
  });
  assert.equal(await switchTop(), collapsedTop, "opening details moved the switch within its row");
  assert.equal(await page.locator(".link-addresses code").count(), 2);
  assert.deepEqual(await measureControls(), collapsedLayout, "showing a scrollbar shifted controls");
  await save("dual-stack");
  await details.click();
  await first(".link-addresses").waitFor({ state: "detached" });
  assert.equal(await switchTop(), collapsedTop, "closing details moved the switch within its row");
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
    await checkUnfilledPress(".workspace-hint", true);
    await checkUnfilledPress(workspace === "connections" ? ".connection-sort-button" : ".routing-reload");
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
  const alert = page.locator(".alert-dialog__dialog");
  await alert.getByRole("button", { name: en ? "Cancel" : "取消" }).waitFor();
  await page.waitForFunction(() => document.activeElement?.matches('[role=alertdialog] .button--secondary'));
  await save("confirm-cancel");
  await page.keyboard.press("Escape");
  await alert.waitFor({ state: "hidden" });
  await first(".routing-delete:focus").waitFor();
  assert.equal(await page.locator(".routing-grid tbody .is-selected").count(), 1);

  await visit("policy", ".policy-link");
  const policyTabs = page.locator(".policy-tabs [role=tab]");
  const policyFooter = first(".policy-actions");
  const footerBefore = await policyFooter.boundingBox();
  assert.equal(await first(".policy-link .number-field__input").isDisabled(), engine === "running");
  await save("policies");
  if (engine === "stopped") {
    const preferences = page.locator(".policy-preferences .preference");
    const geometry = () => preferences.evaluateAll(rows => rows.map(row => [row.offsetTop, row.offsetHeight]));
    const initial = await geometry();
    assert.equal(initial.length, 3);
    for (const row of await preferences.all()) {
      const input = row.getByRole("switch");
      const checked = await input.isChecked();
      for (const expected of [!checked, checked]) {
        await row.locator(".switch__content").click();
        assert.equal(await input.isChecked(), expected);
        assert.deepEqual(await geometry(), initial, "switch changed scheduling row height or position");
        assert.equal(await policyFooter.getAttribute("data-dirty"), String(expected !== checked));
      }
    }
    const daily = first(".policy-link .number-field__input");
    for (const value of ["125", ""]) {
      await daily.fill(value);
      await daily.press("Tab");
      assert.equal(await policyFooter.getAttribute("data-dirty"), String(!!value));
      assert.equal(await first(".policy-refresh").isDisabled(), !!value);
    }
    await first(".policy-game-info").press("Enter");
    await first(".policy-game-help").waitFor();
    assert.deepEqual(await geometry(), initial);
    await page.keyboard.press("Escape");
    await first(".policy-game-help").waitFor({state: "hidden"});
  }
  await policyTabs.nth(0).press("ArrowRight");
  await first(".policy-empty").waitFor();
  if (engine === "stopped") {
    await first(".policy-heading button").click();
    await first(".policy-app input:focus").waitFor();
    await first(".policy-app input").fill("steam.exe");
    await save("app-limits");
  }
  await policyTabs.nth(1).press("ArrowRight");
  await first(".policy-sites textarea").waitFor();
  assert.deepEqual(await policyFooter.boundingBox(), footerBefore, "policy actions shifted between tabs");
  await policyTabs.nth(2).press("ArrowLeft");
  if (engine === "stopped") assert.equal(await first(".policy-app input").inputValue(), "steam.exe");

  await visit("tools", "[data-tool=transfer]");
  const openTransfer = first("[data-tool=transfer]");
  await openTransfer.press("Enter");
  await first(".health-page h1:focus").waitFor();
  const diagnostics = page.locator(".health-subnav [role=tab]");
  assert.equal(await diagnostics.nth(3).getAttribute("aria-selected"), "true");
  await page.locator(".transfer-choice").nth(0).click();
  await page.locator(".transfer-choice").nth(1).click();
  assert.equal(await first(".transfer-probe input").isChecked(), false);
  assert.match(await first(".transfer-notes").innerText(), /48 MiB/);
  await first(".transfer-probe .checkbox__content").click();
  await first(".transfer-body .input").fill("https://example.test/archive.zip");
  await page.waitForFunction(() => !document.querySelector(".transfer-probe input").checked);
  assert.equal(await first(".transfer-actions .button--primary").isDisabled(), true, "preview must not download");
  await save("transfer");
  // Keep a draft through both a tab switch and a round trip to the toolbox.
  await diagnostics.nth(0).click();
  await first(".health-link-page").waitFor();
  await diagnostics.nth(3).click();
  const backToTools = page.getByRole("button", { name: en ? "Back to toolbox" : "返回工具箱" });
  await backToTools.click();
  await first("[data-tool=transfer]:focus").waitFor();
  for (const [index, id] of ["link", "nat", "mtu"].entries()) {
    const selector = `[data-diagnostic=${id}]`;
    await first(selector).click();
    await first(".health-page h1:focus").waitFor();
    await page.waitForFunction(i => document.querySelectorAll(".health-subnav [role=tab]")[i]?.ariaSelected === "true", index);
    await backToTools.click();
    await first(selector + ":focus").waitFor();
  }
  await openTransfer.click();
  await first(".transfer-body .input:visible").waitFor();
  assert.equal(await first(".transfer-body .input").inputValue(), "https://example.test/archive.zip");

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

  const dns = first(".settings-resolver-card");
  const rows = dns.locator(".settings-address-entry");
  const primary = await rows.first().locator("input").inputValue();
  await dns.locator(".settings-address-add").click();
  await rows.nth(1).locator("input").fill("192.0.2.53");
  await rows.nth(1).locator(".dns-grip").dragTo(rows.first().locator(".dns-grip"));
  assert.equal(await rows.first().locator("input").inputValue(), "192.0.2.53");
  await dns.getByRole("button", { name: en ? "Move DNS 1 down" : "下移 DNS 1" }).click();
  assert.equal(await rows.first().locator("input").inputValue(), primary);
  await page.getByRole("button", { name: en ? /Encrypted DNS query mode$/ : /加密 DNS 查询模式$/ }).click();
  await page.getByRole("option", { name: en ? "In order" : "按顺序尝试" }).click();
  // The listbox owns Ctrl+S until its exit animation has completed.
  await page.locator('[role="listbox"]').waitFor({ state: "detached" });
  const preference = page.getByRole("switch", { name: en ? "Prefer custom DNS" : "自定义 DNS 优先" });
  await preference.press("Space");
  assert.ok(await preference.isChecked());
  await first(".preference-status[data-dirty=true]").waitFor();
  await page.keyboard.press("Control+s");
  await first(".preference-status[data-dirty=false][data-busy=false]").waitFor();
  assert.ok(await preference.isChecked());
  assert.equal(await rows.nth(1).locator("input").inputValue(), "192.0.2.53");
  await save("dns-order");

  await visit("tools", ".toolbox-grid");
  const blocked = first("[data-tool=hotspot] .switch[data-disabled] .switch__control");
  if (await blocked.isVisible()) {
    const box = await blocked.boundingBox();
    await page.mouse.click(box.x + box.width / 2, box.y + box.height / 2);
    assert(await first(".toolbox-grid").isVisible(), "a disabled switch opened its card");
  }
  const shortcuts = await page.locator(".diagnostic-list button[data-diagnostic]").all();
  assert.equal(shortcuts.length, 4);
  for (const item of [first(".toolbox-tile-open"), ...shortcuts]) {
    const diagnostic = await item.getAttribute("data-diagnostic");
    const iconFill = () => item.locator(".tool-icon").evaluate(icon => getComputedStyle(icon).backgroundColor);
    const idleFill = diagnostic && await iconFill();
    await item.hover();
    const before = await item.boundingBox();
    await page.mouse.down();
    // Sample the sustained pressed state after the default button animation.
    await page.waitForTimeout(230);
    assert.deepEqual(await item.boundingBox(), before, "pressed action resized");
    if (diagnostic) {
      assert.ok(await item.evaluate(node => node.hasAttribute("data-pressed")), diagnostic + " did not enter its pressed state");
      assert.equal(await iconFill(), idleFill, diagnostic + " added a background behind the icon on press");
      if (diagnostic === "mtu") await save("mtu-pressed");
    }
    await page.mouse.move(width - 12, height - 12);
    await page.mouse.up();
  }
  await first("[data-tool=steam] .switch__control").click();
  await first("[data-tool=steam] .switch[data-selected]").waitFor();
  assert(await first(".toolbox-grid").isVisible());
  const heading = await first("[data-tool=steam] h2").boundingBox();
  await page.mouse.click(heading.x + 8, heading.y + 8);
  await first(".steam-tool-card").waitFor();
  const history = first(".steam-region-history .disclosure__trigger");
  await history.press("Enter");
  await first(".steam-region-history li").waitFor();
  assert.ok((await history.boundingBox()).height < 48, "region history trigger should stay on one line");
  await save("steam-regions");
  await history.press("Space");
  await first(".steam-region-history li").waitFor({state: "hidden"});
  await first(".tool-view .page-heading-copy button").click();
  await first(".toolbox-tile-open:focus").waitFor();
  await first("[data-tool=hotspot] .toolbox-tile-open").click();
  const compatibility = first(".hotspot-compatibility");
  await compatibility.locator(".switch:not([data-disabled])").waitFor();
  await page.waitForFunction(() => !document.querySelector(".hotspot-settings-content").getAnimations()
    .some(animation => animation.playState === "running"));
  const hotspotRows = () => first(".hotspot-settings").evaluate(card => {
    const top = card.getBoundingClientRect().top;
    return Array.from(card.querySelectorAll(".hotspot-fields > *, .hotspot-actions")).filter(row => row.offsetHeight)
      .map(row => [Math.round(row.getBoundingClientRect().top - top), row.offsetHeight]);
  });
  const beforeMode = await hotspotRows();
  const password = first(".hotspot-fields .input-group__input");
  const reveal = first(".hotspot-fields .input-group .toggle-button");
  for (const type of ["text", "password"]) {
    await reveal.press("Space");
    assert.equal(await password.getAttribute("type"), type);
    assert.equal(await reveal.getAttribute("aria-pressed"), String(type === "text"));
    assert.deepEqual(await hotspotRows(), beforeMode, "password visibility moved other controls");
  }
  for (const checked of [true, false]) {
    await compatibility.locator(".switch__content").click();
    assert.equal(await compatibility.getByRole("switch").isChecked(), checked);
    assert.deepEqual(await hotspotRows(), beforeMode, "compatibility mode shifted the hotspot fields");
  }
  await save("hotspot");

  await visit("about&update=available", ".about-header");
  await checkUnfilledPress(".about-history");
  for (const [name, expected] of [
    [en ? "Terms of use" : "使用条款", /AGPL-3.0/],
    [en ? "Open-source license" : "开源许可", /END OF TERMS AND CONDITIONS/],
    [en ? "Font licenses" : "字体许可", /OPEN FONT LICENSE/i],
  ]) {
    const trigger = page.getByRole("button", { name, exact: true });
    await trigger.focus();
    await page.keyboard.press("Enter");
    const body = page.getByRole("dialog", { name }).getByRole("region", { name });
    await body.waitFor();
    assert.equal(await body.evaluate(el => el.scrollTop), 0);
    await body.focus();
    await page.keyboard.press("Control+a");
    assert.match(await selection(), expected);
    await page.keyboard.press("Escape");
    await body.waitFor({ state: "hidden" });
    await page.waitForFunction(name => document.activeElement?.getAttribute("aria-label") === name, name);
  }
  assert.equal(await drag(".about-identity p"), "");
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

// Regression for the row that shows a changed multipath destination. Text
// assertions alone don't catch a dropdown shifted above its match field.
async function checkRoutingAlignment(browser) {
  for (const [width, height, en, density] of [[1000, 720, true, "comfortable"], [880, 660, false, "compact"]]) {
    const { page, visit, first, save, errors } = await preview(browser, { width, height, en, density, engine: "running" });
    await visit("routing&multipath=changed&tun=1", ".routing-row.has-error .routing-rule-detail");
    const measure = () => first(".routing-row.has-error").evaluate(row => {
      const box = selector => row.querySelector(selector).getBoundingClientRect();
      const controls = [".checkbox__control", ".switch__control", ".routing-cell-input", ".select__trigger", ".routing-rule-status"].map(box);
      const centers = controls.map(rect => rect.y + rect.height / 2);
      const detail = box(".routing-rule-detail");
      const status = row.querySelector(".routing-rule-status");
      const grid = row.closest(".table__scroll-container");
      return {
        offset: Math.max(...centers) - Math.min(...centers),
        gap: detail.top - Math.max(...controls.map(rect => rect.bottom)),
        overflow: Math.max(grid.scrollWidth - grid.clientWidth, detail.right - row.getBoundingClientRect().right,
          status.scrollWidth - status.clientWidth),
      };
    });
    // Exercise a common port change and a long pair of IPv4 endpoints.
    for (const long of [false, true]) {
      if (long) {
        await first(".routing-row.has-error .routing-endpoint").evaluate(el => {
          el.textContent = "TCP 203.100.100.200:65535 → 198.100.100.200:65535";
        });
      }
      const m = await measure();
      assert.ok(m.offset <= 1 && m.gap >= 2 && m.overflow <= 1, `Routing ${width}px: ${JSON.stringify(m)}`);
      if (!long) await save("routing-target-change");
    }
    await first(".routing-compose").click();
    const draft = first(".routing-add-row input");
    await draft.fill("unfinished.exe");
    await first(".routing-multipath button").click();
    await first(".gateway-page h1:focus").waitFor();
    await page.getByRole("button", { name: en ? "Advanced tools" : "高级工具" }).click();
    await first(".gateway-exits .alert").waitFor();
    await save("gateway-target-change");
    await page.getByRole("button", { name: en ? "Back to routing" : "返回分流规则" }).click();
    await first(".routing-multipath button:focus").waitFor();
    assert.equal(await draft.inputValue(), "unfinished.exe");
    await page.keyboard.press("Control+4");
    await first(".toolbox-grid").waitFor();
    await page.keyboard.press("Control+8");
    await first(".gateway-actions .button--secondary").click();
    await first(".routing-page h1:focus").waitFor();
    assert.equal(await draft.inputValue(), "unfinished.exe");
    await page.getByRole("button", { name: en ? "Back to Cloud Gateway" : "返回云端网关" }).click();
    await first(".gateway-actions button:focus").waitFor();
    await first(".gateway-list button").click();
    const fields = page.locator(".mp-fields input:visible");
    assert.equal(await fields.nth(0).inputValue(), "remote_ab");
    assert.equal(await fields.nth(1).inputValue(), "1.1.1.1:443");
    await save("gateway-proxy");
    await first(".mp-action button").click();
    await first(".mp-access").waitFor();
    await page.getByRole("button", { name: en ? "Show password" : "显示密码" }).click();
    assert.match(await first(".mp-access").innerText(), /offline-preview-only/);
    const tabs = page.locator(".gateway-page [role=tab]");
    await tabs.nth(2).click();
    assert.equal(await first(".mp-action button").isDisabled(), true);
    await tabs.nth(1).click();
    assert.doesNotMatch(await first(".mp-access").innerText(), /offline-preview-only/);
    await first(".mp-action button").click();
    await first(".mp-access").waitFor({ state: "hidden" });
    await tabs.nth(2).click();
    await first(".mp-action button").click();
    await first(".mp-results").waitFor();
    assert.equal(await page.locator(".mp-path").count(), 2);
    await save("gateway-result");
    assert.deepEqual(errors, []);
    await page.close();
  }
  console.log("Multipath rule alignment and wrapping OK");
}

async function checkManualRuleScrolling(browser) {
  for (const [width, height] of [[1250, 810], [930, 620]]) {
    const { page, first, visit, errors } = await preview(browser, { width, height, engine: "stopped", density: "standard" });
    await visit("routing&extraRules=38", ".routing-row");
    assert.equal(await page.locator(".routing-row").count(), 40);
    const scroll = first(".routing-grid .table__scroll-container");
    for (const reopen of [false, true]) {
      if (reopen) {
        await first(".routing-compose").click();
        await first(".routing-add-row").waitFor();
        await first(".routing-compose").click();
        await first(".routing-add-row").waitFor({ state: "hidden" });
      }
      assert.ok(await scroll.evaluate(el => el.scrollHeight > el.clientHeight), "the closed editor must leave a scrollable table");
      await scroll.hover();
      await page.mouse.wheel(0, 3000);
      await page.waitForFunction(() => {
        const table = document.querySelector(".routing-grid .table__scroll-container");
        const bottom = table.querySelector(".routing-row:last-child").getBoundingClientRect().bottom;
        return table.scrollTop > 0 && bottom <= Math.min(innerHeight, table.getBoundingClientRect().bottom) + 1;
      });
      await scroll.evaluate(el => { el.scrollTop = 0; });
    }
    assert.deepEqual(errors, []);
    await page.close();
  }
}

async function checkProxyServers(browser) {
  for (const [width, height, en] of [[960, 640, true], [640, 480, false]]) {
    const { page, first, visit, save, errors } = await preview(browser, { width, height, en, engine: "stopped", density: "standard" });
    const button = (zh, english) => page.getByRole("button", { name: en ? english : zh, exact: true });
    await visit("routing", ".routing-row");
    await page.getByRole("tab", { name: en ? "Proxy servers" : "代理服务器" }).click();
    await first(".upstream-empty").waitFor();
    assert.ok(await first(".upstream-empty").evaluate(el => {
      const center = node => { const r = node.getBoundingClientRect(); return r.left + r.width / 2; };
      return Math.abs(center(el.querySelector("svg")) - center(el.querySelector("strong"))) < 1;
    }), "proxy icon and empty-state label must align");
    await save("proxy-empty");
    const add = button("添加代理", "Add proxy");
    await add.click();
    const dialog = page.getByRole("dialog");
    await dialog.getByLabel(en ? "Name" : "名称", { exact: true }).fill("Office");
    await dialog.getByText(en ? "Use authentication" : "需要用户名和密码").click();
    await dialog.getByLabel(en ? "Username" : "用户名", { exact: true }).fill("demo");
    await dialog.getByLabel(en ? "Password" : "密码", { exact: true }).fill("fixture");
    await button("检测代理", "Test proxy").click();
    await dialog.locator(".upstream-probe").waitFor();
    await page.waitForFunction(() => !document.querySelector(".upstream-feedback").closest(".notice-transition").getAnimations().length);
    assert.ok(await dialog.evaluate(el => {
      const output = el.querySelector(".upstream-probe").getBoundingClientRect();
      const footer = el.querySelector(".modal__footer").getBoundingClientRect();
      return output.bottom < footer.top && output.top >= el.querySelector(".modal__body").getBoundingClientRect().bottom
        && footer.bottom <= innerHeight && el.scrollWidth <= el.clientWidth + 1;
    }), "probe results and actions must remain visible outside the scrolling fields");
    await save("proxy-dialog");
    await button("保存代理", "Save proxy").click();
    await first(".upstream-row").waitFor();
    await button("检测代理 Office", "Test proxy Office").click();
    await first(".upstream-row .upstream-probe").waitFor();
    await save("proxy-list");
    await page.getByRole("tab", { name: en ? "Manual rules" : "手动规则" }).click();
    await first(".routing-compose").click();
    await first(".routing-add-row .hm-choice").waitFor();
    const choices = page.locator(".routing-add-row .select__trigger");
    assert.equal(await choices.count(), 2);
    if (width === 640) {
      const [exit, proxy] = await choices.evaluateAll(nodes => nodes.map(n => n.getBoundingClientRect().top));
      assert.ok(Math.abs(exit - proxy) <= 1, "keep both routing selectors together");
    }
    await choices.last().click();
    await page.getByRole("option", { name: /Office/ }).click();
    await save("proxy-rules");
    await button("更多规则操作", "More rule actions").click();
    await page.getByRole("menuitem", { name: en ? "Batch add" : "批量添加" }).click();
    await first(".routing-batch-dialog textarea:focus").waitFor();
    await page.waitForFunction(() => {
      const backdrop = document.querySelector(".routing-batch-dialog")?.closest(".modal__backdrop");
      return backdrop && getComputedStyle(backdrop).opacity === "1" && getComputedStyle(backdrop.querySelector(".modal__container")).opacity === "1";
    });
    assert.equal((await first(".routing-batch-proxy .select__value").innerText()).trim(), "Office");
    assert.ok(await first(".routing-batch-proxy").evaluate(el => Math.abs(el.clientWidth - el.parentElement.clientWidth) <= 1));
    await save("proxy-batch");
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "hidden" });
    await page.getByRole("tab", { name: en ? "Rule set subscriptions" : "规则集订阅" }).click();
    await first(".routing-rulesets-row").waitFor();
    assert.equal(await first(".ruleset-list-heading span").innerText(), en ? "1 subscription" : "1 个订阅");
    await save("subscriptions");
    const exit = first(".routing-rulesets-row .ruleset-row-exit .select__trigger");
    await exit.scrollIntoViewIfNeeded();
    assert.ok(await exit.isDisabled());
    assert.ok((await exit.innerText()).includes(en ? "Exit" : "出口"));
    assert.ok(await first(".routing-rulesets-row").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    await save("subscription-exit");
    // Probe worst-case unbroken text without changing the shared preview.
    assert.ok(await first(".routing-rulesets-row").evaluate(row => {
      row.querySelector(".routing-rulesets-name").textContent = "W".repeat(64);
      row.querySelector(".ruleset-source").textContent = "https://example.test/" + "a".repeat(1800);
      row.querySelector(".ruleset-row-exit .select__value").textContent = "Ethernet".repeat(12);
      return [row, ...row.querySelectorAll(".routing-rulesets-main, .ruleset-title-line, .ruleset-row-exit")]
        .every(node => node.scrollWidth <= node.clientWidth + 1);
    }), "a long subscription name, URL or exit must fit in its row");

    await visit("settings&settingsCategory=advanced", ".automation-requests .switch");
    const requests = first(".automation-requests");
    await requests.evaluate(el => el.closest(".pref-section").scrollIntoView({ block: "start" }));
    assert.equal(await requests.getByRole("switch").count(), 5);
    assert.ok(await requests.evaluate(el => [...el.querySelectorAll(".preference")].every(row => row.scrollWidth <= row.clientWidth + 1)));
    await save("automation");
    assert.deepEqual(errors, []);
    await page.close();
  }
  console.log("Proxy management, manual and batch rules, and CLI permissions OK");
}

async function smallWindow(browser) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 640, height: 480, en: true, engine: "running", density: "comfortable", touch: true,
  });
  await visit("policy", ".policy-link");
  for (const tab of await page.locator(".policy-tabs [role=tab]").all()) {
    await tab.tap();
    assert.ok(await first(".policy-scroll").evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    assert.ok(await first(".policy-actions").evaluate(el => el.getBoundingClientRect().bottom <= innerHeight));
  }
  await visit("gateway&multipath=1", ".gw-setup");
  await first(".gateway-page .page-heading .button--secondary").tap();
  await first(".gateway-list").waitFor();
  for (const expanded of [false, true]) {
    if (expanded) {
      await first(".sidebar-toggle").tap();
      await page.waitForFunction(() => document.querySelector(".sidebar-toggle").ariaExpanded === "true"
        && !document.querySelector(".sidebar").getAnimations().length);
    }
    assert.ok(await first(".sidebar").evaluate(el => el.scrollHeight <= el.clientHeight + 1), "sidebar overflow");
    for (const tab of await page.locator(".gateway-page [role=tab]").all()) {
      await tab.tap();
      assert.ok(await first(".gateway-page").evaluate(el => el.scrollWidth <= el.clientWidth + 1), "gateway overflow");
    }
  }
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
    await checkSurfaces({ page, first, visit, save }, true, true);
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
  const chooseStyle = async name => first('.style-art[data-style="' + name + '"]').click();
  await chooseStyle("glass");
  await first('html[data-theme="glass-light"]').waitFor();
  await page.getByRole("button", { name: "晨曦" }).click();
  await first('html[data-builtin-background="dawn"]').waitFor();
  await snapshot("glass");
  const transparency = page.getByRole("slider", { name: "透明度", exact: true });
  const wallpaperOpacity = () => first(".wallpaper-layer").evaluate(node => Number(getComputedStyle(node).opacity));
  const initialOpacity = await wallpaperOpacity();
  assert(initialOpacity > 0 && initialOpacity < 1);
  await transparency.press("Home");
  assert.equal(await wallpaperOpacity(), 0);
  await transparency.press("End");
  assert(await wallpaperOpacity() > initialOpacity);
  assert.equal(await first(".builder-panel").evaluate(node => getComputedStyle(node).opacity), "1");
  await page.getByRole("button", { name: "默认背景" }).click();
  await chooseStyle("default");
  await chooseStyle("glass");
  await first('.nav-theme[aria-label="切换到深色模式"]').click();
  await first('html[data-theme="glass-dark"]').waitFor();
  await first('.builder-actions [aria-label="撤销"]').click();
  await first('html[data-theme="dark"]').waitFor();
  await first('.builder-actions [aria-label="重做"]').click();
  await first('html[data-theme="glass-dark"]').waitFor();
  await snapshot("glass-dark");

  // Compare the rendered surface on each workspace, including portalled controls.
  const fill = selector => first(selector).evaluate(node => {
    const { backgroundColor, backdropFilter } = getComputedStyle(node);
    return [backgroundColor, backdropFilter];
  });
  const sample = await fill(".builder-panel");
  assert.equal(sample[1], "blur(20px) saturate(1.4)");
  await picker.click();
  await popup.waitFor();
  assert.match((await fill(".palette-popover"))[1], /blur/);
  await page.keyboard.press("Escape");
  await popup.waitFor({ state: "detached" });
  for (const [key, selector] of [["1", ".traffic-card"], ["8", ".gw-welcome"], ["2", ".connections-surface"], ["3", ".routing-workspace"]]) {
    await page.keyboard.press("Control+" + key);
    await first(selector).waitFor();
    assert.deepEqual(await fill(selector), sample, selector);
    await snapshot("glass-" + key);
  }
  await page.keyboard.press("Control+,");
  await first(".style-options").waitFor();
  await page.emulateMedia({ forcedColors: "active" });
  assert.equal((await fill(".builder-panel"))[1], "none");
  assert.equal(await first(".wallpaper-layer").evaluate(el => getComputedStyle(el).display), "none");
  await page.emulateMedia({ forcedColors: "none" });
  await chooseStyle("default");
  const canvas = async () => first(".app-shell").evaluate(node => getComputedStyle(node).backgroundColor);
  assert.equal(await canvas(), await paletteColor(page, "--window"));
  assert.notEqual((await fill(".builder-panel"))[0], await canvas());
  assert.equal((await fill(".builder-panel"))[1], "none");
  await snapshot("themes-dark");
  for (const size of [{ width: 640, height: 480 }, { width: 800, height: 600 }, { width: 1120, height: 800 }]) {
    await page.setViewportSize(size);
    await settle();
    await first(".theme-options").scrollIntoViewIfNeeded();
    await snapshot("themes-dark");
    if (size.width === 640) await checkColorPickers(page);
    await chooseStyle("glass");
    await snapshot("glass-settings-dark");
    await chooseStyle("default");
  }
  await themes.locator(".radio").filter({ hasText: "石墨" }).locator(".radio__content").click();
  await page.keyboard.press("Control+1");
  await first(".session-heading").waitFor();
  await snapshot("graphite");
  assert.equal(await canvas(), await paletteColor(page, "--window"));
  await page.keyboard.press("Control+,");
  await first(".display-fields").waitFor();
  const preference = page.getByRole("radiogroup", { name: "界面动效" });
  for (const [label, mode] of [["减少", "reduced"], ["关闭", "off"], ["完整", "standard"]]) {
    await preference.getByRole("radio", { name: label }).click();
    await first('html[data-motion="' + mode + '"]').waitFor();
    const transition = await first(".sidebar").evaluate(node => getComputedStyle(node).transitionDuration);
    assert.equal(transition === "0s", mode !== "standard");
    if (mode === "standard") {
      const replaying = await page.evaluate(() => [...document.querySelectorAll(
        ".page-transition-layer:not([hidden]), .style-options, .builder-panel > *")].some(
          node => node.getAnimations().some(animation => animation.playState === "running")));
      assert.equal(replaying, false, "Re-enabling motion replayed the current page");
    }
  }
  await page.emulateMedia({ reducedMotion: "reduce" });
  await page.waitForFunction(() => getComputedStyle(document.querySelector(".sidebar")).transitionDuration === "0s");
  await first(".motion-preference-note").waitFor();
  await menu.click();
  assert.equal(await first(".sidebar").evaluate(node => node.getAnimations().length), 0);
  assert.deepEqual(errors, []);
  await page.close();
  console.log("Rail reflow & reversal, glass surfaces, palettes, fallbacks and motion preferences OK");
}

async function checkStartupLanguage(browser) {
  for (const [browserLanguage, native, freshLanguage, en] of [
    ["hi-IN", "", true, true],
    ["zh-TW", "", true, false],
    ["zh-CN", "en", true, true],
    ["en-US", "en", false, false],
  ]) {
    const { page, visit, save, errors } = await preview(browser, {
      width: 960, height: 680, engine: "stopped", density: "compact", en, browserLanguage, freshLanguage,
    });
    await visit("home" + (native ? "&lang=" + native : ""), ".quick-start-trigger");
    assert.equal(await page.locator("html").getAttribute("lang"), en ? "en" : "zh-CN");
    assert.equal(await page.locator('link[rel="preload"][href="/noto-sans-sc-ui.woff2"]').count(), en ? 0 : 1);
    await page.getByRole("button", { name: en ? "Quick start" : "快速开始" }).click();
    const guide = page.locator(".quick-start");
    await guide.waitFor();
    assert.equal(await guide.locator("li").count(), 3);
    assert.equal(await guide.locator("ol").evaluate(el => getComputedStyle(el).listStyleType), "decimal");
    assert.equal(await guide.locator("a").getAttribute("href"),
      "https://hypomux.com/" + (en ? "en/" : "") + "docs/getting-started");
    assert.ok(await guide.evaluate(el => el.scrollWidth <= el.clientWidth + 1));
    await save(en ? "quick-start-en" : "quick-start-zh");
    await page.keyboard.press("Escape");
    await guide.waitFor({ state: "hidden" });
    assert.deepEqual(errors, []);
    await page.close();
  }
  console.log("First launch, saved language and quick start OK");
}

async function checkOverview(browser) {
  for (const [width, height, en] of [[1120, 800, false], [960, 680, true]]) {
    const { page, first, visit, save, errors } = await preview(browser, {
      width, height, en, engine: "running", density: "standard",
    });
    await visit("home&preset=hypomux", ".traffic-curves .throughput-line");
    await page.mouse.move(3, 3);
    const positions = () => page.locator(".power-control, .links-panel").evaluateAll(nodes =>
      nodes.map(node => Math.round(node.getBoundingClientRect().top)));
    const live = await positions();
    assert.equal(live.length, 2);
    await first('.nav-live-dot[data-state="running"]').waitFor();
    await save("overview");
    await first(".power-control").click();
    await first('.control-deck[data-phase="stopped"] .route-preview').waitFor();
    await first(".nav-live-dot").waitFor({ state: "detached" });
    await first(".monitor-view[inert]").waitFor({ state: "detached" });
    await page.mouse.move(3, 3);
    assert.deepEqual(await positions(), live, width + "px: stopping moved the power button or link list");
    await save("idle");
    await first(".power-control").click();
    await first('.control-deck[data-phase="running"] .plot').waitFor();
    await first('.nav-live-dot[data-state="running"]').waitFor();
    await first(".monitor-view[inert]").waitFor({ state: "detached" });
    assert.deepEqual(await positions(), live, width + "px: restarting moved the power button or link list");
    await visit("health&preset=hypomux", ".health-result-row");
    const addresses = page.locator(".health-adapter-info small");
    assert.equal(await addresses.count(), 3);
    const singleLine = await addresses.evaluateAll(nodes => nodes.every(node => {
      const text = document.createRange();
      text.selectNodeContents(node);
      const lines = new Set(Array.from(text.getClientRects(), rect => rect.top));
      return lines.size === 1 && node.scrollWidth <= node.clientWidth;
    }));
    assert.ok(singleLine, width + "px: the badge should leave each sample IPv4 address and interface number on one line");
    await save("diagnostics");
    assert.deepEqual(errors, []);
    await page.close();
  }
  console.log("Stable aggregation controls and link list in both desktop window sizes OK");
}

async function checkNight(browser) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 1248, height: 830, en: false, engine: "running", density: "standard", adapters: 2,
  });
  for (const [theme, name] of [["graphite", "black"], ["purple", "live"]]) {
    await visit("home&tun=1&mode=dark&preset=" + theme, ".traffic-curves .throughput-line");
    assert.equal(await first(".app-shell").evaluate(node => getComputedStyle(node).backgroundColor), await paletteColor(page, "--window"));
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
  await visit("gateway&mode=dark&preset=graphite", ".gw-welcome");
  assert.ok(await first(".gw-welcome").evaluate(el => {
    const icon = getComputedStyle(el.querySelector(".gw-flow > div:nth-child(3) span"));
    const action = getComputedStyle(el.querySelector(".gw-buttons .button--primary"));
    return icon.backgroundColor === action.backgroundColor && icon.color === action.color;
  }), "gateway diagram must use the theme's contrasting primary color pair");
  await save("gateway-graphite");
  assert.deepEqual(errors, []);
  await page.close();
  console.log("Graphite and wisteria dark workspaces, dual curves and keyboard history OK");
}

async function checkGatewaySetup(browser) {
  for (const [width, height, en] of [[1120,800,false],[640,480,true]]) {
    const { page, first, visit, save, errors } = await preview(browser, { width, height, en, engine: "stopped", density: "standard" });
    const press = (zh, english) => page.getByRole("button", { name: en ? english : zh, exact: true }).click();
    const check = async name => {
      assert.ok(await first(".gateway-page").evaluate(el => el.scrollWidth <= el.clientWidth + 1), name+" overflow");
      await save(name);
    };
    await visit("gateway", ".gw-welcome");
    await check("gateway-welcome");
    await press("部署服务端","Set up server");
    const { version } = require("../package.json");
    const downloads = page.locator(".gw-downloads a");
    assert.equal(await downloads.count(), 6);
    for (const href of await downloads.evaluateAll(links => links.map(link => link.href))) {
      assert.ok(href.includes(`/releases/download/v${version}/`), href);
    }
    const fields = page.locator(".gw-setup .mp-fields input");
    await fields.nth(0).fill("8.8.8.8:7443");
    if (version !== "3.0.0-beta.6") assert.ok((await first(".gw-command").innerText()).includes(`-client-version ${version}`));
    assert.match(await first(".gw-command").innerText(), /setup -endpoint 8.8.8.8:7443/);
    assert.match(await first(".gw-command").innerText(), /-target dual/);
    await check("gateway-deploy");
    await press("导入连接资料","Import profile");
    await first(".gw-setup textarea").fill(JSON.stringify({ version: 3, endpoint: "8.8.8.8:7443", target: "dual",
      certificate: "-----BEGIN CERTIFICATE-----\npreview\n-----END CERTIFICATE-----" }));
    await press("生成设备公证书","Prepare device certificate");
    await first(".gw-command").waitFor();
    await page.getByLabel(en ? "Server name" : "服务器名称", { exact: true }).fill(en ? "Singapore" : "新加坡");
    await first(".gw-nic .hm-choice").getByText(en ? "Auto" : "自动选择", { exact: true }).first().waitFor();
    await check("gateway-approve");
    await press("验证连接","Verify connection");
    await first(".gw-nic .gw-result strong").waitFor();
    await check("gateway-paths");
    await press("验证并保存","Verify and save");
    await first(".gw-routing").waitFor();
    await page.getByText(en ? "0 matching rules" : "已关联 0 条规则").waitFor();
    await check("gateway-saved");
    await press("配置分流规则","Configure routing");
    await first(".routing-add-row input:focus").waitFor();
    await page.locator(".routing-add-row").getByText(en ? "Cloud Gateway · Singapore" : "云端网关 · 新加坡", {exact:true}).first().waitFor();
    await first(".routing-add-row input").fill("steam.exe");
    await first(".routing-add-row input").press("Enter");
    await page.locator(".routing-rule-detail").getByText(/IPv4 \+ IPv6 · TCP \/ UDP/).first().waitFor();
    await page.locator(".routing-page").getByText(/^(已保存|Saved) \d/).first().waitFor();
    await save("gateway-rule");
    await press("返回云端网关", "Back to Cloud Gateway");
    await page.getByText(en ? "1 matching rule" : "已关联 1 条规则", { exact: true }).waitFor();
    await press("添加服务器", "Add server");
    await press("已有服务器，导入连接资料", "Import existing server");
    await first(".gw-setup textarea").fill(JSON.stringify({ version: 3, endpoint: "9.9.9.9:7443", target: "dual",
      certificate: "-----BEGIN CERTIFICATE-----\nsecond\n-----END CERTIFICATE-----" }));
    await press("生成设备公证书", "Prepare device certificate");
    const name = page.getByLabel(en ? "Server name" : "服务器名称", { exact: true });
    await name.fill(en ? "Tokyo" : "东京");
    await page.locator(".gw-nic-label").getByText("Wi-Fi", { exact: true }).click();
    await press("验证连接", "Verify connection");
    await press("验证并保存", "Verify and save");
    await first(".gw-server-bar").waitFor();
    assert.equal(await name.inputValue(), en ? "Tokyo" : "东京");
    await first(".gw-server-bar .select__trigger").click();
    await page.getByRole("option", { name: en ? /Singapore/ : /新加坡/ }).click();
    await page.getByText(en ? "1 matching rule" : "已关联 1 条规则", { exact: true }).waitFor();
    await first(".gw-server-bar .select__trigger").click();
    await page.getByRole("option", { name: en ? /Tokyo/ : /东京/ }).click();
    await page.getByText(en ? "0 matching rules" : "已关联 0 条规则", { exact: true }).waitFor();
    await name.fill(en ? "Tokyo 2" : "东京 2");
    await press("保存名称", "Save name");
    await first(".gw-server-bar .select__trigger").getByText(en ? "Tokyo 2" : "东京 2", { exact: true }).waitFor();
    await check("gateway-servers");
    const controls = page.locator(".gw-policy-options .select__trigger");
    await controls.nth(0).click();
    await page.getByRole("option", { name: en ? /Hot standby/ : /主备切换/ }).click();
    await controls.nth(1).click();
    await page.getByRole("option", { name: en ? /Smart selection/ : /智能选择/ }).click();
    assert.ok(await page.getByRole("button", { name: en ? "Verify and save" : "验证并保存" }).isDisabled());
    await first(".gw-candidates .gw-nic-label").click();
    await check("gateway-policy");
    await press("验证并保存", "Verify and save");
    await first(".gw-default").waitFor();
    assert.ok(await first(".gw-candidates input").isChecked());
    for (const label of [en ? "Set as global default" : "设为全局默认", en ? "Use local aggregation" : "改用本地聚合"]) {
      await page.locator(".gw-default").getByRole("button", { name: label }).click();
      await page.locator(".alert-dialog__dialog").getByRole("button", { name: label }).click();
      await page.locator(".alert-dialog__dialog").waitFor({ state: "hidden" });
      await page.getByText(en ? /Default saved/ : /已保存全局默认出口/).waitFor();
      await check("gateway-default");
    }
    await press("删除服务器", "Delete server");
    await page.locator(".alert-dialog__dialog").waitFor();
    await check("gateway-delete");
    await press("确认删除", "Confirm deletion");
    await page.getByText(en ? "1 matching rule" : "已关联 1 条规则", { exact: true }).waitFor();
    assert.deepEqual(errors, []);
    await page.close();
  }
  for (const [width, height, en] of [[1120,800,false],[640,480,true]]) {
    const { page, first, visit, save, errors } = await preview(browser, { width, height, en, engine: "running", density: "standard" });
    await visit("gateway&tun=1&gateway=live", ".gw-live-row[data-state=active]");
    await first(".gw-live-row[data-state=degraded]").waitFor();
    assert.equal(await page.locator(".gw-live-row").count(), 2);
    await page.waitForFunction(() => document.querySelector(".gw-trend [data-metric=down_bps]")?.getAttribute("d")?.split("L").length >= 5);
    assert.ok(await first(".gw-live").evaluate(el => [el, ...el.querySelectorAll(".gw-live-row, dd")].every(e => e.scrollWidth <= e.clientWidth + 1)), "live monitor overflow");
    await save("gateway-live");
    if (width === 1120 && process.env.HYPOMUX_QA_LIVE_HISTORY === "1") {
      await page.waitForFunction(() => document.querySelector(".gw-trend [data-metric=down_bps]")?.getAttribute("d")?.split("L").length >= 24,
        undefined, { timeout: 45000 });
      await save("gateway-live-history");
    }
    await page.getByRole("radio", { name: en ? "Latency" : "延迟", exact: true }).click();
    await first(".gw-trend [data-metric=rtt_ms]").waitFor({ state: "attached" });
    await page.getByRole("button", { name: en ? "Pause updates" : "暂停刷新" }).click();
    await page.getByText(en ? "Updates paused" : "已暂停刷新", { exact: true }).waitFor();
    await save("gateway-latency");
    await page.getByRole("button", { name: en ? "Resume updates" : "继续刷新" }).click();
    await first(".gw-server-bar .select__trigger").click();
    const tokyo = page.getByRole("option", { name: en ? /Tokyo/ : /东京/ });
    await tokyo.waitFor();
    await save("gateway-picker");
    await tokyo.click();
    await page.getByText(en ? /inactive in the current TUN/ : /当前 TUN 未启用此网关/).waitFor();
    assert.equal(await page.locator(".gw-live-row").count(), 0);
    await visit("gateway&tun=1&gateway=live&pool=1", ".gw-live-row[data-state=idle]");
    assert.equal(await page.locator(".gw-live-row").count(), 4);
    await first(".gw-live-row[data-state=idle]").getByText(en ? "Frankfurt" : "法兰克福").waitFor();
    await save("gateway-pool");
    assert.deepEqual(errors, []);
    await page.close();
  }
  console.log("Cloud Gateway dual-stack pairing, routing and live traffic/latency charts OK");
}

let browser;
try {
  if (output) await mkdir(output, { recursive: true });
  await server?.listen();
  browser = await chromium.launch({
    channel: "msedge", headless: true, chromiumSandbox: true,
    ignoreDefaultArgs: ["--hide-scrollbars"],
  });
  if (matrixOnly) await checkWorkspaceMatrix(browser, preview);
  else if (offline && !appearanceOnly && !process.argv.includes("--motion")) {
    await checkStartupLanguage(browser);
    await checkGatewaySetup(browser);
  }
  if (!matrixOnly && !process.argv.includes("--gateway")) {
    if (!appearanceOnly && !process.argv.includes("--motion")) {
      await checkKeyboardNavigation(browser, preview);
      await checkNotifications(browser, preview);
      await checkUpdateFocus(browser, preview);
    }
    if (offline && !appearanceOnly && !process.argv.includes("--motion")) {
      await checkOverview(browser);
      await checkManualRuleScrolling(browser);
      await checkProxyServers(browser);
      await checkRoutingAlignment(browser);
    }
    if (offline && !appearanceOnly) await checkMotion(browser, preview);
    if (!process.argv.includes("--motion")) {
      await checkWorkspaceLayout(browser, preview);
      await smallWindow(browser);
      await checkWindow(browser);
      await checkNight(browser);
      if (!appearanceOnly) {
        await exercise(browser, { width: 1120, height: 800, en: false, engine: "stopped", density: "standard" });
        await exercise(browser, { width: 960, height: 680, en: true, engine: "running", density: "compact" });
      }
    }
  }
} finally {
  await browser?.close();
  await server?.close();
}

import assert from "node:assert/strict";

// A repeatable visual sweep across the sidebar breakpoint, minimum window,
// translated labels, different densities and empty, busy or long lists.
const profiles = [
  // width, height, locale, scale, density, mode, style, adapters, engine
  [640, 480, "en", 1, "comfortable", "light", "default", 3, "running"],
  [640, 480, "zh", 1, "compact", "dark", "glass", 0, "failed"],
  [800, 600, "zh", 1.5, "standard", "light", "mica", 32, "reconnecting"],
  [939, 679, "zh", 1.25, "standard", "dark", "default", 1, "running"],
  [940, 575, "en", 1.5, "standard", "light", "acrylic", 2, "waiting_network"],
  [960, 680, "en", 1.25, "compact", "dark", "glass", 10, "running"],
  [1120, 800, "zh", 1, "standard", "light", "default", 3, "running"],
  [1440, 900, "en", 1, "comfortable", "dark", "default", 5, "stopped"],
];
const views = [
  ["home"], ["connections"], ["gateway&gateway=live&pool=1"], ["gateway&multipath=1"],
  ["policy", 3], ["routing&multipath=changed&extraRules=25", 3], ["tools"],
  ["health&diagnostic=mixed", 4], ["settings", 5], ["blocked-domains"], ["about&update=available"],
];

function measure() {
  const root = document.querySelector(".page-transition-layer:not([hidden])");
  const failures = [];
  const title = root.querySelector("h1");
  if (!title?.innerText.trim() || title.getBoundingClientRect().right > innerWidth + 1) failures.push("heading");
  // Lists and tables may scroll. The workspace, toolbar and captions enclosing
  // those scrollports must fit, including at fractional device scale factors.
  for (const el of root.querySelectorAll([
    "main", ".page-heading", ".settings-tabs .tabs__list-container", ".background-choice",
    ".background-heading h3", ".theme-options", ".routing-workspace", ".routing-type-bar",
  ].join(","))) {
    if (!el.clientWidth) continue;
    if (el.scrollWidth > el.clientWidth + 1 || (el.matches(".routing-workspace") && el.scrollHeight > el.clientHeight + 1)) {
      failures.push([el.className || el.tagName, el.scrollWidth - el.clientWidth, el.scrollHeight - el.clientHeight]);
    }
  }
  return failures;
}

export async function checkWorkspaceMatrix(browser, preview) {
  let checked = 0;
  for (const [width, height, locale, deviceScaleFactor, density, mode, interfaceStyle, adapters, engine] of profiles) {
    const { page, first, visit, save, errors } = await preview(browser, {
      width, height, en: locale === "en", deviceScaleFactor, density, adapters, engine,
      appearance: { mode, interfaceStyle, motion: "off", accentPreset: "hypomux", fieldOutline: false,
        ...(interfaceStyle === "glass" ? { backgroundSource: "builtin", builtinBackground: "dawn" } : {}) },
    });
    const capture = async name => {
      for (const expanded of width < 940 ? [false, true] : [true]) {
        const id = [locale, mode, name, expanded ? "expanded" : "compact"].join("-");
        await first(`.sidebar[data-collapsed="${!expanded}"]`).waitFor();
        await page.evaluate(async () => {
          await document.fonts.ready;
          await new Promise(resolve => requestAnimationFrame(() => requestAnimationFrame(resolve)));
        });
        await save(id);
        assert.deepEqual(await page.evaluate(measure), [], width + " " + id);
        assert.deepEqual(errors, [], width + " " + id);
        checked++;
        if (width < 940) await first(".sidebar-toggle").click();
      }
    };
    try {
      for (const [route, tabCount] of views) {
        const name = route.includes("gateway=live") ? "gateway-live" : route.split("&")[0];
        await visit(route + "&tun=1&cause=ipv6&cleanup=pending", ".page-transition-layer:not([hidden]) h1");
        await capture(name);
        if (tabCount) {
          const tabs = page.locator(".page-tabs [role=tab], .policy-tabs [role=tab]");
          assert.equal(await tabs.count(), tabCount, name);
          for (let index = 1; index < tabCount; index++) {
            const tab = tabs.nth(index);
            await tab.click();
            await capture(name + "-" + await tab.getAttribute("data-key"));
          }
        }
        if (name === "tools") {
          for (const tool of ["steam", "hotspot"]) {
            await first(`[data-tool="${tool}"] .toolbox-tile-open`).click();
            await first(".tool-detail").waitFor();
            await capture("tools-" + tool);
            await page.getByRole("button", { name: locale === "en" ? "Back to toolbox" : "返回工具箱" }).click();
          }
        }
      }
    } finally {
      await page.close();
    }
    console.log(`${width}x${height} ${locale} ${mode} ${engine} OK`);
  }
  console.log(checked + " desktop layouts OK");
}

import assert from "node:assert/strict";

export async function checkKeyboardNavigation(browser, preview) {
  const { page, first, visit, errors } = await preview(browser, {
    width: 960, height: 680, engine: "running", storageDisabled: true,
  });
  try {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await visit("home&tun=1", ".traffic-card");
    await page.keyboard.press("Tab");
    await first(".skip-to-content:focus").waitFor();
    await page.keyboard.press("Enter");
    await first("#page-content:focus").waitFor();
    const destinations = [
      ["8", "gateway"], ["2", "connections"], ["7", "policy"], ["3", "routing"],
      ["4", "tools"], ["5", "health"], ["6", "about"], ["1", "home"], [",", "settings"],
    ];
    for (const [key, id] of destinations) {
      await page.keyboard.press("Control+" + key);
      await first(`.app-shell[data-page="${id}"] .page-transition-layer:not([hidden]) h1`).waitFor();
      assert.equal(await page.getByRole("main").count(), 1, id + " exposed an inactive workspace");
      assert.equal(await page.locator('.nav-destination[aria-current="page"]').count(), 1);
      assert.equal(await page.getByRole("button", { name: "", exact: true }).count(), 0, id + " has an unnamed button");
    }
    await first(".settings-dropdown .select__trigger").click();
    await page.getByRole("option", { name: "English", exact: true }).click();
    await first('html[lang="en"] .settings-page').waitFor();
    await first(".toast-region--top").getByText("Language switched", { exact: true }).waitFor();
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
  console.log("Storage-disabled launch, navigation shortcuts and language switch OK");
}

export async function checkNotifications(browser, preview) {
  const { page, first, visit, errors, save } = await preview(browser, {
    width: 1120, height: 800, en: false, engine: "running", adapters: 2, density: "standard",
    appearance: { motion: "off", accentPreset: "hypomux" },
  });
  const front = first('.app-toast[data-frontmost=true]:not([data-exiting])');
  try {
    await visit("home&notification=toast&recovery=waiting", ".link-recoveries .alert--warning");
    await front.waitFor();
    await first(".toast-region--top").waitFor({ state: "attached" });
    assert.equal(await page.locator(".app-toast").count(), 3);
    await front.hover();
    await first(".app-toast[data-expanded=true]").waitFor();
    await save("toast-expanded");
    await page.mouse.move(5, 5);
    await page.keyboard.press("Control+6");
    await first(".about-page").waitFor();

    await visit("home&notification=repeat", ".app-toast.toast--danger");
    assert.equal(await page.locator(".app-toast").count(), 1);
    assert.match(await front.innerText(), /×2/);
    await front.getByRole("button", { name: "详情" }).click();
    const details = first(".notification-details");
    await details.waitFor();
    assert.equal(await front.isVisible(), false, "a toast covered the details dialog");
    assert.match(await details.innerText(), /HM-E1001[\s\S]*msftconnecttest/);
    await details.getByRole("button", { name: "关闭" }).click();
    await front.getByRole("button", { name: "重试" }).click();
    await first(".app-toast.toast--success").waitFor();
    await page.mouse.move(5, 5);
    await front.waitFor({ state: "detached" });

    await visit("settings&settingsCategory=appearance", ".notification-position");
    const select = first(".notification-position .select__trigger");
    for (const [label, key] of [
      ["左上角", "top start"], ["右上角", "top end"], ["左下角", "bottom start"],
      ["底部居中", "bottom"], ["顶部居中", "top"], ["右下角", "bottom end"],
    ]) {
      await select.click();
      await page.getByRole("option", { name: label, exact: true }).click();
      await page.locator(`.app-toast[data-placement="${key}"]`).first().waitFor();
      const box = await front.boundingBox();
      const center = box.x + box.width / 2;
      assert.ok(key.endsWith("start") ? center < 360 : key.endsWith("end") ? center > 760 : Math.abs(center - 560) < 2, label);
      assert.ok(key.startsWith("top") ? box.y < 64 : box.y + box.height > 750, label);
      await front.hover();
      await front.getByRole("button", { name: "关闭通知" }).click();
      await front.waitFor({ state: "detached" });
    }
    await page.waitForFunction(() => JSON.parse(localStorage.getItem("hypomux.appearance.v1")).notificationPlacement === "bottom end");
    await visit("home&notification=toast", ".toast-region--bottom-end .app-toast");
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
  console.log("Native toast stack, shortcuts, retry, inline alerts and six saved placements OK");
}

// Check the usable area after the sidebar and text have reflowed. The outer
// window can fit perfectly while an inner panel clips its own scrollport.
export async function checkWorkspaceLayout(browser, preview) {
  const { page, first, visit, save, errors } = await preview(browser, {
    width: 640, height: 480, en: true, engine: "running", density: "comfortable",
  });
  try {
    await page.emulateMedia({ reducedMotion: "reduce" });
    await visit("routing&tun=1&multipath=changed&extraRules=38", ".routing-row");
    const table = first(".routing-grid .table__scroll-container");
    for (const expanded of [false, true]) {
      if (expanded) await first(".sidebar-toggle").click();
      await first(`.sidebar[data-collapsed="${!expanded}"]`).waitFor();
      const metrics = await table.evaluate(el => {
        el.scrollIntoView({ block: "center" });
        el.scrollTop = el.scrollHeight;
        const last = el.querySelector(".routing-row:last-child").getBoundingClientRect();
        const head = el.querySelector("thead").getBoundingClientRect();
        const panel = el.closest(".routing-workspace").getBoundingClientRect();
        return {
          clipped: el.getBoundingClientRect().bottom - panel.bottom,
          hidden: last.bottom - Math.min(innerHeight, panel.bottom),
          overlap: head.bottom - last.top,
        };
      });
      assert.ok(Object.values(metrics).every(n => n <= 1), "Last rule is clipped: " + JSON.stringify(metrics));
      await save("routing-last-" + (expanded ? "expanded" : "compact"));
    }

    await visit("settings&settingsCategory=appearance", ".background-choices");
    await first(".sidebar-toggle").click();
    await first('.sidebar[data-collapsed="false"]').waitFor();
    const tabs = first(".settings-tabs .tabs__list-container");
    const backgrounds = first(".background-choices");
    for (const width of [640, 800, 940, 1120]) {
      await page.setViewportSize({ width, height: width === 640 ? 480 : 680 });
      await page.evaluate(() => document.fonts.ready);
      assert.ok(await tabs.evaluate(el => el.scrollWidth <= el.clientWidth + 1),
        width + "px: a settings tab is obscured");
      assert.ok(await backgrounds.evaluate(el => [...el.querySelectorAll(".background-choice")]
        .every(button => button.scrollWidth <= button.clientWidth + 1)),
        width + "px: a background label overflows");
    }
    await first('.style-art[data-style="glass"]').click();
    await first(".background-heading .slider").waitFor();
    await page.setViewportSize({ width: 940, height: 575 });
    assert.ok(await first(".background-heading h3").evaluate(el => el.scrollWidth <= el.clientWidth + 1),
      "Background heading overlaps its sliders");
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
  console.log("Narrow routing table, settings tabs and background controls OK");
}

export async function checkUpdateFocus(browser, preview) {
  const { page, first, visit, errors } = await preview(browser, {
    width: 640, height: 480, en: true, engine: "stopped", density: "standard",
  });
  try {
    await visit("about&update=download-error", ".about-update");
    await first(".about-update").click();
    const dialog = first(".update-dialog");
    await dialog.locator(".button--primary").click();
    await first(".update-transfer").waitFor();
    await page.keyboard.press("Escape");
    await dialog.getByRole("alert").waitFor();
    assert.ok(await dialog.evaluate(el => el.contains(document.activeElement)),
      "Update failure lost keyboard focus");
    await page.keyboard.press("Escape");
    await dialog.waitFor({ state: "detached" });
    assert.deepEqual(errors, []);
  } finally {
    await page.close();
  }
  console.log("Interrupted update keeps focus and allows keyboard dismissal OK");
}

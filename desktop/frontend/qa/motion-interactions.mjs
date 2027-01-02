import assert from "node:assert/strict";

// Sample painted frames in the isolated desktop fixture. Avoid assumptions
// about the monitor's refresh rate or the speed of a particular CI runner.
export async function checkMotion(browser, preview) {
  const ready = Promise.withResolvers();
  const { page, visit, first, errors } = await preview(browser, {
    width: 1120, height: 800, en: false, engine: "stopped", density: "standard",
    beforeAsset: path => /\/PolicyPage-[\w-]+\.js$/.test(path) ? ready.promise : undefined,
  });
  try {
    await visit("home", ".traffic-card");
    // Hold a real lazy chunk until the user has changed their mind.
    try {
      await page.keyboard.press("Control+7");
      await first("#page-content[inert]").waitFor();
      assert.equal(await first(".traffic-card").isVisible(), true);
      assert.equal(await page.locator("#page-content > .page-loading").count(), 0);
      await page.keyboard.press("Control+1");
      await first("#page-content:not([inert])").waitFor();
    } finally {
      ready.resolve();
    }
    await page.keyboard.press("Control+7");
    await first(".policy-link").waitFor();
    await page.waitForFunction(() => !document.querySelector("#page-content > :not([hidden])").getAnimations().length);
    const toggle = first(".policy-preferences .switch");
    await toggle.scrollIntoViewIfNeeded();
    const switchFrames = await toggle.evaluate(async node => {
      const track = node.querySelector(".switch__control");
      const thumb = node.querySelector(".switch__thumb");
      const input = node.querySelector("input");
      const box = () => track.getBoundingClientRect();
      const base = box();
      const offset = () => thumb.getBoundingClientRect().left - box().left;
      const start = offset();
      const samples = [];
      const pressed = input.checked;
      let moved = false;
      let reversed = false;
      input.focus({ preventScroll: true });
      input.click();
      const begin = performance.now();
      do {
        await new Promise(requestAnimationFrame);
        const delta = offset() - start;
        samples.push(Math.round(delta * 100) / 100);
        moved ||= box().width !== base.width || box().x !== base.x || box().y !== base.y;
        if (!reversed && Math.abs(delta) > 3) {
          reversed = true;
          input.click();
        }
      } while (performance.now() - begin < 600);
      return { samples, moved, reversed, restored: pressed === input.checked, focus: document.activeElement === input };
    });
    assert.ok(switchFrames.reversed && switchFrames.restored && switchFrames.focus, JSON.stringify(switchFrames));
    assert.equal(switchFrames.moved, false, "switch shifted its hit area");
    assert.ok(new Set(switchFrames.samples).size >= 3, "no intermediate thumb positions");
    assert.ok(Math.abs(switchFrames.samples.at(-1)) < .1, "interrupted switch did not return to its starting edge");

    const sampleTab = async (root, target) => first(root).evaluate(async (tabs, target) => {
      const tab = tabs.querySelectorAll('[role="tab"]')[target];
      tab.focus({ preventScroll: true });
      tab.click();
      const frames = [];
      let overflow = false;
      const begin = performance.now();
      do {
        await new Promise(requestAnimationFrame);
        const content = tabs.querySelector(".policy-content, .preference-content");
        if (!content) continue;
        const parent = content.parentElement;
        overflow ||= parent.scrollWidth > parent.clientWidth + 1;
        const style = getComputedStyle(content);
        const matrix = new DOMMatrixReadOnly(style.transform === "none" ? undefined : style.transform);
        frames.push([Number(matrix.m41.toFixed(2)), Number(style.opacity), matrix.m42, matrix.a, matrix.d]);
      } while (performance.now() - begin < 440);
      return { frames, overflow, selected: tab.ariaSelected, focus: document.activeElement === tab };
    }, target);
    const check = async (root, target, direction) => {
      const { frames, overflow, selected, focus } = await sampleTab(root, target);
      assert.equal(selected, "true");
      assert.ok(focus, "tab lost focus");
      assert.equal(overflow, false, "tab transition added a horizontal scrollbar");
      assert.deepEqual(frames.at(-1), [0, 1, 0, 1, 1]);
      assert.ok(frames.every(([, , y, sx, sy]) => y === 0 && sx === 1 && sy === 1), "tab text shifted vertically or scaled");
      if (direction) {
        assert.ok(frames.some(([x]) => x * direction > .1), JSON.stringify(frames));
        assert.ok(frames.every(([x]) => x * direction >= -.1), "tab content overshot its resting position");
      } else {
        assert.ok(frames.every(([x]) => x === 0), "spatial movement with reduced motion");
      }
    };
    await check(".policy-tabs", 1, 1);
    await check(".policy-tabs", 0, -1);
    await visit("settings&settingsCategory=general", ".preference-content");
    await check(".settings-tabs", 2, 1);
    await check(".settings-tabs", 0, -1);

    await visit("routing", ".routing-row");
    for (const from of ["手动规则", "代理服务器"]) {
      await page.getByRole("tab", { name: from }).click();
      const positions = await first(".routing-page").evaluate(async root => {
        const heading = root.querySelector(".page-heading");
        const tab = heading.querySelectorAll('[role="tab"]')[2];
        const bottom = heading.getBoundingClientRect().bottom;
        tab.focus({ preventScroll: true });
        tab.click();
        const frames = [];
        const start = performance.now();
        do {
          await new Promise(requestAnimationFrame);
          const editor = root.querySelector(".ruleset-add-section");
          if (editor) frames.push([heading.getBoundingClientRect().bottom - bottom, editor.getBoundingClientRect().top]);
        } while (performance.now() - start < 440);
        return frames;
      });
      assert.ok(positions.length > 1, "no frames of the subscriptions panel");
      assert.ok(positions.every(([shift, y]) => shift === 0 && y === positions.at(-1)[1]),
        `switching from ${from} moved the subscriptions form: ${JSON.stringify(positions)}`);
    }

    // Use a retained page to measure actual frames without including the cost
    // of loading chunks. The panels should not flash at rest before the stagger.
    await visit("gateway&multipath=1", ".gw-setup");
    await first(".gateway-page .page-heading .button--secondary").click();
    await first(".gateway-list").waitFor();
    // Returning to a cached page restarts CSS animations on previously hidden
    // children. Measure the text itself, including shifts inherited from cards.
    const textFrames = await page.evaluate(async () => {
      document.querySelector('[aria-keyshortcuts="Control+1"]').click();
      const frames = [];
      const start = performance.now();
      do {
        await new Promise(requestAnimationFrame);
        const home = document.querySelector('.app-shell[data-page="home"] .home-page');
        if (!home) continue;
        frames.push(["h1", ".session-idle h2", ".device-title strong", ".power-label"].flatMap(selector => {
          const range = document.createRange();
          range.selectNodeContents(home.querySelector(selector));
          const { y, height } = range.getBoundingClientRect();
          return [y, height];
        }));
      } while (performance.now() - start < 520);
      return frames;
    });
    assert.ok(textFrames.length > 1, "no frames of the returning home page");
    for (const frame of textFrames) assert.deepEqual(frame, textFrames.at(-1), "home text moved or resized during navigation");
    const enterGateway = () => page.evaluate(async () => {
      document.querySelector('[aria-keyshortcuts="Control+8"]').click();
      // Let the navigation commit queue its rail update before our first
      // animation-frame callback. Both still run before the first paint.
      await Promise.resolve();
      const frames = [];
      let stagger;
      let effects;
      const top = ".gateway-overview .gw-live";
      const bottom = ".gateway-overview .gateway-test";
      const start = performance.now();
      do {
        await new Promise(requestAnimationFrame);
        const gateway = document.querySelector('.app-shell[data-page="gateway"]');
        if (!gateway) continue;
        const matrix = selector => {
          const transform = getComputedStyle(gateway.querySelector(selector)).transform;
          return new DOMMatrixReadOnly(transform === "none" ? undefined : transform);
        };
        const opacity = selector => Number(getComputedStyle(gateway.querySelector(selector)).opacity);
        frames.push({
          top: opacity(top),
          bottom: opacity(bottom),
          stationary: [".page-transition-layer:not([hidden])", top, bottom].every(selector => matrix(selector).isIdentity),
          rail: matrix(".nav-lens").m42,
          icon: matrix(".nav-destination[aria-current] svg").a,
        });
        // A busy compositor can skip the short interval between card starts.
        // Sample both opacity effects at the same point in that interval,
        // then restore their clocks before paint. Keep the live frames above.
        if (!stagger) {
          effects = [top, bottom].map(selector => gateway.querySelector(selector).getAnimations()
            .find(a => a.effect?.getKeyframes().some(key => key.opacity !== undefined)));
          if (effects.every(a => a?.currentTime != null)) {
            const times = effects.map(a => a.currentTime);
            const delays = effects.map(a => a.effect.getTiming().delay);
            const midpoint = (delays[0] + delays[1]) / 2;
            try {
              for (const a of effects) a.currentTime = midpoint;
              stagger = { delays, midpoint, gap: opacity(top) - opacity(bottom), sampled: false };
            } finally {
              effects.forEach((a, index) => { a.currentTime = times[index]; });
            }
          }
        }
        if (stagger && effects[0].currentTime >= stagger.midpoint && effects[0].currentTime <= stagger.delays[1]) {
          stagger.sampled = true;
        }
      } while (performance.now() - start < 620);
      return { frames, stagger };
    });
    const atRest = { top: 1, bottom: 1, stationary: true, rail: 0, icon: 1 };
    const { frames: entries, stagger } = await enterGateway();
    assert.ok(entries.every(frame => frame.stationary), "gateway content shifted or scaled");
    assert.ok(entries[0].top < 1 && entries[0].rail < 0, `first frame appeared at rest: ${JSON.stringify(entries[0])}`);
    assert.ok(stagger && stagger.delays[1] > stagger.delays[0] && stagger.gap > .01,
      `no stagger between gateway cards: ${JSON.stringify(stagger)}`);
    const observedGap = Math.max(...entries.map(frame => frame.top - frame.bottom));
    if (stagger.sampled) assert.ok(observedGap > .01, `no visible stagger between gateway cards: ${observedGap}`);
    assert.ok(entries.some(frame => frame.icon > 1.05), "selection icon did not respond");
    assert.deepEqual(entries.at(-1), atRest);
    await first(".gateway-page [role=tab]").press("ArrowRight");
    await first(".gateway-page .mp-fields").waitFor();
    await first(".gateway-page [role=tab][aria-selected=true]").press("ArrowLeft");
    await first(".gateway-list").waitFor();
    await page.emulateMedia({ reducedMotion: "reduce" });
    await page.keyboard.press("Control+1");
    await first(".traffic-card").waitFor();
    const reduced = await enterGateway();
    assert.equal(reduced.stagger, undefined, "gateway cards animated with reduced motion");
    for (const frame of reduced.frames) assert.deepEqual(frame, atRest);
    await page.keyboard.press("Control+,");
    await first(".preference-content").waitFor();
    await page.waitForFunction(() => getComputedStyle(document.querySelector(".switch__thumb")).transitionDuration === "0s");
    await check(".settings-tabs", 3, 0);
    await page.emulateMedia({ reducedMotion: "no-preference" });
    await page.waitForFunction(() => getComputedStyle(document.querySelector(".sidebar")).transitionDuration !== "0s");

    for (const key of ["7", "1", "4", "7"]) await page.keyboard.press("Control+" + key);
    await first('.app-shell[data-page="policy"] .policy-link').waitFor();
    await page.waitForFunction(() => {
      const destination = document.querySelector(".nav-destination[aria-current]");
      const marker = destination?.querySelector(".nav-lens");
      return !!marker && Math.abs(marker.getBoundingClientRect().y - destination.getBoundingClientRect().y) < .5;
    });
    assert.equal(await page.locator(".nav-lens").count(), 1);
    assert.equal(await page.locator("#page-content > :not([hidden])").count(), 1);
    assert.deepEqual(errors, []);
    console.log("Reversible switch, panel stagger, sidebar spring, tab focus, reduced motion and rapid navigation OK");
  } finally {
    await page.close();
  }
  await checkLinkNotices(browser, preview);
}

async function checkLinkNotices(browser, preview) {
  const { page, visit, errors } = await preview(browser, {
    width: 1120, height: 800, en: false, engine: "running", adapters: 2, density: "standard",
  });
  try {
    await visit("home", ".links-panel");
    const update = phases => page.evaluate(values => {
      const url = new URL(location.href);
      url.searchParams.delete("recovery");
      for (const value of values) url.searchParams.append("recovery", value);
      history.replaceState(null, "", url);
    }, phases);
    const links = page.locator(".links-panel");
    const top = () => links.evaluate(node => node.getBoundingClientRect().top);
    const transition = async (phases, entering) => {
      const before = await top();
      await update(phases);
      // Seek the actual effect. Measuring the panel below the notice also
      // catches a gap that appears at mount or disappears at unmount.
      const result = await page.waitForFunction(() => {
        const row = [...document.querySelectorAll(".home-scroll .notice-transition")].find(el => el.getAnimations().length);
        if (!row) return false;
        const effect = row.getAnimations()[0];
        const panel = document.querySelector(".links-panel");
        const samples = [0, .3, 1].map(fraction => {
          effect.currentTime = effect.effect.getTiming().duration * fraction;
          return { y: panel.getBoundingClientRect().top, opacity: Number(getComputedStyle(row).opacity) };
        });
        effect.finish();
        return { samples, inert: row.inert };
      });
      const { samples: [start, mid, end], inert } = await result.jsonValue();
      await page.waitForFunction(() => ![...document.querySelectorAll(".home-scroll .notice-transition")]
        .some(row => row.inert || row.getAnimations().length));
      const after = await top();
      assert.equal(inert, !entering);
      assert.ok(Math.abs(start.y - before) < .5 && Math.abs(end.y - after) < .5, "notice jumped at its boundary");
      assert.ok(entering ? before < mid.y && mid.y < after : before > mid.y && mid.y > after, "panel did not slide");
      assert.ok(mid.opacity > 0 && mid.opacity < 1, "notice did not fade");
    };
    const origin = await top();
    await transition(["waiting"], true);
    const single = await top();
    const notice = await page.locator(".link-recoveries .alert").elementHandle();
    await update(["recovering"]);
    await page.getByText("正在恢复，等待新连接验证").waitFor();
    assert.ok(await notice.evaluate(el => el.isConnected), "replaced the row when only the phase changed");
    assert.equal(await top(), single);
    await transition(["restored", "waiting"], true);
    await transition(["restored"], false);
    assert.equal(await top(), single);
    await transition([], false);
    assert.equal(await top(), origin);
    assert.deepEqual(errors, []);
    console.log("Link notices enter and leave smoothly, update in place and restore the list position OK");
  } finally {
    await page.close();
  }
}

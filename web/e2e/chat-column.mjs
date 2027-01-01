// PORT=18760 python3 -I scripts/mock/mock_hub.py
// cd web && PERSONA_HUB_URL=http://127.0.0.1:18760 npx vite --port 5173 --strictPort
// node web/e2e/chat-column.mjs http://127.0.0.1:5173 <screenshot directory>
import assert from "node:assert/strict";
import { join } from "node:path";
import { launchBrowser } from "./_browser.mjs";

const [address, output] = process.argv.slice(2);
const base = new URL(address);
assert.ok(["127.0.0.1", "localhost", "[::1]"].includes(base.hostname));
const health = await fetch(new URL("/api/v1/health", base), { signal: AbortSignal.timeout(5000) });
assert.equal((await health.json()).version, "mock");
const chat = new URL("/s/macbook/a1f3c2d4-0000-4000-8000-000000000006?token=mock", base);
const items = [
  '<persona-context kind="context" title="Review the conversation layout on wide and narrow screens with the details panel open" url="/todos/layout" todo_id="layout">\n\n</persona-context>\n\nHow wide is the conversation?',
  "The reading column starts at 720 pixels. Drag either edge to adjust it.",
  "How can I reset it?",
  "Double-click either edge to restore the original width. 直接恢复原宽。",
].map((text, i) => ({ id: `column-${i}#0`, seq: i + 1, ts: new Date(Date.now() - (4 - i) * 60000).toISOString(), role: i % 2 ? "assistant" : "user", kind: "text", text }));

async function check(page, width, theme) {
  await page.route(/\/sessions\/[^/]+\/[^/]+\/items(\?|$)/, (route) => route.fulfill({
    json: { items, has_more: false, more_after: false, history: "column", from_seq: 1, to_seq: items.length },
  }));
  await page.goto(chat.href);
  const content = page.locator("main [data-chat-content]");
  const reply = content.getByText(items.at(-1).text, { exact: true });
  await reply.waitFor();
  await page.evaluate(() => document.fonts.ready);
  const locale = (el) => getComputedStyle(el).getPropertyValue("-webkit-locale");
  assert.equal(await page.locator("html").getAttribute("lang"), "en");
  assert.equal(await content.getByText(items[1].text, { exact: true }).evaluate(locale), '"en"');
  assert.equal(await reply.evaluate(locale), '"zh-Hans"');
  assert.equal(await page.locator("html").evaluate((el) => el.classList.contains("dark")), theme === "dark");
  const gap = await content.locator('[data-task-ref="layout"]').evaluate((ref) => {
    const words = ref.closest("[data-hit-target]").querySelector("[data-bubble-text]");
    return words.getBoundingClientRect().right - ref.lastElementChild.getBoundingClientRect().right;
  });
  assert.ok(Math.abs(gap) < 1, `Long task title should use the full bubble line, gap ${gap}px`);
  const edges = page.locator("main [data-chat-edges] [role=separator]");
  const shot = () => page.screenshot({ path: join(output, `chat-column-${width}-${theme}.png`) });
  if (width === 390) {
    assert.equal(await edges.count(), 0);
    const field = page.locator("main [data-composer-input]");
    const ime = await page.context().newCDPSession(page);
    await field.fill("Plan 123 ");
    assert.equal(await field.evaluate(locale), '"en"');
    const han = "骨直令返";
    await ime.send("Input.imeSetComposition", { text: han, selectionStart: han.length, selectionEnd: han.length });
    assert.equal(await field.evaluate(locale), '"zh-Hans"');
    await page.keyboard.insertText(han);
    assert.equal(await field.inputValue(), "Plan 123 " + han);
    assert.equal(await field.evaluate((el) => el.selectionStart), ("Plan 123 " + han).length);
    await shot();
    await field.fill("");
    assert.equal(await field.evaluate(locale), '"en"');
    await ime.detach();
    console.log(`PASS ${theme} 390px no resize handles, mixed IME draft and caret`);
    return;
  }

  const rail = page.locator("main [data-nav-rail]");
  await rail.waitFor();
  const drawn = () => content.evaluate((el) => getComputedStyle(el).getPropertyValue("--chat-column-width"));
  const initial = await drawn();
  const box = await content.boundingBox();
  const waitForWidth = (width) => page.waitForFunction((w) => {
    const el = document.querySelector("main [data-chat-content]");
    return el.getBoundingClientRect().width === w && getComputedStyle(el).getPropertyValue("--chat-column-width") === `${w}px`;
  }, width);
  const { x, y } = await reply.evaluate((el) => {
    const range = document.createRange();
    range.selectNodeContents(el);
    const first = range.getClientRects()[0];
    return { x: first.left, y: first.top + first.height / 2 };
  });
  for (const gap of [0, 2, 4, 6]) {
    await page.evaluate(() => window.getSelection().removeAllRanges());
    await page.mouse.move(x - gap, y);
    await page.mouse.down();
    await page.mouse.move(x + 96, y, { steps: 6 });
    await page.mouse.up();
    const selected = await page.evaluate(() => window.getSelection().toString());
    const after = await drawn();
    assert.ok(selected.startsWith("Double") && after === initial, `-${gap}px selected ${JSON.stringify(selected)}, width ${initial} → ${after}`);
    console.log(`PASS ${theme} ${-gap}px selected ${selected.length} characters at ${after}`);
  }
  await page.evaluate(() => window.getSelection().removeAllRanges());

  for (const side of [-1, 1]) {
    const edge = side < 0 ? edges.first() : edges.last();
    const start = side < 0 ? x : box.x + box.width;
    const hit = await edge.boundingBox();
    const clearance = side < 0 ? start - hit.x - hit.width : hit.x - start;
    assert.ok(clearance >= 12);
    if (side > 0) {
      const nav = await rail.boundingBox();
      assert.ok(nav.width > 0 && (nav.x + nav.width <= hit.x || nav.x >= hit.x + hit.width));
    }
    await page.mouse.move(start + side * 18, y);
    await page.waitForFunction((el) => el.matches(":hover") && getComputedStyle(el, "::after").opacity === "1", await edge.elementHandle());
    const line = hit.x + await edge.evaluate((el) => parseFloat(getComputedStyle(el, "::after").left));
    assert.ok(Math.abs(line - start) >= 16 && Math.abs(line - start) <= 20);
    if (side < 0) await shot();
    await page.mouse.down();
    for (const step of [8, 16, 24]) {
      await page.mouse.move(start + side * (18 - step), y);
      assert.equal(await drawn(), `${box.width - 2 * step}px`);
    }
    await page.mouse.up();
    if (side < 0) {
      await page.reload();
      await reply.waitFor();
      await rail.waitFor();
      await waitForWidth(box.width - 48);
    }
    // The original boundary now sits 24px outside the narrower column.
    await page.mouse.dblclick(start, y);
    await waitForWidth(box.width);
    console.log(`PASS ${theme} ${side < 0 ? "left" : "right"} ${clearance}px clear, hover at 18px, drag and reset at 24px`);
  }

  await page.setViewportSize({ width: 1280, height: 900 });
  await page.locator("[data-sidebar-column] > [role=separator]").press("End");
  await edges.first().waitFor({ state: "detached" });
  assert.equal(await drawn(), initial);
  console.log(`PASS ${theme} tight desktop pane hides both grips and keeps ${initial}`);
}

const browser = await launchBrowser();
try {
  for (const width of [1440, 390]) for (const theme of ["light", "dark"]) {
    const page = await browser.newPage({ viewport: { width, height: width === 390 ? 844 : 900 }, locale: "en-US",
      colorScheme: theme, reducedMotion: "reduce", serviceWorkers: "block", isMobile: width === 390, hasTouch: width === 390 });
    try {
      await check(page, width, theme);
    } finally {
      await page.close();
    }
  }
} finally {
  await browser.close();
}

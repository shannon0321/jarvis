// Exercises lazy history and scroll anchoring with a large synthetic main conversation.
// Usage: CHROME_BIN=<chromium> node web/e2e/main-history.mjs <web origin> --hub <mock hub origin>
import assert from "node:assert/strict";
import { chromium } from "playwright-core";

const [webOrigin, hubFlag, hubOrigin, mode] = process.argv.slice(2);
const baseline = mode === "--baseline";
assert(webOrigin && hubFlag === "--hub" && hubOrigin, "Specify the web and mock hub origins");
const profile = await fetch(`${hubOrigin}/api/v1/assistant`, {
  headers: { Authorization: "Bearer mock" }, signal: AbortSignal.timeout(10_000),
}).then((response) => response.json());
const sid = profile.main;
const now = new Date().toISOString();
const history = Array.from({ length: 40 }, (_, i) => {
  const n = i + 1, start = i * 140 + 1;
  const privateInput = n > 1 && n < 40;
  const input = { id: `input-${n}#0`, seq: start, ts: now, role: "user", kind: "text",
    text: privateInput ? "Synthetic supervision input" : `Question ${n}`,
    ...(privateInput ? { injected: { kind: "system", state: "supervise", line: "Automatic task supervision" } } : {}) };
  const work = Array.from({ length: 138 }, (_, j) => ({
    id: `work-${n}-${j}#0`, seq: start + j + 1, ts: now, role: "assistant", kind: "thinking", text: "Synthetic work",
  }));
  const reply = { id: `reply-${n}#0`, seq: start + 139, ts: now, role: "assistant", kind: "text", text: `Answer ${n}` };
  return { input, work, reply };
});
const line = (n) => `[data-line="seg:input-${n}#0"] > :first-child`;
const browser = await chromium.launch({
  ...(process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel: "chrome" }),
  args: ["--no-sandbox", "--disable-dev-shm-usage"],
});
try {
  for (const [width, theme] of [[1440, "light"], [390, "dark"]]) {
    const context = await browser.newContext({ viewport: { width, height: 900 }, colorScheme: theme, reducedMotion: "reduce", serviceWorkers: "block" });
    await context.addInitScript((theme) => {
      localStorage.setItem("persona.token", "mock");
      localStorage.setItem("persona.language", "en");
      localStorage.setItem("persona.theme", theme);
      const observe = new MutationObserver(() => {
        if (document.querySelector('[data-line="seg:input-40#0"]') && performance.getEntriesByName("transcript:response").length) {
          performance.mark("transcript:tail");
          observe.disconnect();
        }
      });
      observe.observe(document, { childList: true, subtree: true });
    }, theme);
    const page = await context.newPage();
    const errors = [], pages = [];
    page.on("pageerror", (error) => errors.push(error.message));
    await page.routeWebSocket("**/*", (socket) => socket.onMessage((raw) => {
      if (JSON.parse(String(raw)).type === "client_hello") {
        socket.send(JSON.stringify({ type: "hello", server_version: "synthetic", features: [] }));
      }
    }));
    await page.route("**/api/**", async (route) => {
      const request = route.request();
      const url = new URL(request.url());
      let data;
      if (url.pathname === "/api/v1/assistant") data = profile;
      else if (url.pathname.endsWith(`/${sid}/items`) && !url.searchParams.has("user_inputs")) {
        const before = Number(url.searchParams.get("before_seq"));
        const turns = Number(url.searchParams.get("turns"));
        if (turns) {
          assert.equal(url.searchParams.get("visible_exchanges"), baseline ? null : "1");
          assert.equal(url.searchParams.get("fold_work"), "1");
          assert.equal(url.searchParams.get("lazy_images"), "1");
          const eligible = history.filter(({ input }) => !before || input.seq < before);
          const selected = baseline ? eligible : eligible.slice(-turns);
          const items = selected.flatMap(({ input, work, reply }) => [input, {
            id: `fold:${work[0].id}`, seq: work[0].seq, role: "assistant", kind: "fold",
            fold: { items: work.length, tools: 0, thoughts: work.length, through_seq: work.at(-1).seq },
          }, reply]);
          data = { items, has_more: eligible.length > selected.length, history: "synthetic", to_seq: (before || 5601) - 1 };
          pages.push({ before, exchanges: selected.length, items: items.length });
          if (!before) await page.evaluate(() => performance.mark("transcript:response"));
        } else data = { items: [] };
      } else if (url.pathname.endsWith(`/${sid}/feed`)) data = { items: [] };
      else if (request.method() !== "GET") data = {};
      if (data !== undefined) return route.fulfill({ json: data });
      const response = await route.fetch({ url: hubOrigin + url.pathname + url.search });
      return route.fulfill({ response });
    });

    const opened = performance.now();
    await page.goto(`${webOrigin}/persona/${sid}`, { waitUntil: "domcontentloaded" });
    await page.locator(line(40)).waitFor();
    await page.locator("[data-supervision-report]").first().waitFor();
    const openMs = Math.round(performance.now() - opened);
    const renderMs = await page.evaluate(() => Math.round(performance.measure("transcript:render", "transcript:response", "transcript:tail").duration));
    const scroller = page.locator("[data-chat-scroll]");
    if (baseline) {
      assert.deepEqual(pages, [{ before: 0, exchanges: 40, items: 120 }]);
      assert.deepEqual(errors, []);
      console.log(`BASELINE ${width}px ${theme}: 40 exchanges and 120 folded rows delivered, ${await scroller.locator("[data-line]").count()} mounted, ${openMs}ms navigation to rendered tail, ${renderMs}ms from mocked response to tail DOM`);
      await page.unrouteAll({ behavior: "wait" });
      await context.close();
      continue;
    }
    assert.deepEqual(pages, [{ before: 0, exchanges: 6, items: 18 }]);
    assert.equal(await scroller.locator("[data-line]").count(), 6);
    await scroller.evaluate((el) => { el.scrollTop = 0; });
    const before = await page.locator(line(35)).evaluate((el) => el.getBoundingClientRect().top);
    assert.equal(pages.length, 1, "Programmatic scroll must leave remote history unloaded");
    await scroller.hover();
    await page.mouse.wheel(0, -250);
    await page.locator(line(28)).waitFor({ state: "attached" });
    const drift = Math.abs(await page.locator(line(35)).evaluate((el) => el.getBoundingClientRect().top) - before);
    assert(drift <= 1, `Prepending shifted the visible row by ${drift}px`);
    assert.equal(pages.length, 2, "One upward gesture must request one page");
    assert.equal(pages[1].exchanges, 7);
    assert.equal(await scroller.locator("[data-line]").count(), 13);
    await page.locator("[data-jump-pill]").click();
    await page.locator(line(28)).waitFor({ state: "detached" });
    assert.equal(await scroller.locator("[data-line]").count(), 6);
    assert.deepEqual(errors, []);
    console.log(`PASS ${width}px ${theme}: 5,600 native items, 6 → 13 → 6 mounted exchanges, ${drift.toFixed(2)}px prepend drift, ${openMs}ms navigation to rendered tail, ${renderMs}ms from mocked response to tail DOM`);
    await page.unrouteAll({ behavior: "wait" });
    await context.close();
  }
} finally {
  await browser.close();
}

// Run against the mock hub with MOCK_ASSISTANT_WORKING=1 and the web app.
// The interrupt receipt arrives before the session push, as it can in production.
// node web/e2e/conversation-stop.mjs <web origin> <mock hub origin> <chromium executable>
import assert from "node:assert/strict";
import { launchBrowser } from "./_browser.mjs";

const [base, hub, executablePath] = process.argv.slice(2);
assert.ok(base && hub && executablePath, "usage: node web/e2e/conversation-stop.mjs <web URL> <mock Hub URL> <chromium>");
for (const url of [base, hub]) {
  assert.equal(new URL(url).hostname, "127.0.0.1", "Use the local mock stack");
}
const conversation = "b2e4d6f8-0000-4000-8000-000000000001";
const setState = async (state) => {
  const url = new URL("/mock/session_state", hub);
  url.search = new URLSearchParams({ mid: "server", sid: conversation, state });
  assert.equal((await fetch(url)).status, 200);
};
const browser = await launchBrowser({ executablePath });
try {
  for (const [theme, viewport, settled] of [
    ["light", { width: 1440, height: 900 }, true],
    ["dark", { width: 390, height: 844 }, true],
    ["light", { width: 1440, height: 900 }, false],
  ]) {
    await setState("working");
    const context = await browser.newContext({ viewport, colorScheme: theme, reducedMotion: "reduce" });
    const page = await context.newPage();
    await page.route("**/interrupt", async (route) => {
      await route.fulfill({ json: settled ? { ok: true, settled: true } : { ok: true } });
      if (!settled) await setState("idle");
    });
    await page.goto(new URL(`/persona/${conversation}?token=mock`, base).href);
    const stop = page.getByTestId("composer-stop");
    await stop.waitFor({ timeout: 15_000 });
    const elapsed = await stop.evaluate((button) => new Promise((resolve, reject) => {
      const start = performance.now();
      const timeout = setTimeout(() => {
        observer.disconnect();
        reject(new Error("Stop did not release the composer within 500 ms"));
      }, 500);
      const observer = new MutationObserver(() => {
        if (document.querySelector('[data-testid="composer-stop"]')) return;
        observer.disconnect();
        clearTimeout(timeout);
        resolve(performance.now() - start);
      });
      observer.observe(document.body, { childList: true, subtree: true, attributeFilter: ["data-testid"] });
      button.click();
    }));
    assert.ok(elapsed < 500);
    const input = page.locator("[data-composer-input]");
    await input.fill("Follow-up after interrupt");
    assert.ok(await page.getByTestId("composer-send").isEnabled());
    if (settled) await setState("idle");
    const sent = page.waitForResponse((response) => response.request().method() === "POST" && response.url().endsWith("/messages"));
    await page.getByTestId("composer-send").click();
    assert.equal((await sent).status(), 200);
    console.log(`${theme} ${viewport.width}px, ${settled ? "settled receipt" : "legacy receipt plus idle push"}: ${elapsed.toFixed(1)} ms, follow-up HTTP 200`);
    await context.close();
  }
} finally {
  await browser.close();
}

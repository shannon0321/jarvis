// Real approval card and task rail against the mock hub's room, with two unbroken 40-character identities.
// Run the hub with MOCK_ROOMS=1 MOCK_ROOM_TASKS=1 and point a Vite preview at it via PERSONA_HUB_URL.
// node web/e2e/recipient-layout.mjs http://127.0.0.1:5173 [screenshot directory]
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { launchBrowser } from "./_browser.mjs";

const [address, screenshots] = process.argv.slice(2);
const base = new URL(address);
assert.ok(["127.0.0.1", "localhost", "[::1]"].includes(base.hostname), "loopback only");
const health = await (await fetch(new URL("/api/v1/health", base), { signal: AbortSignal.timeout(5000) })).json();
assert.equal(health.version, "mock", "Refuse a real hub");
if (screenshots) await mkdir(screenshots, { recursive: true });

const room = "room_" + "1".repeat(24);
const names = ["Maximilian".repeat(4), "Wilhelmina".repeat(4)];
const title = "Send this to " + names[0] + "?";
const words = "The index is ready.\n\nBilling can ship after 22:15.";
assert.ok(names.every((name) => /^\S{40}$/.test(name)));

// Measure the rendered glyph boxes, including text whose element has already been shrunk by flex.
function textBounds(element, targets) {
  const walker = document.createTreeWalker(element, NodeFilter.SHOW_TEXT);
  return targets.map((target) => {
    const lines = [];
    walker.currentNode = element;
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      const start = node.data.indexOf(target);
      if (start < 0) continue;
      const range = document.createRange();
      range.setStart(node, start);
      range.setEnd(node, start + target.length);
      for (const rect of range.getClientRects()) lines.push({ left: rect.left, right: rect.right });
    }
    return lines;
  });
}

const browser = await launchBrowser();
const failures = [];
try {
  console.log(`Chromium ${browser.version()}`);
  for (const width of [390, 1440]) for (const theme of ["light", "dark"]) {
    const sample = `${width}-${theme}`;
    const phone = width === 390;
    const context = await browser.newContext({ viewport: { width, height: phone ? 844 : 900 }, isMobile: phone,
      hasTouch: phone, colorScheme: theme, reducedMotion: "reduce", serviceWorkers: "block", locale: "en-US" });
    try {
      // Keep the room's names stable when the fixture's transcript marks lines as seen.
      await context.route(`**/api/v1/rooms/${room}`, (route) => route.fulfill({ json: {} }));
      await context.route(/\/api\/v1\/rows(?:\?|$)/, async (route) => {
        const response = await route.fetch();
        const page = await response.json();
        const recipient = page.sets.find((set) => set.kind === "room").rows.find(({ id }) => id === room).row.people[1];
        [recipient.name, recipient.assistant] = names;
        await route.fulfill({ response, json: page });
      });
      await context.route(/\/api\/v1\/decisions(?:\?|$)/, async (route) => {
        const response = await route.fetch();
        const { decisions } = await response.json();
        const approval = decisions.find(({ id }) => id === "dec_room_words");
        approval.card.title = title;
        approval.card.category = "permission";
        approval.card.actions[0].on_pick = "release";
        approval.card.actions[1].on_pick = "dismiss";
        approval.card.summary = "Short preview.";
        approval.message.text = words;
        await route.fulfill({ response, json: { decisions: [approval] } });
      });
      const page = await context.newPage();
      page.setDefaultTimeout(10_000);
      const shot = async (view) => {
        if (screenshots) await page.screenshot({ path: join(screenshots, `${sample}-${view}.png`) });
      };
      await page.goto(new URL(`/chat/${room}?token=mock`, base).href);
      const card = page.locator('[data-decision="dec_room_words"]');
      const readers = card.locator("[data-outgoing-readers]");
      await readers.waitFor();
      await page.evaluate(() => document.fonts.ready);
      const namesBoxes = await readers.evaluate(textBounds, names);
      const readersBox = await readers.boundingBox();
      const fits = (box, lines) => lines.length > 0 &&
        lines.every(({ left, right }) => left >= box.x - 0.5 && right <= Math.min(width, box.x + box.width) + 0.5);
      const inside = (outer, inner) => fits(outer, [{ left: inner.x, right: inner.x + inner.width }]);
      assert.equal(await card.getByText(title, { exact: true }).isVisible(), true);
      const content = card.locator("[data-outgoing-words]");
      assert.deepEqual(await content.locator("p").allTextContents(), words.split("\n\n"));
      assert.equal(await card.getByText("Short preview.", { exact: true }).count(), 0);
      for (const action of ["send", "keep"]) {
        const option = card.getByTestId(`decision-action-${action}`);
        await option.click({ trial: true });
        assert.ok(inside({ x: 0, width }, await option.boundingBox()), `${sample}: clipped ${action}`);
      }
      const colors = await page.evaluate(() => {
        const style = getComputedStyle(document.documentElement);
        const color = document.createElement("canvas").getContext("2d");
        return ["--page", "--canvas", "--surface"].map((token) => {
          color.fillStyle = style.getPropertyValue(token).trim();
          return color.fillStyle;
        });
      });
      const ground = theme === "light" ? ["#faf9f5", "#f4f3ee", "#ffffff"] : ["#1f1e1d", "#1f1e1d", "#30302e"];
      assert.deepEqual(colors, ground);
      await shot("approval");

      await page.locator("[data-audience]").click();
      const rail = page.locator("[data-chat-tasks] [data-rail-scroll]");
      const disconnect = rail.getByTestId("chat-leave");
      await disconnect.waitFor();
      await rail.evaluate((scroller) => { scroller.scrollTop = scroller.scrollHeight; });
      const [railBox, actionBox] = await Promise.all([rail.boundingBox(), disconnect.boundingBox()]);
      const right = (box) => box.x + box.width;
      const glyphRight = (lines) => Math.max(...lines.map((line) => line.right));
      console.log(`${sample} card right ${right(readersBox).toFixed(1)}, name right edges ${namesBoxes.map(glyphRight).map((x) => x.toFixed(1)).join(", ")} (${namesBoxes.map((lines) => lines.length).join("/")} lines), rail right ${right(railBox).toFixed(1)}, disconnect right ${right(actionBox).toFixed(1)}, grounds ${colors.join("/")}`);
      if (!namesBoxes.every((lines) => fits(readersBox, lines))) failures.push(`${sample}: clipped approval identity`);
      if (!inside(railBox, actionBox)) failures.push(`${sample}: clipped disconnect action`);
      for (const name of names) {
        const label = rail.locator("[data-chat-readers]").getByText(name, { exact: true });
        const [lines] = await label.evaluate(textBounds, [name]);
        if (!fits(await label.boundingBox(), lines)) failures.push(`${sample}: clipped task-rail identity`);
      }
      const mute = rail.getByTestId("chat-mute");
      await mute.click({ trial: true });
      assert.ok(inside(railBox, await mute.boundingBox()), `${sample}: clipped mute action`);
      await shot("task-rail");

      if (inside(railBox, actionBox)) {
        await disconnect.press("Enter");
        const confirm = page.getByTestId("chat-leave-confirm");
        const dialog = page.getByRole("dialog").filter({ has: confirm });
        await dialog.waitFor();
        assert.ok((await dialog.getByRole("heading").textContent()).includes(names[0]));
        assert.ok((await dialog.locator("[data-dialog-body]").textContent()).includes(names[0]));
        await confirm.click({ trial: true });
        await shot("confirmation");
        await dialog.getByRole("button", { name: "Cancel", exact: true }).click();
        await dialog.waitFor({ state: "hidden" });
        // Cancellation must leave the room open. The mock removes its open actions on a leave.
        assert.equal(await disconnect.isVisible(), true);
      }
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
}
assert.deepEqual(failures, [], "All recipient identities and actions fit inside the visible layout");

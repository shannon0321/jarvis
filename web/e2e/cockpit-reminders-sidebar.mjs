// Independent Chrome probe against a local release build with synthetic API and socket responses.
// node web/e2e/cockpit-reminders-sidebar.mjs <loopback web origin> <Chrome executable> <screenshot directory>
import assert from "node:assert/strict";
import { mkdir } from "node:fs/promises";
import { join } from "node:path";
import { launchBrowser } from "./_browser.mjs";

const [url, executablePath, screenshots] = process.argv.slice(2);
const origin = new URL(url);
assert.equal(origin.hostname, "127.0.0.1");
await mkdir(screenshots, { recursive: true });
const browser = await launchBrowser({ executablePath });
const now = Date.now();
const at = new Date(now - 600_000).toISOString();
const soon = new Date(now + 90_000).toISOString();
const session = (sid, title, cwd, mid = "desk", status = "idle") => ({
  machine_id: mid, session_id: sid, title, cwd, status, state: status, updated_at: at, attached: true,
});
const machines = [
  { id: "desk", name: "Build desk", online: true, system: { memory: 34359738368 } },
  { id: "test", name: "Test bench", online: false },
];
const main = { ...session("main", "Main conversation", "/example"), assistant: true };
const worker = session("worker", "Review agent", "/example/collector", "desk", "working");
const historical = session("archive", "Earlier integration", "/example/gateway", "test", "offline");
const sessions = [worker, ...Array.from({ length: 49 }, (_, i) =>
  session(`record-${i}`, `Build record ${i}`, "/example/collector")), historical];
const checks = process.env.COCKPIT_CHECK ?? "all";
const items = Array.from({ length: 30 }, (_, i) => ({
  id: `main-${i}`, seq: i + 1, ts: new Date(now - (60 - i) * 60_000).toISOString(),
  role: i % 2 ? "assistant" : "user", kind: "text",
  text: i % 2 ? `Example response ${i}. `.repeat(18) : `Follow-up ${i}`,
}));
const memo = (id, title, remind_at) => ({
  id, title, remind_at, created_at: at, updated_at: at,
  view: { phase: "todo", section: "todo", reason: "rest", rank: 0, next_actor: "owner", action_policy_version: 1,
    attention: { state: "actionable", reason: "unassigned", revision: at, primary_action_id: "complete" },
    actions: [{ id: "complete", kind: "complete_plain_todo", requires_confirm: true }],
  },
});

async function probe(width, height, theme) {
  const narrow = width < 1024;
  const context = await browser.newContext({
    viewport: { width, height }, isMobile: narrow, hasTouch: narrow, colorScheme: theme, serviceWorkers: "block",
  });
  const page = await context.newPage();
  const sessionReads = [];
  const needs = (count) => page.waitForFunction((n) => document.querySelectorAll("[data-decision-dock]").length === n, count);
  try {
    const pending = [memo("delivery", "Collect the parcel", soon), memo("receipt", "Keep the receipt")];
    const writes = [];
    let hint;
    let revision = "r1";
    let archived = historical;
    let nextWrite = 0;
    await context.addInitScript((theme) => {
      localStorage.setItem("persona.token", "example");
      localStorage.setItem("persona.language", "en");
      localStorage.setItem("persona.theme", theme);
    }, theme);
    await context.route("**/*", (route) => new URL(route.request().url()).origin === origin.origin ? route.continue() : route.abort());
    await context.route("**/api/v1/**", (route) => {
      const req = route.request();
      const { pathname, searchParams } = new URL(req.url());
      const path = pathname.slice("/api/v1".length);
      let json = {};
      if (path === "/health") json = { version: "example" };
      if (path === "/machines") json = { machines };
      if (path === "/sessions") {
        sessionReads.push(searchParams.toString());
        if (searchParams.has("counts")) json = { total: sessions.length, revision, machine: {}, project: {}, group: {}, state: {} };
        else if (searchParams.has("since")) {
          const change = searchParams.get("limit") === "200" && searchParams.get("since") !== revision;
          json = { sessions: change ? [archived] : [], remove: [], total: sessions.length, revision, has_more: false };
        }
        else {
          const offset = searchParams.get("cursor") === "page-2" ? 50 : 0;
          const rows = offset === 0 ? sessions.slice(0, 50) : [archived];
          json = { sessions: rows, remove: [], total: sessions.length, revision,
            has_more: offset + rows.length < sessions.length, ...(offset === 0 && { next_cursor: "page-2" }) };
        }
      }
      if (path === "/interactions") json = { interactions: [] };
      if (path === "/assistant") json = { machine_id: "desk", main: "main", conversations: [main] };
      if (path === "/todos") json = { todos: pending };
      if (path.endsWith("/feed")) json = { items: [], plans: {} };
      const found = [main, ...sessions].find((record) => path.startsWith(`/sessions/${record.machine_id}/${record.session_id}`));
      if (found) {
        const transcript = found === main ? items : [{ id: "process-1", seq: 1, ts: at, role: "assistant", kind: "text", text: found === historical ? "Earlier execution trace is available." : "Execution trace is available." }];
        json = { ...found, session: found, items: transcript, generation: "example", history: "example" };
      }
      if (path.startsWith("/todos/")) {
        const todo = pending.find((row) => path === `/todos/${row.id}`);
        if (todo && req.method() === "PATCH") {
          const body = req.postDataJSON();
          writes.push({ id: todo.id, ...body });
          if (body.done && body.expected_updated_at !== todo.updated_at) {
            return route.fulfill({ status: 409, json: { code: "todo_action_changed", error: "This task changed" } });
          }
          Object.assign(todo, body, { updated_at: new Date(now + ++nextWrite).toISOString() });
          todo.view.attention.revision = todo.updated_at;
          if (body.done) todo.done_at = todo.updated_at;
          const { view: _view, ...row } = todo;
          if (row.remind_at === null) delete row.remind_at;
          return route.fulfill({ json: { todo: row } });
        }
        json = { todo, rounds: [], rounds_total: 0 };
      }
      return route.fulfill({ json });
    });
    await context.routeWebSocket("**/api/v1/ws**", (ws) => {
      hint = () => ws.send(JSON.stringify({ type: "sessions_list", revision }));
      ws.send(JSON.stringify({ type: "hello", server_version: "example", hub_name: "Example", features: ["todo_view", "sessions_list", "sessions_lookup"] }));
      ws.onMessage((message) => {
        if (String(message).includes("app_ping")) ws.send(JSON.stringify({ type: "pong" }));
      });
    });

    page.setDefaultTimeout(8_000);
    await page.clock.install({ time: now });
    await page.goto(origin.href);
    const canvas = page.locator("main");
    const composer = canvas.locator("[data-composer-input]");
    await composer.fill("Keep this Main draft");
    await page.waitForFunction(() => document.querySelector("main [data-chat-scroll]").scrollHeight > document.querySelector("main [data-chat-scroll]").clientHeight);
    if (checks !== "reminders") {
      const sidebar = page.locator("[data-sidebar-column]");
      const open = async () => { if (narrow) await canvas.getByRole("button", { name: /Sidebar/ }).first().click(); };
      await open();
      await sidebar.getByText("Review agent").first().waitFor();
      assert.ok(sessionReads.some((query) => new URLSearchParams(query).get("limit") === "50"));
      await page.screenshot({ animations: "disabled", path: join(screenshots, `${width}-${theme}-sidebar.png`) });

      // An Agent takes the middle; the main conversation comes back with its draft and its place.
      if (narrow) await page.keyboard.press("Escape");
      await open();
      await sidebar.locator('a[href$="/s/desk/worker"]').first().click();
      await canvas.getByText("Execution trace is available.").waitFor();
      assert.equal(new URL(page.url()).pathname, "/s/desk/worker");
      await page.screenshot({ animations: "disabled", path: join(screenshots, `${width}-${theme}-agent.png`) });
      await open();
      await sidebar.getByRole("link", { name: /Main Chat/i }).first().click();
      await page.waitForFunction(() => location.pathname === "/");
      assert.equal(await composer.inputValue(), "Keep this Main draft");
      if (!narrow) {
        const width = () => sidebar.evaluate((elem) => Math.round(elem.getBoundingClientRect().width));
        const whole = await width();
        const mod = process.platform === "darwin" ? "Meta" : "Control";
        await page.keyboard.press(`${mod}+Alt+KeyB`);
        await page.waitForFunction(() => document.querySelector("[data-sidebar-column]").getBoundingClientRect().width < 100);
        await page.reload();
        await sidebar.waitFor();
        assert.ok(await width() < 100, "the fold is kept across a reload");
        await page.keyboard.press(`${mod}+Alt+KeyB`);
        await page.waitForFunction((w) => Math.round(document.querySelector("[data-sidebar-column]").getBoundingClientRect().width) === w, whole);
      }
      console.log(`PASS ${width}px ${theme} sidebar: every Agent by name, one in the middle, Main's draft${narrow ? "" : " and the kept fold"}`);
    }

    if (checks !== "sidebar") {
      if (narrow) await page.locator("[data-rail-toggle]").click();
      const rail = page.locator("[data-mission-rail]");
      // what has left its place closes up there for a moment longer
      const listed = rail.locator("li:not([data-leaving] *)");
      const reminders = rail.locator('[data-rail-zone="reminders"]');
      await reminders.waitFor();
      assert.match(await reminders.locator("h2").innerText(), /Reminders\s*2/);
      await rail.locator(`time[datetime="${soon}"]`).waitFor();
      await rail.getByText("Keep the receipt").waitFor();
      await page.screenshot({ animations: "disabled", path: join(screenshots, `${width}-${theme}-reminders.png`) });

      await page.clock.fastForward(100_000);
      await needs(1);
      // the rail keeps its line; what can be done about it now stands over the message box
      if (narrow) await page.keyboard.press("Escape");
      const urgent = page.locator("[data-decision-dock]");
      await urgent.getByText("Collect the parcel").waitFor();
      await urgent.getByRole("button", { name: "Reschedule" }).click();
      await page.getByRole("menuitem", { name: "Tomorrow" }).click();
      await needs(0);
      if (narrow) await page.locator("[data-rail-toggle]").click();
      assert.equal(writes[0].id, "delivery");
      assert.ok(Date.parse(writes[0].remind_at) > now + 100_000);
      const delivery = listed.filter({ hasText: "Collect the parcel" });
      if (narrow) {
        await delivery.locator("[data-rail-task]").click();
        await page.locator("[data-rail]").getByRole("button", { name: "Complete" }).waitFor();
        console.log(`PASS ${width}px ${theme} reminders: deadline, tomorrow, and its actions on its page on touch`);
        return;
      }
      await delivery.hover();
      await delivery.hover();
      await delivery.getByRole("button", { name: "Reschedule" }).click();
      await page.getByRole("menuitem", { name: "Custom date and time" }).click();
      const custom = await page.evaluate(() => {
        const date = new Date();
        date.setDate(date.getDate() + 4);
        date.setHours(13, 15, 0, 0);
        const local = new Date(+date - date.getTimezoneOffset() * 60_000).toISOString().slice(0, 16);
        return { local, iso: date.toISOString() };
      });
      await delivery.getByLabel("Custom date and time").fill(custom.local);
      await delivery.getByRole("button", { name: "Save" }).click();
      await delivery.locator(`time[datetime="${custom.iso}"]`).waitFor();
      assert.deepEqual(writes[1], { id: "delivery", remind_at: custom.iso });
      await delivery.hover();
      await delivery.getByRole("button", { name: "Reschedule" }).click();
      await page.getByRole("menuitem", { name: "Clear reminder" }).click();
      await delivery.locator("time").waitFor({ state: "detached" });
      assert.deepEqual(writes[2], { id: "delivery", remind_at: null });
      const receipt = listed.filter({ hasText: "Keep the receipt" });
      await receipt.hover();
      await receipt.getByRole("button", { name: "Reschedule" }).click();
      const patch = (id) => page.waitForResponse((response) =>
        new URL(response.url()).pathname === `/api/v1/todos/${id}` && response.request().method() === "PATCH");
      const scheduled = patch("receipt");
      await page.getByRole("menuitem", { name: "Tomorrow" }).click();
      const scheduledResponse = await scheduled;
      assert.equal(scheduledResponse.status(), 200);
      const { todo: confirmed } = await scheduledResponse.json();
      assert.equal(confirmed.view, undefined);
      await receipt.locator(`time[datetime="${confirmed.remind_at}"]`).waitFor();
      const completed = patch("receipt");
      await receipt.hover();
      await receipt.getByRole("button", { name: "Complete" }).click();
      const completedResponse = await completed;
      assert.equal(completedResponse.status(), 200, await completedResponse.text());
      assert.deepEqual(completedResponse.request().postDataJSON(), { done: true, expected_updated_at: confirmed.updated_at });

      // A separate write that the browser has not seen is a genuine revision conflict.
      pending.find((todo) => todo.id === "delivery").updated_at = new Date(now + ++nextWrite).toISOString();
      const conflicting = patch("delivery");
      await delivery.hover();
      await delivery.getByRole("button", { name: "Complete" }).click();
      const conflictResponse = await conflicting;
      assert.equal(conflictResponse.status(), 409);
      assert.equal((await conflictResponse.json()).code, "todo_action_changed");
      await delivery.getByRole("alert").getByText("This task changed").waitFor();
      assert.equal(writes.filter((write) => write.id === "delivery" && write.done).length, 1);
      console.log(`PASS ${width}px ${theme} reminders: deadline, tomorrow, custom date, clear, bare PATCH then complete HTTP 200 at ${confirmed.updated_at}, real conflict HTTP 409`);
    }
  } catch (error) {
    console.error(`FAIL ${width}px ${theme} ${checks}; session queries: ${sessionReads.join(" | ")}`);
    await page.screenshot({ animations: "disabled", path: join(screenshots, `${width}-${theme}-${checks}-failure.png`) });
    throw error;
  } finally {
    await context.close();
  }
}

try {
  for (const [width, height] of [[390, 844], [1440, 900]]) {
    for (const theme of ["light", "dark"]) await probe(width, height, theme);
  }
} finally {
  await browser.close();
}

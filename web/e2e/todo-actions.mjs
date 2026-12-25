// User interaction against the built app with synthetic Manager results. No real to-do is changed.
// node web/e2e/todo-actions.mjs <loopback web origin> <chromium executable>
import assert from "node:assert/strict";
import { chromium } from "playwright-core";

const [webOrigin, chromiumPath] = process.argv.slice(2);
const origin = new URL(webOrigin);
assert.equal(origin.hostname, "127.0.0.1");
const browser = await chromium.launch({ executablePath: chromiumPath, args: ["--no-sandbox"] });
const at = new Date(Date.now() - 600_000).toISOString();
const id = "todo_ask_example";
const main = { machine_id: "desk", session_id: "main", title: "Main conversation", cwd: "/example", status: "idle", state: "idle", updated_at: at, assistant: true };
const choices = [
  { label: "Canary", description: "Observe one site before continuing" },
  { label: "Wait", description: "Keep the current version" },
  { label: "Cancel", description: "Discard the proposal" },
];
try {
  for (const [width, height] of [[1280, 820], [390, 740]]) {
    for (const theme of ["light", "dark"]) {
      for (const owner of [true, false]) {
        const narrow = width < 500;
        const context = await browser.newContext({
          viewport: { width, height }, isMobile: narrow, hasTouch: narrow, colorScheme: theme, locale: "en-US",
        });
        try {
          const writes = [];
          let closed = false;
          const record = () => ({
            id, title: "Choose a rollout", created_at: at, updated_at: at,
            ...(closed ? { done_at: at, answer_status: "delivered" } : {
              ask: { outcome: "decide", verdict: "Which rollout?", asked_at: at, deadline: at, default: "never",
                questions: [{ question: "Which rollout?", options: choices, recommend: "Canary" }] },
              view: { phase: "needs_you", section: "needs_you", reason: "owner_decides", rank: 0, action_policy_version: 1, next_actor: "owner",
                asks: [{ id: "rollout", kind: "question", home: "todo", round: at }],
                attention: { reason: "expired_question", revision: at, state: owner ? "actionable" : "unavailable",
                  ...(owner ? { primary_action_id: "answer" } : { reason_code: "read_only" }) },
                actions: owner ? [{ id: "answer", kind: "answer_question", ask_id: "rollout", round: at, form_ref: "ask.questions", requires_confirm: true }] : [] },
            }),
          });
          await context.addInitScript((theme) => {
            localStorage.setItem("persona.token", "example");
            localStorage.setItem("persona.language", "en");
            localStorage.setItem("persona.theme", theme);
          }, theme);
          await context.route("**/*", (route) => {
            const requestURL = new URL(route.request().url());
            return requestURL.origin === origin.origin ? route.continue() : route.abort();
          });
          await context.route("**/api/v1/**", (route) => {
            const request = route.request();
            const path = new URL(request.url()).pathname.replace("/api/v1", "");
            let json;
            if (path === `/todos/${id}/accept` && request.method() === "POST") {
              writes.push(request.postDataJSON());
              closed = true;
              json = { ok: true, answer_status: "recorded" };
            } else if (path === "/todos") json = { todos: [record()] };
            else if (path === `/todos/${id}`) json = { todo: record(), rounds: [], rounds_total: 0 };
            else if (path === "/assistant") json = { machine_id: "desk", main: "main", conversations: [main] };
            else if (path.startsWith("/sessions/desk/main")) json = { ...main, session: main, items: [{ id: "one", seq: 1, ts: at, role: "assistant", kind: "text", text: "Hello" }] };
            else if (path === "/machines") json = { machines: [{ id: "desk", name: "Desk", online: true }] };
            else if (path === "/sessions") json = { sessions: [] };
            else if (path === "/interactions") json = { interactions: [] };
            else if (path.endsWith("/feed")) json = { items: [], plans: {} };
            else json = {};
            return route.fulfill({ json });
          });
          await context.routeWebSocket("**/api/v1/ws**", (ws) => {
            ws.send(JSON.stringify({ type: "hello", server_version: "example", hub_name: "Example", features: ["todo_view"] }));
            ws.onMessage((msg) => { if (String(msg).includes("app_ping")) ws.send(JSON.stringify({ type: "pong" })); });
          });

          const page = await context.newPage();
          await page.goto(new URL(`/todos?id=${id}`, origin).href);
          const task = page.locator("[data-rail]:has([data-task-heading])");
          await task.waitFor({ state: "visible" });
          if (owner) {
            // it is asked over Main's message box; on a phone the task lies over that, and its own words lead there
            assert.equal(await task.locator("[data-todo-action-panel]").count(), 0);
            if (narrow) await task.locator("[data-task-end] [data-ask]").tap();
            const panel = page.locator("[data-decision-dock] [data-todo-action-panel]");
            await panel.waitFor({ state: "visible" });
            const submit = panel.getByRole("button", { name: "Submit answer" });
            assert.ok(await submit.isDisabled());
            const wait = panel.getByRole("button", { name: /Wait/ });
            if (narrow) await wait.tap();
            else {
              await wait.focus();
              await page.keyboard.press("Enter");
            }
            assert.ok(await submit.isDisabled());
            await panel.getByRole("checkbox").check();
            await submit.click();
            await page.locator("[data-decision-dock]").waitFor({ state: "detached" });
            if (!narrow) await task.getByText("Answer recorded and delivered to the original session.").waitFor();
            assert.deepEqual(writes, [{ asked_at: at, answers: { "Which rollout?": "Wait" } }]);
          } else {
            const panel = task.locator("[data-todo-action-panel]");
            await panel.getByText("This device can only view this to-do.").waitFor();
            assert.equal(await panel.getByRole("button").count(), 0);
            assert.deepEqual(writes, []);
          }
          console.log(`todo-actions ${width}x${height} ${theme} ${owner ? "owner" : "read-only"} passed`);
        } finally {
          await context.close();
        }
      }
    }
  }
} finally {
  await browser.close();
}

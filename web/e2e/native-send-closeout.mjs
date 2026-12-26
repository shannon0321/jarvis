// node e2e/native-send-closeout.mjs <web origin> <chromium executable>
import assert from "node:assert/strict";
import { launchBrowser } from "./_browser.mjs";

const [origin, executablePath] = process.argv.slice(2);
assert(origin && executablePath, "Specify the built web origin and the Chromium executable");

const scope = { machine_id: "demo", session_id: "demo-main" };
const session = { ...scope, title: "Example", assistant: true, agent: "agy", launcher: "agy",
  started_by_persona: true, state: "working", status: "working", capabilities: { read: true, send: true } };
const original = { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Write the first answer." };
const opening = "The first reply begins here.";
const suffix = " Its final words stay in the first reply.";
const followup = "Please answer the follow-up.";
const answer = "The entire follow-up reply arrived.";

const browser = await launchBrowser({ executablePath });
try {
  for (const [colorScheme, width, replayType] of [["light", 1440, "text_patch"], ["dark", 390, "delta"]]) {
    const context = await browser.newContext({ colorScheme, viewport: { width, height: 900 }, serviceWorkers: "block" });
    try {
      await context.addInitScript(() => {
        localStorage.setItem("persona.token", "synthetic-token");
        localStorage.setItem("persona.language", "en");
      });
      let sent, allowReceipt;
      const receipt = new Promise((resolve) => { allowReceipt = resolve; });
      const post = [];
      let history = [original];
      await context.route("**/api/v1/**", async (route) => {
        const request = route.request();
        const path = new URL(request.url()).pathname.replace(/^.*\/api\/v1/, "");
        let data = {};
        if (request.method() === "POST" && /\/(messages|interrupt|stop)$/.test(path)) post.push(path);
        if (path === "/machines") data = { machines: [{ id: "demo", name: "Test computer", online: true, os: "linux" }] };
        else if (path === "/sessions") data = { sessions: [session] };
        else if (path === "/assistant") data = { machine_id: "demo", main: "demo-main", conversations: [session], tasks: [], memory: [] };
        else if (path === "/sessions/demo/demo-main") data = { session };
        else if (path === "/sessions/demo/demo-main/items") data = { items: history, has_more: false, to_seq: history.at(-1).seq };
        else if (path === "/sessions/demo/demo-main/messages") {
          sent = request.postDataJSON();
          await receipt;
          data = { delivered: "sent" };
        }
        await route.fulfill({ json: data });
      });
      let ws, replay;
      await context.routeWebSocket((request) => request.pathname.endsWith("/api/v1/ws"), (socket) => {
        ws = socket;
        const onSubscribe = replay;
        let replayed = false;
        ws.send(JSON.stringify({ type: "hello", server_version: "synthetic", features: ["session_stream_v1"] }));
        ws.onMessage((message) => {
          const event = JSON.parse(String(message));
          if (event.type === "app_ping") socket.send(JSON.stringify({ type: "pong" }));
          if (onSubscribe && !replayed && event.type === "subscribe" && event.session_id === scope.session_id) {
            replayed = true;
            socket.send(JSON.stringify({ type: "items", ...scope, items: history, from_seq: 0, to_seq: history.at(-1).seq, has_more: false }));
            socket.send(JSON.stringify({ ...scope, ...onSubscribe }));
          }
        });
      });
      const page = await context.newPage();
      const send = (type, fields) => ws.send(JSON.stringify({ type, ...scope, ...fields }));
      const patch = (turn, rev, text, offset = 0) => send("text_patch", { turn, input_seq: turn, rev, text, offset });
      const items = (from, ...rows) => {
        history = history.concat(rows).sort((a, b) => a.seq - b.seq);
        send("items", { from_seq: from, to_seq: rows.at(-1).seq, items: rows });
      };
      const first = page.locator("[data-line]").filter({ hasText: original.text });
      const second = page.locator("[data-line]").filter({ hasText: followup });
      await page.goto(origin);
      await first.waitFor();
      patch(1, 1, opening);
      await first.getByText(opening, { exact: true }).waitFor();

      const posted = page.waitForRequest((request) => request.method() === "POST" && request.url().endsWith("/messages"));
      await page.locator("[data-composer-input]").fill(followup);
      await page.getByTestId("composer-send").click();
      const request = await posted;
      assert.equal(request.postDataJSON().text, followup);
      await page.getByText(followup, { exact: true }).waitFor();
      assert(await first.getByText(opening, { exact: true }).isVisible(), "Optimistic send hid the live reply");
      allowReceipt();

      const nextInput = { id: "u3#0", seq: 3, role: "user", kind: "text", text: followup, client_msg_id: sent.client_msg_id };
      items(1, nextInput);
      await second.waitFor();

      // Reload with sequence 3 saved and sequence 2 still missing. The new socket starts the patch at offset zero.
      replay = { type: replayType, turn: 1, input_seq: 1, rev: 2, text: opening, offset: 0 };
      await page.reload();
      await second.waitFor();
      await first.getByText(opening, { exact: true }).waitFor();
      assert.equal(await second.getByText(opening, { exact: true }).count(), 0);
      replay = undefined;

      if (replayType === "text_patch") patch(1, 3, suffix, Buffer.byteLength(opening));
      else send("delta", { turn: 1, input_seq: 1, rev: 3, text: opening + suffix });
      await first.getByText(opening + suffix, { exact: true }).waitFor();
      assert.equal(await second.getByText(opening + suffix, { exact: true }).count(), 0);
      patch(1, 4, "");
      send("turn.started", { turn: 3, input_seq: 3, client_msg_id: sent.client_msg_id });
      patch(3, 1, answer);
      assert(await first.getByText(opening + suffix, { exact: true }).isVisible());
      items(1, { id: "a2#0", seq: 2, role: "assistant", kind: "text", text: opening + suffix });
      await second.getByText(answer, { exact: true }).waitFor();
      items(3, { id: "a4#0", seq: 4, role: "assistant", kind: "text", text: answer });
      patch(3, 2, "");
      assert.equal(await first.getByText(opening + suffix, { exact: true }).count(), 1);
      assert.equal(await second.getByText(answer, { exact: true }).count(), 1);
      assert.deepEqual(post, ["/sessions/demo/demo-main/messages"]);
      await page.reload();
      await first.getByText(opening + suffix, { exact: true }).waitFor();
      await second.getByText(answer, { exact: true }).waitFor();
      console.log(`${colorScheme} ${width}px: ${replayType} restored the unfinished first reply on reload, both replies landed once, one send and zero Stops`);
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
}

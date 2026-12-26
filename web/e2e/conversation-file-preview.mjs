// node e2e/conversation-file-preview.mjs <built web origin> <chromium executable>
import assert from "node:assert/strict";
import { launchBrowser } from "./_browser.mjs";

const [url, executablePath] = process.argv.slice(2);
assert(url && executablePath, "Specify the built web origin and Chromium executable");
const origin = new URL(url).origin;
const cwd = "/Users/demo/workspace";
const absolute = cwd + "/docs/guide.md";
const homePath = "~/workspace/docs/guide.md";
const text = Array.from({ length: 55 }, (_, i) => `Example file line ${i + 1}`).join("\n");
const scenarios = [
  { source: "codex_app_server", agent: "codex", id: "codex-sample", ref: absolute + ":11", path: absolute, line: 11 },
  { source: "agy", agent: "agy", id: "agy-sample", ref: "docs/guide.md:12:5", path: absolute, line: 12 },
  { source: "agy", agent: "agy", id: "agy-home-sample", ref: homePath + "#L14", path: homePath, line: 14 },
];
const sessions = scenarios.map(({ source, agent, id }) => ({
  machine_id: "demo", session_id: id, source_kind: source, agent, cwd, title: id, status: "active",
  started_by_persona: false, capabilities: { read: true },
}));

const browser = await launchBrowser({ executablePath });
try {
  for (const scenario of scenarios) {
    const context = await browser.newContext({ viewport: { width: 1440, height: 900 }, serviceWorkers: "block" });
    try {
      await context.addInitScript(() => {
        localStorage.setItem("persona.token", "synthetic-token");
        localStorage.setItem("persona.language", "en");
      });
      await context.route((request) => request.origin !== origin, (route) => route.abort());
      const session = sessions.find((row) => row.session_id === scenario.id);
      const items = [
        { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Show the referenced line." },
        { id: "a1#0", seq: 2, role: "assistant", kind: "text", text: `Read the [referenced file](${scenario.ref}).` },
      ];
      await context.route("**/api/v1/**", async (route) => {
        const request = new URL(route.request().url());
        const path = request.pathname.replace(/^.*\/api\/v1/, "");
        let json = {};
        if (path === "/machines") json = { machines: [{ id: "demo", name: "Example computer", online: true, os: "darwin" }] };
        else if (path === "/sessions") json = { sessions };
        else if (path === `/sessions/demo/${scenario.id}`) json = { session };
        else if (path === `/sessions/demo/${scenario.id}/items`) json = { items, has_more: false, to_seq: 2 };
        else if (path === "/machines/demo/file") {
          const q = request.searchParams;
          if (q.get("path") !== scenario.path || q.get("cwd") !== cwd || q.get("stream") !== "1") {
            await route.fulfill({ status: 502, json: { code: "internal", error: "Unexpected file read parameters" } });
            return;
          }
          json = { path: absolute, name: "guide.md", mime: "text/markdown", text, size: text.length, is_dir: false, truncated: false };
        }
        await route.fulfill({ json });
      });
      await context.routeWebSocket("**/api/v1/ws**", (ws) => {
        ws.send(JSON.stringify({ type: "hello", server_version: "synthetic", hub_name: "Example hub", features: [] }));
      });
      const page = await context.newPage();
      await page.goto(`${origin}/s/demo/${scenario.id}`);
      const link = page.getByRole("link", { name: "referenced file", exact: true });
      const [response] = await Promise.all([
        page.waitForResponse((r) => new URL(r.url()).pathname === "/api/v1/machines/demo/file"),
        link.click(),
      ]);
      assert.equal(response.status(), 200, `${scenario.source}: preview request`);
      await page.getByText("guide.md", { exact: true }).waitFor();
      const marked = page.locator(`[data-line="${scenario.line}"].bg-accent-tint`);
      await marked.waitFor();
      assert.match(await marked.innerText(), new RegExp(`Example file line ${scenario.line}\\b`));
      assert.equal(await page.locator("[data-line].bg-accent-tint").count(), 1);
      console.log(`${scenario.id}: clicked message link, read ${scenario.path}, highlighted line ${scenario.line}`);
    } finally {
      await context.close();
    }
  }
} finally {
  await browser.close();
}

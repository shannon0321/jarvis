// Connection settings, external delegations and their legacy links under /outbox.
// Needs the web page against the fake hub, and Chrome (playwright-core drives it):
//
//   PORT=18796 python3 -I scripts/mock/mock_hub.py &
//   (cd web && PERSONA_HUB_URL=http://127.0.0.1:18796 npx vite --port 5196 --strictPort &)
//   node web/e2e/outbox-a2a.mjs http://127.0.0.1:5196 [--shots <dir>] [--locale en-US|zh-CN] [--chrome <path>]
//
// Runs wide (1440) and phone width (390), light and dark. Prints one line per check and a verdict; exits 1 on a failure.
import { randomUUID } from "node:crypto";
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { chromium } from "playwright-core";

const args = process.argv.slice(2);
const flag = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};
const base = (args[0] ?? "").replace(/\/$/, "");
const shots = flag("--shots");
const locale = flag("--locale") ?? "en-US";
const chrome = flag("--chrome") ?? process.env.PERSONA_CHROME;
if (!base) {
  console.error("usage: node web/e2e/outbox-a2a.mjs <web URL> [--shots <dir>] [--locale en-US|zh-CN] [--chrome <path>]");
  process.exit(2);
}
if (shots) mkdirSync(shots, { recursive: true });

const SIZES = { wide: { width: 1440, height: 900 }, narrow: { width: 390, height: 844 } };
const RUNS = [["wide", "light"], ["wide", "dark"], ["narrow", "light"], ["narrow", "dark"]];

const ok = (msg) => console.log(`ok  ${msg}`);
function fail(msg) {
  console.log(`FAIL ${msg}`);
  process.exit(1);
}

async function shot(page, name, tag) {
  if (!shots) return;
  await page.waitForTimeout(400); // entrances
  await page.screenshot({ path: join(shots, `${name}-${tag}.png`) });
}

async function sideways(page, tag) {
  if (await page.evaluate(() => document.documentElement.scrollWidth > document.documentElement.clientWidth)) fail(`${tag}: the page scrolls sideways`);
}

async function run(browser, size, theme) {
  const tag = `${size}-${theme}`;
  const runID = tag + "-" + randomUUID().slice(0, 8);
  const ctx = await browser.newContext({ viewport: SIZES[size], deviceScaleFactor: 1, hasTouch: size === "narrow", colorScheme: theme, locale });
  const page = await ctx.newPage();
  const calls = [];
  page.on("request", (req) => {
    const path = new URL(req.url()).pathname;
    if (path.includes("/api/v1/a2a/")) calls.push(path);
  });
  await page.goto(`${base}/outbox/a2a?token=mock`);
  await page.waitForURL(`${base}/todos?view=external`);
  await page.locator("[data-a2a-task]").first().waitFor();
  if (calls.some((path) => !path.endsWith("/tasks"))) fail("unexpected request in delegations");
  await shot(page, "delegations", tag);
  const research = page.locator('[data-a2a-task="xa2a_research"]');
  await research.scrollIntoViewIfNeeded();
  await research.locator('[data-testid="a2a-artifacts-toggle"]').click();
  await research.locator('[data-a2a-artifact="sources"] a[rel="noopener noreferrer"]').waitFor({ timeout: 5000 })
    .catch(() => fail(`${tag}: the task's artifacts did not unfold`));
  ok(`${tag}: a delegated task's artifacts unfold with a safe link`);
  await sideways(page, tag);
  await shot(page, "delegation-artifacts", tag);

  await page.goto(`${base}/outbox?view=a2a&task=xa2a_research`);
  await page.waitForURL(`${base}/todos?view=external&task=xa2a_research`);
  await research.waitFor();
  if (await page.locator("[data-a2a-task]").count() !== 1) fail("wrong task detail");
  calls.length = 0;
  await page.goto(`${base}/settings?tab=connections`);
  const review = page.locator('[data-a2a-peer="translator"] [data-a2a-review="pending_review"]');
  await review.waitFor({ timeout: 15000 }).catch(() => fail(`${tag}: no changed-card warning on the paused peer`));
  for (const id of ["research-desk", "translator", "lab-runner", "team-helper"]) {
    await page.locator(`[data-a2a-peer="${id}"] > button[aria-expanded]`).click();
    await page.locator(`[data-a2a-peer="${id}"] [data-a2a-binding]`).waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: peer ${id} has no binding badge`));
  }
  if ((await review.locator("button").count()) !== 2) fail(`${tag}: the warning card should offer Approve and Disable`);
  ok(`${tag}: four peers with their bindings, the paused one warned with two actions`);
  await sideways(page, tag);
  await shot(page, "connections", tag);

  if (calls.some((path) => !path.endsWith("/peers"))) fail("unexpected request in connections");
  // manual setup is behind the header's menu
  const zh = locale.startsWith("zh");
  const add = async (name) => {
    await page.locator("[data-connections]").getByRole("button", { name: zh ? "更多" : "More", exact: true }).click();
    await page.getByRole("menuitem", { name }).click();
  };
  // Add A2A Agent: a card that changes right after its review is read again before it is saved
  await add(zh ? "我有服务地址" : "I have a service address");
  const dialog = page.getByRole("dialog");
  await dialog.locator('input[type="url"]').fill(`https://changing-${runID}.example.com`);
  await dialog.locator('[data-testid="a2a-read-card"]').click();
  await dialog.locator("[data-a2a-discovery]").waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: the card was not read`));
  if (!(await dialog.locator('[data-a2a-discovery] > [data-a2a-warning="api_key_in_query"]').count())) fail(`${tag}: no strong warning for the query API key`);
  ok(`${tag}: the card is reviewed with a strong warning for its query API key`);
  await shot(page, "connection-review", tag);
  await dialog.locator('[data-testid="a2a-continue"]').click();
  for (const input of await dialog.locator("[data-a2a-secret]").all()) {
    if ((await input.getAttribute("type")) !== "password") fail(`${tag}: a secret field is not a password field`);
  }
  await dialog.locator('[data-a2a-credential-form="bearer"] [data-a2a-secret="token"]').fill("example-bearer");
  await shot(page, "connection-setup", tag);
  await dialog.locator('[data-testid="a2a-save"]').click();
  await dialog.locator('[data-testid="a2a-read-again"]').waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: a changed card was not refused`));
  await dialog.locator('[data-testid="a2a-read-again"]').click();
  await dialog.locator('[data-testid="a2a-continue"]').click();
  if ((await dialog.locator('[data-a2a-credential-form="bearer"] [data-a2a-secret="token"]').inputValue()) !== "") fail(`${tag}: a secret outlived the card's change`);
  await dialog.locator('[data-a2a-credential-form="bearer"] [data-a2a-secret="token"]').fill("example-bearer");
  await dialog.locator('[data-testid="a2a-save"]').click();
  await dialog.locator('[data-testid="a2a-test"]').waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: the Agent was not saved`));
  await dialog.locator('[data-testid="a2a-test"]').click();
  await dialog.locator("[data-a2a-test]").waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: no test result`));
  ok(`${tag}: a changed card is read again, saved with its credential and tested`);
  await shot(page, "connection-tested", tag);
  await page.keyboard.press("Escape");
  await dialog.waitFor({ state: "detached", timeout: 5000 }).catch(() => {});

  // Add pull-lease Agent: the token is shown once in a password field, then hidden for good
  await add(zh ? "由对方主动连接" : "Let the assistant connect");
  const lease = page.getByRole("dialog");
  const inputs = lease.locator("form input");
  await inputs.nth(0).fill(`night-${runID}`);
  await inputs.nth(1).fill("Night runner");
  await lease.locator('[data-testid="a2a-lease-add"]').click();
  await lease.locator('[data-testid="a2a-lease-issue"]').click();
  const token = lease.locator('[data-a2a-lease-token="shown"] input');
  await token.waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: no lease token`));
  if ((await token.getAttribute("type")) !== "password") fail(`${tag}: the lease token is not in a password field`);
  ok(`${tag}: a lease token is issued once in a password field, with its endpoints`);
  await shot(page, "connection-access", tag);
  await lease.locator('[data-a2a-lease-token="shown"] button').nth(1).click();
  await lease.locator('[data-a2a-lease-token="gone"]').waitFor({ timeout: 5000 }).catch(() => fail(`${tag}: the token was not hidden for good`));
  ok(`${tag}: hiding the token leaves it gone`);
  await ctx.close();
  await pairing(browser, size, theme, tag);
}

async function pairing(browser, size, theme, tag) {
  const ctx = await browser.newContext({ viewport: SIZES[size], hasTouch: size === "narrow", colorScheme: theme, locale, serviceWorkers: "block" });
  const page = await ctx.newPage();
  const sid = "example-main";
  const machine = { id: "demo", name: "Example", online: true };
  const session = { machine_id: machine.id, session_id: sid, status: "working", state: "needs_you", assistant: true,
    title: "Persona", owner_needs_you: true, updated_at: new Date().toISOString(), cwd: "/example", pending_interactions: 1 };
  const features = ["connection_approval_v1", "scoped_device_mint_v1"];
  const zh = locale.startsWith("zh");
  const marker = randomUUID();
  const digest = "a".repeat(64);
  const card = { id: "ix_connection", kind: "permission", tool_name: "connection_approval", machine_id: machine.id, session_id: sid,
    created_at: new Date().toISOString(), expires_at: new Date(Date.now() + 600000).toISOString(),
    connection: { operation: "pair_demo", digest, issuer: "hub", manager: "assistant", peer: "docs", action: "register",
      name: zh ? "文档助手" : "Document assistant", binding: "reverse-pull-lease", trust: "paired", credential: "existing", open: 0 } };
  let active = true;
  let issued = 0;
  let attached = 0;
  let decisions = 0;
  const errors = [];
  page.on("pageerror", (e) => errors.push(e.name));
  page.on("console", (msg) => { if (msg.text().includes(marker)) errors.push("console"); });
  await ctx.addInitScript(({ zh, theme }) => {
    localStorage.setItem("persona.token", "mock");
    localStorage.setItem("persona.language", zh ? "zh-Hans" : "en");
    localStorage.setItem("persona.theme", theme);
  }, { zh, theme });
  await ctx.routeWebSocket("**/api/v1/ws**", (ws) => {
    ws.send(JSON.stringify({ type: "hello", features, server_version: "fixture", hub_name: "Example" }));
    ws.onMessage((raw) => { if (JSON.parse(String(raw)).type === "app_ping") ws.send(JSON.stringify({ type: "pong" })); });
  });
  await ctx.route("**/api/v1/**", (route) => {
    const req = route.request();
    const path = new URL(req.url()).pathname.slice("/api/v1".length);
    if (req.postData()?.includes(marker) || req.url().includes(marker)) fail("credential echoed to an API");
    const answer = (json) => route.fulfill({ json });
    if (path === "/interactions/ix_connection/resolve") {
      if (!active || req.headers()["x-persona-connection-approval"] !== features[0] || req.postDataJSON().action !== digest ||
        req.postDataJSON().allow !== true || Object.keys(req.postDataJSON()).length !== 2) fail("not the reviewed decision");
      active = false;
      decisions++;
      return answer({ ok: true });
    }
    if (path === "/auth/tokens" && req.method() === "POST") {
      if (active || card.connection.credential !== "new" || JSON.stringify(req.postDataJSON().scopes) !== '["a2a.lease:docs"]') fail("unexpected mint");
      issued++;
      return answer({ token: marker, id: "new-grant", role: "scoped", scopes: ["a2a.lease:docs"] });
    }
    if (path === "/a2a/connection-operations/pair_demo/attach") {
      if (req.postDataJSON().credential_id !== "new-grant") fail("incorrect grant");
      attached++;
      return answer({ ok: true });
    }
    const payload = {
      "/health": { features }, "/machines": { machines: [machine] },
      "/assistant": { machine_id: machine.id, main: sid, conversations: [session], tasks: [], memory: [] },
      "/sessions": { sessions: [session], total: 1 }, "/todos": { todos: [] }, "/interactions": { interactions: active ? [card] : [] },
      [`/sessions/demo/${sid}/info`]: { session },
    }[path] ?? (path.endsWith("/items") ? { items: [], has_more: false } : path.endsWith("/feed") ? { items: [], plans: {}, task_cards: [] } : {});
    return answer(payload);
  });
  for (const credential of ["existing", "new"]) {
    active = true;
    card.connection.credential = credential;
    await page.goto(base + "/");
    const button = page.getByTestId("connection-confirm");
    await button.waitFor({ timeout: 15000 });
    if (await button.innerText() !== (zh ? "确认配对" : "Confirm pairing")) fail("wrong confirmation label");
    // Wait for the dock's entrance and the real actionability checks before measuring its hit target.
    await button.click({ trial: true });
    await sideways(page, tag);
    await shot(page, "pair-" + credential, tag);
    const box = await button.boundingBox();
    if (!box || box.height < 44 || box.width < 44) fail(tag + " small approval target " + JSON.stringify(box));
    await button.click();
    const outcome = credential === "new" ? "handoff" : "waiting";
    await page.locator(`[data-connection-result="${outcome}"]`).waitFor({ timeout: 6000 });
    if (credential === "existing" && issued) fail("reissued an existing grant");
    if (credential === "new") {
      if ((await page.content()).includes(marker) || await page.evaluate((value) =>
        JSON.stringify([localStorage, sessionStorage, history.state]).includes(value), marker)) fail("secret exposed in browser");
      await shot(page, "secure-panel", tag);
      await page.keyboard.press("Escape");
      await page.locator("[data-connection-result]").waitFor({ state: "detached" });
    }
  }
  if (decisions !== 2 || issued !== 1 || attached !== 1 || errors.length) fail("pairing actions or confidentiality checks failed " + errors.join(","));
  await ctx.close();
  ok(tag + ": existing grant reused, new grant issued once, panel masked and cleared");
}

const browser = await chromium.launch(chrome ? { executablePath: chrome, headless: true, args: ["--no-sandbox"] } : { channel: "chrome", headless: true });
const deadline = setTimeout(() => {
  console.log("FAIL outbox-a2a: timed out after 3 minutes");
  process.exit(1);
}, 180000);
try {
  for (const [size, theme] of RUNS) await run(browser, size, theme);
  console.log("PASS outbox-a2a");
} finally {
  clearTimeout(deadline);
  await browser.close();
}

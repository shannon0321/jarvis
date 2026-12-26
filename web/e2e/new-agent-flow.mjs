// End-to-end check of New agent's three steps: the computer (online ones first, the fake hub's offline NAS dimmed and
// not pickable, saying since when), the folder on it (its recent folders, one tap picks one; Browse with crumbs, the
// house going home, a filter, a typed path followed, ↑ ↓ ↵ from the path), then the first message with the permission
// chip and the model pill. Nothing in the sheet offers a branch or a worktree, and the start the hub gets carries the
// computer and the folder alone. A start is remembered: reopened, the computer's presets offer its configuration, and a
// tap puts it back without touching the computer or the folder. Nothing in the sheet is wider than the window.
//
// Needs the web page against the fake hub, and Chrome or Edge (playwright-core drives it; CHROME_BIN names a binary):
//
//   PORT=18984 python3 scripts/mock/mock_hub.py &
//   (cd web && PERSONA_HUB_URL=http://127.0.0.1:18984 npx vite --port 5984 --strictPort &)
//   node web/e2e/new-agent-flow.mjs http://127.0.0.1:5984 --hub http://127.0.0.1:18984 [--shots <dir>] [--channel msedge]
//
// Runs wide (1440) and phone width (390), light and dark, in Chinese; --shots saves each state as
// web-new-agent-flow-<state>-<width>-<theme>.png. Prints one line per check and a verdict; exits 1 on a failure.
import { mkdirSync } from "node:fs";
import { join } from "node:path";
import { launchBrowser } from "./_browser.mjs";

const args = process.argv.slice(2);
const flag = (name) => {
  const i = args.indexOf(name);
  return i >= 0 ? args[i + 1] : undefined;
};
const base = (args[0] ?? "").replace(/\/$/, "");
const hub = (flag("--hub") ?? "").replace(/\/$/, "");
const shots = flag("--shots");
const channel = flag("--channel") ?? "chrome";
if (!base || !hub) {
  console.error("usage: node web/e2e/new-agent-flow.mjs <web URL> --hub <fake hub URL> [--shots <dir>] [--channel msedge]");
  process.exit(2);
}
if (shots) mkdirSync(shots, { recursive: true });

// the words the checks look for, as the catalogs say them
const W = { title: "新建 Agent", start: "启动", home: "主目录", filter: "筛选", offline: "离线" };
// the fake hub's computers and folders (scripts/mock/mock_hub.py MACHINES, mock_dirs)
const SERVER = "server";
const STUDIO = "studio";
const HOME = "/home/me";
const RECENT = `${HOME}/code/weather`;

const ok = (msg) => console.log(`ok  ${msg}`);
function fail(msg) {
  console.log(`FAIL ${msg}`);
  process.exit(1);
}
const started = async () => (await (await fetch(`${hub}/mock/started`, { signal: AbortSignal.timeout(5000) })).json()).started ?? [];

async function until(check, what, tries = 60) {
  for (let i = 0; i < tries; i++) {
    if (await check()) return;
    await new Promise((r) => setTimeout(r, 150));
  }
  fail(typeof what === "function" ? await what() : what);
}

async function open(browser, { theme, width }) {
  const ctx = await browser.newContext({
    viewport: { width, height: width > 600 ? 900 : 844 }, deviceScaleFactor: 2, colorScheme: theme, locale: "zh-CN", hasTouch: width <= 600, isMobile: width <= 600,
  });
  const page = await ctx.newPage();
  await page.goto(`${base}/?token=mock`);
  await page.waitForFunction(() => localStorage.getItem("persona.token"), null, { timeout: 15000 });
  await page.evaluate(({ theme, cwd }) => {
    localStorage.setItem("persona.theme", theme);
    localStorage.setItem("persona.language", "zh-Hans");
    localStorage.setItem("new.machine", "server");
    localStorage.setItem("new.cwd.server", cwd);
  }, { theme, cwd: RECENT });
  await page.reload();
  await page.waitForSelector("main", { timeout: 15000 });
  return { ctx, page };
}

async function newAgent(page) {
  await page.evaluate(() => import("/src/lib/new-agent.ts").then((m) => m.openNewAgent()));
  const dialog = page.getByRole("dialog", { name: W.title, exact: true });
  await dialog.getByRole("button", { name: W.start, exact: true }).waitFor({ timeout: 10000 });
  await page.waitForTimeout(400);
  return dialog;
}

async function pass(browser, { theme, width }) {
  const tag = `${width} ${theme}`;
  const { ctx, page } = await open(browser, { theme, width });
  const shot = async (state) => {
    if (!shots) return;
    await page.waitForTimeout(350);
    await page.screenshot({ path: join(shots, `web-new-agent-flow-${state}-${width}-${theme}.png`) });
  };
  let dialog = await newAgent(page);
  const path = dialog.locator('[data-testid="new-agent-folder-path"]');
  const rows = dialog.locator('[role="option"]');
  const crumbs = () => dialog.locator('[data-testid="new-agent-folder"] nav button').allTextContents();

  // nothing about branches or worktrees, nothing wider than the window
  const text = (await dialog.textContent()) ?? "";
  if (/worktree|分支|branch/i.test(text)) fail(`${tag}: the sheet still offers a branch or a worktree`);
  const wide = await page.evaluate(() => [...document.querySelectorAll('[role="dialog"] *')].filter((el) => {
    const r = el.getBoundingClientRect();
    return r.width > 0 && (r.right > window.innerWidth + 0.5 || r.left < -0.5);
  }).length);
  if (wide) fail(`${tag}: ${wide} boxes of the sheet are wider than the window`);
  ok(`${tag}: three steps, no branch or worktree, nothing wider than the window`);

  // step 1: the computers
  const order = await dialog.locator("[data-computer]").evaluateAll((tiles) => tiles.map((t) => [t.dataset.computer, t.disabled, t.getAttribute("aria-pressed")]));
  const offline = order.filter(([, disabled]) => disabled);
  if (order[0][0] !== SERVER || order[0][2] !== "true") fail(`${tag}: the computers are ${JSON.stringify(order)}`);
  if (!offline.length || order.findIndex(([, d]) => d) < order.length - offline.length) fail(`${tag}: the offline computers are not last and off: ${JSON.stringify(order)}`);
  const away = dialog.locator("[data-computer][disabled]").first();
  if (!((await away.textContent()) ?? "").includes(W.offline)) fail(`${tag}: the offline tile says ${await away.textContent()}`);
  ok(`${tag}: the computers, online first; the offline one dimmed and saying so`);
  await shot("open");

  // step 2: Recent, then Browse
  await until(async () => (await rows.count()) > 0, `${tag}: no recent folders`);
  const chosen = await dialog.locator('[role="option"][aria-selected="true"]').getAttribute("data-folder").catch(() => null);
  if (chosen !== RECENT) fail(`${tag}: the last start's folder is not the chosen recent one (${chosen})`);
  ok(`${tag}: Recent opens with the last start's folder chosen`);
  await dialog.locator('[data-folder-view="browse"]').click();
  await until(async () => (await crumbs()).join("/") === "~/code/weather", async () => `${tag}: the crumbs are ${(await crumbs()).join("/")}`);
  const first = await rows.first().getAttribute("data-folder");
  await rows.first().click();
  await until(async () => (await path.inputValue()) === first, `${tag}: going into ${first} did not pick it`);
  await until(async () => (await crumbs()).at(-1) === first.split("/").at(-1), `${tag}: the crumbs did not follow into ${first}`);
  await shot("browse");
  await dialog.locator('[data-testid="new-agent-folder"] nav button').filter({ hasText: /^code$/ }).click();
  await until(async () => (await path.inputValue()) === `${HOME}/code`, `${tag}: the crumb did not go up`);
  ok(`${tag}: Browse goes into a folder, picking it, and the crumbs go back up`);
  await dialog.getByRole("button", { name: W.home, exact: true }).click();
  await until(async () => (await path.inputValue()) === HOME, `${tag}: the house did not go home`);
  ok(`${tag}: the house goes home`);
  await path.fill(`${HOME}/code/`);
  await until(async () => (await rows.count()) >= 3, `${tag}: a typed path was not followed`);
  await dialog.getByPlaceholder(W.filter).fill("we");
  await until(async () => (await rows.allTextContents()).join("|") === "weather", async () => `${tag}: the filter left ${(await rows.allTextContents()).join("|")}`);
  await shot("filter");
  await dialog.getByPlaceholder(W.filter).press("Enter");
  await until(async () => (await path.inputValue()) === RECENT, `${tag}: Enter in the filter did not take the row left`);
  ok(`${tag}: a typed path is followed, the filter narrows, Enter takes the row`);
  await dialog.locator('[data-folder-view="recent"]').click();
  await path.focus();
  await page.keyboard.press("ArrowDown");
  if (!(await path.getAttribute("aria-activedescendant"))) fail(`${tag}: ↓ in the path keys no row`);
  await page.keyboard.press("Escape");
  if (await path.getAttribute("aria-activedescendant")) fail(`${tag}: Esc kept the keyed row`);
  ok(`${tag}: ↓ keys a row from the path, Esc lets it go`);

  // step 3: the permission chip, then Start
  const mode = dialog.locator('[data-testid="new-agent-mode"]');
  if (await mode.count()) {
    await mode.click();
    const planRow = page.locator('[role="menuitemradio"]').filter({ hasText: "计划模式" });
    await planRow.waitFor({ timeout: 5000 });
    await shot("mode");
    await planRow.click();
    await until(async () => (await mode.getAttribute("data-mode")) === "plan", `${tag}: the chip did not take Plan mode`);
    ok(`${tag}: the permission chip picks a mode from its menu`);
  }
  await dialog.locator("textarea").fill("看一下构建为什么失败");
  const before = (await started()).length;
  await dialog.getByRole("button", { name: W.start, exact: true }).click();
  let sent;
  await until(async () => (sent = (await started()).slice(before)).length === 1, `${tag}: the hub got no start`);
  if (sent[0].machine_id !== SERVER || sent[0].cwd !== RECENT) fail(`${tag}: the start went to ${sent[0].machine_id} ${sent[0].cwd}`);
  if (Object.keys(sent[0]).some((k) => /branch|worktree/i.test(k))) fail(`${tag}: the start carries ${Object.keys(sent[0]).join(",")}`);
  ok(`${tag}: Start sends the computer and the folder alone`);

  // the start is remembered: its configuration is a preset on this computer, not on another
  await page.goBack().catch(() => {});
  dialog = await newAgent(page);
  const presets = dialog.locator("[data-preset]");
  await until(async () => (await presets.count()) > 0, `${tag}: no preset after a start`);
  await presets.first().click();
  if ((await presets.first().getAttribute("aria-pressed")) !== "true") fail(`${tag}: the preset did not mark itself`);
  if ((await path.inputValue()) !== RECENT) fail(`${tag}: the preset changed the folder`);
  await shot("preset");
  await dialog.locator(`[data-computer="${STUDIO}"]`).click();
  await until(async () => (await presets.count()) === 0, `${tag}: another computer shows this one's presets`);
  ok(`${tag}: a start's configuration comes back as this computer's preset, folder untouched`);
  await ctx.close();
}

const browser = await launchBrowser(process.env.CHROME_BIN ? { executablePath: process.env.CHROME_BIN } : { channel });
try {
  for (const width of [1440, 390]) for (const theme of ["light", "dark"]) await pass(browser, { theme, width });
} finally {
  await browser.close();
}
console.log("PASS new agent flow");

// @vitest-environment jsdom
// Settings › Models as the owner's hub makes it: 4 computers, 12 launchers, 3 accounts, 2 gateways, 12 kinds of work on two
// setups. While its technical folds are shut nothing on it is an id, an address, a path or a variable.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
});
const panel = vi.hoisted(() => ({ props: null as unknown }));
vi.mock("../../../ui/model-panel/ModelPanel", () => ({ ModelPanel: (p: unknown) => ((panel.props = p), null) }));
const box = vi.hoisted(() => [] as string[]);
vi.mock("../../../lib/outbox", async (original) => ({ ...(await original<typeof import("../../../lib/outbox")>()), prefillPersona: async (text: string) => void box.push(text) }));
vi.mock("../ProviderWizard", () => ({ ProviderWizard: () => null }));
vi.mock("../ProviderImport", () => ({ ProviderImport: () => null }));

import { initI18n, t } from "../../../i18n";
import { loadPages } from "../../../lib/lazy-page";
import { resetMainRecovery } from "../../../lib/main-recovery";
import { resetManagerChoice, setRosterDefault } from "../../../lib/manager-choice";
import type { ModelPurpose } from "../../../lib/model-config";
import { resetModelListsForTests } from "../../../lib/session-models";
import { getState, reset } from "../../../lib/store";
import { shownText, unplain } from "../../../test-support/plain-words";
import type { ModelPanelProps } from "../../../ui/model-panel/ModelPanel";
import { ModelsPage } from "./ModelsPage";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const MACHINES = [["dev", "Devbox", "linux"], ["book", "macbook", "darwin"], ["mini", "Mac mini", "darwin"], ["box", "Devbox 2", "linux"]].map(([id, name, os]) => ({ id, name, os, online: true }));
const ALL = MACHINES.map((m) => m.id), soon = (min: number) => new Date(Date.now() + min * 60_000).toISOString();
const win = (label: string, used_percent: number) => ({ label, window_minutes: 0, used_percent, resets_at: soon(200) });
const account = (id: string, provider: string, launchers: string[], windows: unknown[]) => ({ id, provider, name: `Example ${id}`, local: true, launchers, machines: MACHINES.map((m) => m.name), windows, sampled_at: soon(-1) });
const HARBOR = "http://127.0.0.1:8790", OPUS = ["claude-max", "claude-opus-5-6", "max"], NEON = ["agy", "gemini-4-neon-xhigh", "xhigh"];
const tier = (name: string, [launcher, model, effort]: string[], title?: string) => ({ name, launcher, model, effort, title });
const use = (id: string, kind: string, provider: string, model: string, effort?: string): ModelPurpose => ({ id, name: id, group: "g", kind, category_id: id, revision: 3, override: { provider: `launcher.${provider}`, model }, effective: { provider: `launcher.${provider}`, model, effort }, fields: ["provider", "model", "effort"], provider_ids: ["launcher.codex", "launcher.claude-max", "launcher.claude-harbor"] }) as ModelPurpose;
const models = (list: [string, string, string?][]) => list.map(([id, name, resolved]) => ({ id, name, resolved, efforts: ["low", "high"] }));
const LISTS: Record<string, unknown> = {
  claude: { agent: "claude", models: models([["opus", "Claude Opus", "claude-opus-5-6"], ["haiku", "Claude Haiku", "claude-haiku-5-5"]]) },
  codex: { agent: "codex", models: models([["gpt-6.3-astra", "GPT-6.3-Astra"], ["gpt-6.2-sol", "GPT-6.2-Sol"], ["gpt-6.1-sol", "GPT-6.1-Sol"], ["gpt-6.2-mini", "GPT-6.2-Mini"]]) },
  agy: { agent: "agy", models: models([["gemini-4-neon", "Gemini 4 Neon"], ["gemini-4-flash", "Gemini 4 Flash"]]) },
};
const shape = () => ({
  launchers: [
    { name: "claude", source: "builtin", agent: "claude", machines: ALL }, { name: "claude-max", source: "path", agent: "claude", machines: ALL }, { name: "codex", source: "path", agent: "codex", machines: ALL }, { name: "agy", source: "agy", agent: "agy", machines: ALL },
    { name: "grok", display_name: "Grok", source: "zshrc", agent: "grok", machines: ["mini"] }, { name: "claude-harbor", display_name: "Claude (Harbor)", source: "persona", kind: "launcher", base_url: HARBOR, model: "relay-gpt-6-1-sol" }, { name: "codex-harbor", source: "persona", agent: "codex", base_url: `${HARBOR}/v1`, model: "relay-gpt-6-2-sol-max" },
    { name: "agy-harbor", source: "persona", agent: "agy", base_url: `${HARBOR}/v1`, model: "relay-gpt-6-2-sol" }, { name: "claude-lab", source: "zshrc", agent: "claude", base_url: "https://lab.example.com", model: "deepseek-v4-1-flash", machines: ["dev"] },
    ...["cc_old", "codex-old", "claude-old"].map((name) => ({ name, source: "zshrc", agent: "claude", machines: ["book"], hidden: true })),
  ] as Record<string, unknown>[],
  sync: MACHINES.map((m) => ({ machine: m.id, name: m.name, state: "ok", rc_file: "~/.zshrc" })),
  accounts: [account("a", "claude", ["claude", "claude-max"], [win("5h", 58), win("7d", 37)]), account("b", "codex", ["codex"], [win("5h", 84)]), account("c", "antigravity", ["agy"], [win("5h", 93)])],
  records: [{ machine: "mini", launcher: "grok", state: "failing", kind: "not_logged_in" }] as Record<string, unknown>[],
  purposes: [use("assistant", "launcher", ...(NEON as [string, string, string])), use("agent.new", "launcher", ...(OPUS as [string, string, string])), use("kb", "api", "codex", "gpt-6.2-mini")],
  tiers: [tier("backend", OPUS, "后端"), tier("frontend", OPUS, "前端"), tier("simple", OPUS, "简单任务"), tier("supervisor", OPUS, "督办"), tier("work-dev", NEON, "公司开发"), tier("work-ops", NEON, "公司运维"), tier("mac-automation", NEON, "Mac 自动化"),
    ...["backend", "frontend", "simple"].map((n) => tier(`supervisor-${n}`, OPUS)), ...["work-dev", "work-ops"].map((n) => tier(`supervisor-${n}`, NEON))],
  recovery: { current: { launcher: "agy", model: "gemini-4-neon-xhigh", effort: "xhigh", machine_id: "dev" }, can_revert: false } as Record<string, unknown>,
});
let hub: ReturnType<typeof shape>, writes: [string, string, unknown][], host: HTMLDivElement, root: Root;
const answer = (method: string, path: string, body?: string): unknown => {
  if (method !== "GET") writes.push([method, path, body && JSON.parse(body)]);
  const p = path.split("?")[0];
  if (p === "/launchers") return { launchers: hub.launchers, sync: hub.sync };
  if (p === "/usage/windows") return { accounts: hub.accounts };
  if (p.startsWith("/launchers/health")) return { records: hub.records };
  if (p === "/model-config") return { purposes: hub.purposes, tiers: hub.tiers, providers: hub.launchers.map((l) => ({ ...l, id: `launcher.${l.name}`, name: l.display_name ?? l.name, kind: "launcher" })) };
  if (p.startsWith("/model-config/purposes/")) return { purpose: { ...hub.purposes.find((x) => p.endsWith(x.id)), revision: 4 }, providers: [] };
  if (p === "/assistant/recovery") return hub.recovery;
  if (p === "/assistant/recovery/revert") return { recovery: { ...hub.recovery, probation: null, can_revert: false } };
  if (p.endsWith("/check")) return { check: { ok: true, millis: 900 } };
  const list = /launchers\/([^/]+)\/models$/.exec(p);
  if (list) return LISTS[String(hub.launchers.find((l) => l.name === list[1] && !l.base_url)?.agent)] ?? { agent: "claude", models: [] };
  if (/^\/launchers\/[^/]+$/.test(p)) return { launcher: hub.launchers.find((l) => p.endsWith(`/${l.name}`)) };
  return {};
};
const flush = async () => { for (let i = 0; i < 12; i++) await act(async () => { await new Promise((r) => setTimeout(r, 0)); }); };
const show = async (query = "") => {
  history.replaceState(null, "", `/settings?tab=models${query}`);
  await act(async () => root.render(<ModelsPage purpose={null} onPurpose={() => {}} />));
  await flush();
};
const press = async (el: Element | null | undefined) => { await act(async () => (el as HTMLElement).click()); await flush(); };
const button = (label: string, scope: ParentNode = host) => [...scope.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);
const card = (name: string) => host.querySelector<HTMLElement>(`[data-model-account="${name}"]`)!;
const line = (name: string) => card(name).querySelector("button")!.textContent;
const uses = () => [...host.querySelectorAll<HTMLElement>("[data-model-use]")].map((el) => [el.dataset.modelUse, ...[...el.querySelectorAll("p")].map((p) => p.previousElementSibling?.textContent + " | " + p.textContent)]);

beforeAll(() => loadPages());
beforeEach(async () => {
  await initI18n("zh-Hans");
  localStorage.clear();
  reset();
  resetModelListsForTests();
  setRosterDefault("assistant");
  Object.assign(getState(), { machines: MACHINES, features: [] });
  hub = shape();
  writes = [];
  box.length = 0;
  panel.props = null;
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL, init?: RequestInit) => new Response(JSON.stringify(answer(init?.method ?? "GET", String(input).replace("/api/v1", ""), init?.body as string)))));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(async () => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
  resetMainRecovery();
  resetManagerChoice();
  reset();
  await initI18n("zh-Hans");
});

describe("Settings › Models", () => {
  it("says who uses what, one line for each setup, and what can be used, one card for each account", async () => {
    await show();
    expect(uses()).toEqual([
      ["主对话", "Gemini 4 Neon · 极高 | 和你说话，也跑定时任务"],
      ["干活的 Agent", "Opus 5.6 · 最高 | 后端、前端、简单任务、督办、没指定时也用它", "Gemini 4 Neon · 极高 | 公司开发、公司运维、Mac 自动化"],
      ["后台小活", "GPT-6.2 Mini | 草拟回复、整理交接"],
    ]);
    expect([...host.querySelectorAll<HTMLElement>("[data-model-account]")].map((el) => el.dataset.modelAccount)).toEqual(["Claude", "Codex", "Antigravity", "Harbor", "Lab", "Grok"]);
    expect(line("Claude")).toContain("Opus 5.6、Haiku 5.5");
    expect(line("Codex")).toContain("GPT-6.3 Astra、GPT-6.2 Sol、GPT-6.1 Sol，还有 1 个");
    expect(line("Harbor")).toContain("GPT-6.1 Sol、GPT-6.2 Sol");
    expect(line("Grok")).toContain("没登录");
  });

  it.each(["zh-Hans", "en"])("shows no id, address, path or variable while its technical folds are shut, in %s", async (language) => {
    await initI18n(language);
    for (const tier of hub.tiers) if (tier.title) tier.title = "Some work";
    await show();
    for (const el of host.querySelectorAll<HTMLElement>("[data-model-account] > button")) await press(el);
    expect(host.querySelectorAll("[data-model-account] section").length).toBeGreaterThan(5);
    expect(unplain(shownText(host), MACHINES.map((m) => m.name))).toEqual([]);
    // and they are all there once it is opened
    await press(button(t("settings-models.advanced")));
    expect([...host.querySelectorAll<HTMLElement>("[data-launcher]")]).toHaveLength(12);
    expect(unplain(shownText(host)).length).toBeGreaterThan(5);
  });

  it("says in one line each what is used up, not signed in, not read, or not there at all", async () => {
    hub.accounts[0].windows = [win("5h", 100)];
    hub.records = [{ machine: "mini", launcher: "codex", state: "failing", kind: "not_logged_in" }];
    hub.sync[1].state = "timeout";
    await show();
    expect(line("Claude")).toMatch(/用完了 · .+ 恢复/);
    expect(line("Codex")).toContain("Mac mini 上没登录");
    expect(host.textContent).toContain("没读到 macbook 上有什么，先按上次的显示。");
    await press(button("去登录", card("Codex")));
    expect(card("Codex").querySelector("[data-model-help]")!.textContent).toBe("在 Mac mini 上打开终端，运行下面这条命令，按提示登录。好了以后点「测试一下」。codex");
    act(() => root.unmount());
    root = createRoot(host);
    Object.assign(hub, { launchers: [], tiers: [], purposes: [], records: [] });
    await show();
    expect(host.textContent).toContain(t("settings-models.none"));
  });

  it("names each window of an account's short quota whole: its slot grows with the name, up to a limit", async () => {
    hub.accounts[0].windows = [win("5 小时额度", 58), win("每周额度", 37)];
    await show();
    const names = [...card("Claude").querySelector("button")!.querySelectorAll<HTMLElement>("span.truncate.text-ink-3")].filter((el) => el.textContent?.includes("额度"));
    expect(names.map((el) => el.textContent)).toEqual(["5 小时额度", "每周额度"]);
    // a fixed 40 px cut "每周额度" to "每周…"; the slot is at least 56 px and takes what the name needs up to 80 px
    for (const el of names) expect([el.classList.contains("min-w-14"), el.classList.contains("max-w-20"), el.classList.contains("w-10")]).toEqual([true, true, false]);
  });

  it("tries a card that failed again, and tries an account on each of its computers", async () => {
    hub.records = [{ machine: "mini", launcher: "codex", state: "failing", kind: "timeout" }];
    await show();
    expect(line("Codex")).toContain("Mac mini 上没有回应");
    hub.records = [{ machine: "mini", launcher: "codex", state: "ok" }];
    await press(button("重试", card("Codex")));
    expect(writes).toEqual([["POST", "/launchers/health/check?machine=mini&launcher=codex", undefined]]);
    expect(line("Codex")).toContain("GPT-6.3 Astra");
    await press(card("Codex").querySelector("button"));
    await press(button("测试一下", card("Codex")));
    expect(writes.slice(1).map(([, path]) => path)).toEqual(ALL.map((id) => `/launchers/codex/check?machine=${id}`));
  });

  it("offers the way back while a change of the main chat's model has not proved itself", async () => {
    hub.recovery = { ...hub.recovery, last_known_good: { launcher: "claude-max", model: "claude-opus-5-6", effort: "max", machine_id: "dev", at: soon(-60) }, probation: { key: "k", since: soon(-1) }, can_revert: true };
    await show();
    expect(host.querySelector("[data-main-trial]")!.textContent).toBe("刚换的模型还没答过话 · 换回 Opus 5.6");
    await press(button("换回 Opus 5.6"));
    expect(writes.map(([method, path]) => `${method} ${path}`)).toEqual(["POST /assistant/recovery/revert"]);
    expect(host.querySelector("[data-main-trial]")).toBeNull();
  });

  it("changes the small jobs here, and the Agents' kinds of work through the main chat's box", async () => {
    await show();
    const changes = [...host.querySelectorAll<HTMLButtonElement>("[data-model-use] button")].filter((b) => b.textContent === "更换");
    expect(changes).toHaveLength(4);
    await press(changes[2]);
    expect(box).toEqual(["把公司开发、公司运维、Mac 自动化的模型从 Gemini 4 Neon · 极高 换成："]);
    await press(changes[3]);
    const props = panel.props as ModelPanelProps;
    expect(props.providers.map((p) => p.id)).toEqual(["claude-max", "codex", "claude-harbor"]);
    expect(props.state.current).toMatchObject({ provider: "codex", model: "gpt-6.2-mini" });
    await act(async () => void (await props.onPick({ provider: "claude-max", model: "haiku", effort: "low" })));
    expect(writes).toEqual([["PATCH", "/model-config/purposes/kb", { revision: 3, provider: "launcher.claude-max", model: "haiku", effort: "low" }]]);
  });

  it("opens the card and the technical details of the launcher a link names", async () => {
    await show("&launcher=claude-harbor");
    expect(card("Harbor").querySelector("button")!.getAttribute("aria-expanded")).toBe("true");
    expect(card("Harbor").querySelector('[data-launcher="claude-harbor"]')!.textContent).toContain(HARBOR);
    expect(card("Claude").querySelector("button")!.getAttribute("aria-expanded")).toBe("false");
  });
});

import { beforeAll, describe, expect, it } from "vitest";
import { initI18n } from "../i18n";
import { accountModels, accountNote, accountTrouble, backAt, modelAccounts, ownAddress, quotaLines, signsInAs, type ModelAccount, type PageLauncher } from "./model-accounts";
import type { LauncherHealthRecord } from "./machine-alerts";
import type { UsageAccount } from "./usage-windows";

// The owner's shape: 4 computers, 12 launchers, 3 accounts, 2 gateways.
type L = PageLauncher & { machines?: string[] };
const ALL = ["dev", "book", "mini", "box"], NAMES: Record<string, string> = { dev: "Devbox", book: "macbook", mini: "Mac mini", box: "Devbox 2" };
const NOW = new Date("2026-12-24T15:30:00").getTime(), at = (min: number) => new Date(NOW + min * 60_000).toISOString();
const window = (label: string, used_percent: number, min: number, model?: string) => ({ label, window_minutes: 0, used_percent, resets_at: at(min), ...(model && { model }) });
const account = (id: string, provider: string, launchers: string[], machines: string[], windows: UsageAccount["windows"]): UsageAccount => ({ id, provider, name: `Example ${id}`, local: true, launchers, machines, windows, sampled_at: at(-1) });
const usage = [
  account("claude-max", "claude", ["claude", "claude-max"], Object.values(NAMES), [window("7d", 37, 5000), window("5h", 58, 50), window("7d", 62, 5000, "Opus")]),
  account("codex-pro", "codex", ["codex"], ["Devbox", "Mac mini"], [window("5h", 84, 95), window("7d", 41, 7000)]),
  account("agy-ultra", "antigravity", ["agy"], ["Devbox", "Mac mini"], [window("5h", 93, 22)]),
];
const HARBOR = "http://127.0.0.1:8790";
const launchers: L[] = [
  { name: "claude", source: "builtin", agent: "claude", machines: ALL }, { name: "claude-max", source: "path", agent: "claude", machines: ALL }, { name: "codex", source: "path", agent: "codex", machines: ["dev", "mini"] },
  { name: "agy", source: "agy", agent: "agy", display_name: "Antigravity", machines: ["dev", "mini"] }, { name: "grok", source: "zshrc", agent: "grok", display_name: "Grok", machines: ["mini"] },
  { name: "claude-harbor", display_name: "Claude (Harbor)", source: "persona", kind: "launcher", base_url: HARBOR, model: "relay-gpt-6-1-sol" }, { name: "codex-harbor", display_name: "Codex (Harbor)", source: "persona", agent: "codex", base_url: `${HARBOR}/v1`, model: "relay-gpt-6-2-sol-max" },
  { name: "agy-harbor", source: "persona", agent: "agy", base_url: `${HARBOR}/v1`, model: "relay-gpt-6-2-sol" }, { name: "claude-lab", source: "zshrc", agent: "claude", base_url: "https://lab.example.com/api", model: "deepseek-v4-1-flash", machines: ["dev"] },
  { name: "claude-old", source: "zshrc", agent: "claude", base_url: "https://old.example.com", machines: ["book"], hidden: true }, { name: "cc", source: "zshrc", agent: "claude", machines: ["book"], hidden: true }, { name: "codex-old", source: "zshrc", agent: "codex", machines: ["book"], hidden: true },
];
const IN_USE = new Set(["claude-max", "agy", "codex"]);
const group = (over: { launchers?: L[]; usage?: UsageAccount[]; inUse?: ReadonlySet<string> } = {}) => modelAccounts<L>({ launchers, usage, inUse: IN_USE, machinesOf: (l) => l.machines ?? (l.source === "persona" ? ALL : []), nameOf: (id) => NAMES[id], ...over });
const members = (a: ModelAccount<L>) => a.members.map((m) => m.launcher.name);

beforeAll(() => initI18n("zh-Hans"));

describe("launchers by what they sign in to", () => {
  it("is one card for an account, whatever number of computers and commands, and one for a gateway", () => {
    const got = group();
    expect(got.map((a) => a.name)).toEqual(["Claude", "Codex", "Antigravity", "Harbor", "Lab", "Grok"]);
    expect(got.map(members)).toEqual([["claude-max", "claude"], ["codex"], ["agy"], ["claude-harbor", "codex-harbor", "agy-harbor"], ["claude-lab"], ["grok"]]);
    expect(got.map((a) => a.usage?.id)).toEqual(["claude-max", "codex-pro", "agy-ultra", undefined, undefined, undefined]);
  });

  it("tells two accounts of one maker apart by the computers they were read on, and names them by their own names", () => {
    const work = account("claude-work", "claude", [], ["Mac mini"], [window("5h", 5, 60)]), own = { ...usage[0], launchers: [], machines: ["Devbox", "macbook"] };
    const got = group({ usage: [own, work], launchers: launchers.slice(0, 2) });
    expect(got.map((a) => [a.name, a.members.map((m) => m.machines)])).toEqual([["Example claude-max", [["dev", "book"], ["dev", "book"]]], ["Example claude-work", [["mini"], ["mini"]]], ["Claude", [["box"], ["box"]]]]);
  });

  it("keeps a hidden one off, unless something runs on it", () => {
    expect(group({ inUse: new Set(["claude-old"]) }).map((a) => a.name)).toContain("Old");
    expect(group().flatMap(members)).not.toContain("claude-old");
  });

  it("knows whom a command signs in as", () => {
    expect([signsInAs("claude-max", "claude", usage), signsInAs("claude", "claude", usage), signsInAs("claude-harbor", "claude", usage)]).toEqual(["claude-max", "claude-max", "claude-harbor"]);
    expect(signsInAs("claude", "claude", [{ ...usage[0], launchers: undefined }])).toBe("claude-max");
  });
});

describe("what a card says", () => {
  const card = (name: string) => group().find((a) => a.name === name)!;
  it("names its models: a gateway's of every launcher, a maker's of one", () => {
    expect(accountModels(card("Harbor"), () => undefined, ["GPT-6.1 Sol", "GPT-6.2 Sol"])).toEqual(["GPT-6.1 Sol", "GPT-6.2 Sol"]);
    const list = { agent: "claude", models: [{ id: "default", name: "Default", resolved: "claude-opus-5-6", default: true }, { id: "opus", name: "Claude Opus", resolved: "claude-opus-5-6" }, { id: "haiku", name: "Claude Haiku", resolved: "claude-haiku-5-5" }] };
    expect(accountModels(card("Claude"), () => list, [])).toEqual(["Opus 5.6", "Haiku 5.5"]);
    expect(accountModels(card("Claude"), () => ({ ...list, locked: "--model" }), [])).toEqual(["Opus 5.6"]);
    expect(accountModels(card("Grok"), () => undefined, [])).toEqual([]);
  });

  it("says its windows, the shortest first and one model's own last, and when each is back", () => {
    expect(quotaLines(usage[0], undefined, NOW)).toEqual([{ name: "5 小时", used: 58, back: "16:20" }, { name: "7 天", used: 37, back: "周一 02:50" }, { name: "7 天", model: "Opus", used: 62, back: "周一 02:50" }]);
    expect(quotaLines(undefined, { quota: { gateway: "g", budget: [{ label: "5h", used_ratio: .5, resets_at: at(30) }] } }, NOW)).toEqual([{ name: "5 小时", used: 50, back: "16:00" }]);
    expect(backAt(at(-1), NOW)).toBeUndefined();
  });

  it("says how one comes to a gateway in place of a quota", () => {
    expect([accountNote(card("Harbor"), { quota: { gateway: "harbor" } }), accountNote(card("Harbor"), undefined), accountNote(card("Lab"), undefined), accountNote(card("Claude"), undefined)]).toEqual(["自己搭的，不限额度", "自己搭的", "用 Key 接入", ""]);
    expect(["127.0.0.1:8790", [10, 1, 2, 3].join("."), "relay.local", "box", "lab.example.com"].map(ownAddress)).toEqual([true, true, true, true, false]);
  });

  const trouble = (name: string, records: Partial<LauncherHealthRecord>[], used = 50) => accountTrouble(card(name), {
    quota: [{ name: "5 小时", used, back: "16:20" }], records: records.map((r) => ({ machine: "mini", launcher: "", state: "failing", ...r })), inUse: IN_USE, online: (id) => id !== "box", nameOf: (id) => NAMES[id], now: NOW,
  });
  it("says the one thing that is wrong and what to do, and names a computer only where the others do well", () => {
    expect(trouble("Claude", [])).toBeUndefined();
    expect(trouble("Claude", [], 100)).toEqual({ text: "用完了 · 16:20 恢复" });
    expect(trouble("Claude", [{ launcher: "claude-max", kind: "not_logged_in" }])).toEqual({ text: "Mac mini 上没登录", remedy: "login", launcher: "claude-max", machine: "mini" });
    expect(trouble("Grok", [{ launcher: "grok", kind: "not_logged_in" }])).toMatchObject({ text: "没登录", remedy: "login" });
    expect(trouble("Harbor", ["dev", "book", "mini"].flatMap((machine) => ["claude-harbor", "codex-harbor", "agy-harbor"].map((launcher) => ({ machine, launcher, kind: "auth" }))))).toMatchObject({ text: "Key 不能用了", remedy: "key" });
    // a command nobody uses fails, the one in use does not
    expect(trouble("Claude", [{ launcher: "claude", kind: "not_logged_in" }])).toBeUndefined();
    expect(trouble("Codex", [{ launcher: "codex", kind: "timeout" }])).toMatchObject({ text: "Mac mini 上没有回应", remedy: "retry" });
  });
});

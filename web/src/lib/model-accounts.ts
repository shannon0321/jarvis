// What one signs in to, once: every launcher of every computer by the account or the gateway behind it, how much of it is
// left, and the one thing that is wrong with it. In words a person has; an id, an address or a path is only for technical
// details. Pure, and of no page: Settings › Models draws a card for each.
import { formatDate, formatList, t } from "../i18n";
import { agentId, agentName, isMarked, markId } from "./agent-kind";
import type { LauncherModels } from "./launcher-models";
import { launcherFailing, type LauncherHealthRecord } from "./machine-alerts";
import { offeredModels, plainModel } from "./plain-model";
import { hostOf } from "./providers";
import { quotaUnlimited, weeklyQuota, type LauncherQuotaAnswer } from "./quota";
import { balanceText } from "./usage-balance";
import { liveAccounts, usageProvider, windowMinutes, type UsageAccount } from "./usage-windows";

/** An entry of GET /launchers, as far as the cards read it. */
export interface PageLauncher {
  name: string;
  display_name?: string;
  source: string;
  kind?: string;
  agent?: string;
  base_url?: string;
  model?: string;
  /** Saved with a provider that Persona keeps. */
  models?: { id: string; name?: string }[];
  hidden?: boolean;
}

export interface AccountMember<L extends PageLauncher> {
  launcher: L;
  /** The computers it signs in there on, by id. */
  machines: string[];
}

/** What one signs in to, once: an account of a maker, or a gateway or a key of one's own. */
export interface ModelAccount<L extends PageLauncher = PageLauncher> {
  key: string;
  name: string;
  /** The maker's program ("" for a gateway, which is no maker's). */
  engine: string;
  engineLabel?: string;
  /** The host requests go to, when that is not the maker; "" at the maker's. */
  gateway: string;
  /** Who signs in there, what is in use first. */
  members: AccountMember<L>[];
  usage?: UsageAccount;
}

const title = (l: PageLauncher) => l.display_name?.trim() ?? "";
const isProgram = (word: string) => isMarked(markId(word));
const makerOf = (raw: string, label?: string) => markId(raw, label);

/** Whose program it is, for people: by the name the app gives the program, without what kind of program it is. */
const makerName = (engine: string, label?: string) => agentName(engine, label).replace(/\s+(?:CLI|Code)$/i, "");

/** What a gateway's launcher was called, without the program's name in it: "Claude (Harbor)" and `codex-harbor` are Harbor. */
function givenName(l: PageLauncher): string {
  const shown = title(l);
  const both = /^(.+?)\s*[(（]([^()（）]+)[)）]$/u.exec(shown);
  if (both) return isProgram(both[1]) ? both[2].trim() : isProgram(both[2]) ? both[1].trim() : shown;
  if (shown) return shown;
  const words = l.name.split(/[-_]+/).filter(Boolean), own = words.filter((word) => !isProgram(word));
  return (own.length ? own : words).map((word) => word[0].toUpperCase() + word.slice(1)).join(" ");
}

function commonest(names: string[]): string {
  const count = new Map<string, number>();
  for (const name of names) count.set(name, (count.get(name) ?? 0) + 1);
  return [...count].reduce((best, next) => (next[1] > best[1] ? next : best))[0];
}

const MAKERS = ["claude", "codex", "agy"];

export interface AccountsInput<L extends PageLauncher> {
  launchers: readonly L[];
  usage: readonly UsageAccount[];
  /** Launchers something runs on now: a hidden one still counts, and they lead. */
  inUse: ReadonlySet<string>;
  /** The computers a launcher is on, by id. */
  machinesOf: (l: L) => string[];
  /** A computer's name, as the usage accounts name them. */
  nameOf: (machine: string) => string;
}

/** The launchers by what they sign in to. A usage account names the commands that reported it; one read from a program's own
 *  files names none and is its maker's. Two accounts of one maker are told apart by the computers they were read on, and
 *  what belongs to neither stays apart rather than being guessed. */
export function modelAccounts<L extends PageLauncher>({ launchers, usage, inUse, machinesOf, nameOf }: AccountsInput<L>): ModelAccount<L>[] {
  const out = new Map<string, ModelAccount<L>>();
  const join = (key: string, launcher: L, machines: string[], fresh: Pick<ModelAccount<L>, "engine" | "engineLabel" | "gateway" | "usage">) => {
    const account = out.get(key) ?? { key, name: "", members: [], ...fresh };
    out.set(key, account);
    account.members.push({ launcher, machines });
  };
  const signedIn = usage.filter((a) => a.local || a.launchers?.length);
  for (const l of launchers) {
    if (l.hidden && !inUse.has(l.name)) continue;
    const machines = machinesOf(l), address = l.base_url?.trim() ?? "";
    if (address || l.kind === "api") {
      const gateway = hostOf(address) || address || l.name;
      join(`gateway\n${gateway.toLowerCase()}`, l, machines, { engine: "", gateway, usage: signedIn.find((a) => a.launchers?.includes(l.name)) });
      continue;
    }
    const engine = agentId(l.agent), maker = makerOf(engine, title(l));
    const label = title(l) || undefined;
    const theirs = signedIn.filter((a) => makerOf(usageProvider(a.provider)) === maker);
    const named = theirs.filter((a) => a.launchers?.includes(l.name));
    const may = named.length ? named : theirs.length === 1 ? theirs : theirs.filter((a) => !a.launchers?.length);
    const at = (a: UsageAccount, on: string[]) => join(`account\n${a.id}`, l, on, { engine, engineLabel: label, gateway: "", usage: a });
    if (may.length === 1) {
      at(may[0], machines);
      continue;
    }
    let left = machines;
    for (const a of may) {
      const here = left.filter((m) => a.machines?.includes(nameOf(m)));
      if (here.length) at(a, here);
      left = left.filter((m) => !here.includes(m));
    }
    if (left.length || !machines.length) join(`maker\n${maker}`, l, left, { engine, engineLabel: label, gateway: "" });
  }
  const accounts = [...out.values()];
  const used = (a: ModelAccount<L>) => a.members.some((m) => inUse.has(m.launcher.name));
  for (const a of accounts) {
    a.members.sort((x, y) => Number(inUse.has(y.launcher.name)) - Number(inUse.has(x.launcher.name)) || y.machines.length - x.machines.length);
    a.usage ??= a.gateway ? signedIn.find((u) => a.members.some((m) => u.launchers?.includes(m.launcher.name))) : undefined;
    a.name = a.gateway ? commonest(a.members.map((m) => givenName(m.launcher))) : makerName(a.engine, a.engineLabel);
  }
  // two of one maker are called what their accounts are, and by their computers where that says the same
  const makers = accounts.filter((a) => !a.gateway && a.usage), names = makers.map((a) => a.name);
  const own = makers.map((a, i) => (names.indexOf(a.name) === names.lastIndexOf(names[i]) ? a.name : a.usage!.name.trim() || a.name));
  makers.forEach((a, i) => {
    a.name = own.indexOf(own[i]) === own.lastIndexOf(own[i]) ? own[i] : `${own[i]} · ${formatList(a.usage!.machines ?? [], { type: "conjunction", style: "narrow" })}`;
  });
  const place = (a: ModelAccount<L>) => (used(a) || a.usage ? 0 : a.gateway ? 1 : 2);
  const maker = (a: ModelAccount<L>) => (a.gateway ? MAKERS.length : (MAKERS.indexOf(makerOf(a.engine, a.engineLabel)) + MAKERS.length + 1) % (MAKERS.length + 1));
  return accounts.sort((a, b) => place(a) - place(b) || maker(a) - maker(b) || Number(!a.usage) - Number(!b.usage) || a.name.localeCompare(b.name));
}

/** Whom a launcher signs in as, by what the usage says: an account's id, else the launcher itself. */
export function signsInAs(launcher: string, engine: string, usage: readonly UsageAccount[]): string {
  const named = usage.filter((a) => a.launchers?.includes(launcher));
  const may = named.length || launcher !== engine ? named : usage.filter((a) => a.local && !a.launchers?.length && markId(usageProvider(a.provider)) === markId(engine));
  return may.length === 1 ? may[0].id : launcher;
}

/** The computers of an account, each once. */
export const accountMachines = (a: Pick<ModelAccount, "members">): string[] => [...new Set(a.members.flatMap((m) => m.machines))];

/** The models of an account by name. A maker's list is one, whichever command reads it; each launcher of a gateway asks for
 *  models of its own. `listOf`: a launcher's list as read, undefined until it was. */
export function accountModels<L extends PageLauncher>(a: ModelAccount<L>, listOf: (l: L) => LauncherModels | null | undefined, known: readonly string[]): string[] {
  const out = new Set<string>();
  for (const { launcher: l } of a.gateway ? a.members : a.members.slice(0, 1)) {
    const list = listOf(l), saved = { agent: "", models: (l.models ?? []).map((m) => ({ id: m.id, name: m.name || m.id })) };
    const offered = list?.locked ? [] : offeredModels(list?.models.length ? list : saved, known);
    for (const name of offered.length ? offered : [plainModel(l.model || "default", list, known)]) if (name) out.add(name);
  }
  return [...out];
}

/** A gateway on this computer or in one's own network was set up by hand; any other is somebody's service, paid by key. */
export function ownAddress(host: string): boolean {
  const name = host.replace(/:\d+$/, "").replace(/^\[|\]$/g, "").toLowerCase();
  return !name.includes(".") || /^(?:127|10)\.|^192\.168\.|^172\.(?:1[6-9]|2\d|3[01])\.|\.(?:local|lan|internal|home)$/.test(name);
}

// ── how much is left ────────────────────────────────────

/** One window of an account's quota: "5 hours", 58, "16:20". */
export interface QuotaLine {
  name: string;
  /** The one model it counts, for an allowance kept beside the account's own. */
  model?: string;
  used: number;
  back?: string;
}

/** When something is there again: the time today, the weekday within a week, else the date. */
export function backAt(iso: string | undefined, now: number): string | undefined {
  const at = iso ? Date.parse(iso) : NaN;
  if (!Number.isFinite(at) || at <= now) return undefined;
  const time = { hour: "2-digit", minute: "2-digit", hour12: false } as const;
  if (new Date(at).toDateString() === new Date(now).toDateString()) return formatDate(at, time);
  return at - now < 7 * 24 * 3600_000 ? `${formatDate(at, { weekday: "short" })} ${formatDate(at, time)}` : formatDate(at, { month: "short", day: "numeric" });
}

/** "5 hours", "7 days": a window by its length, else as its source calls it. */
function windowName(w: Pick<UsageAccount["windows"][number], "label" | "window_minutes">): string {
  const minutes = windowMinutes(w);
  if (minutes && minutes % 1440 === 0) return t("usage.days", { d: minutes / 1440 });
  return minutes && minutes % 60 === 0 ? t("usage.hours", { h: minutes / 60 }) : w.label;
}

const within = (percent: number) => Math.min(100, Math.max(0, percent));

/** What is left of an account: its windows, shortest first, one model's own allowance after them; a gateway's budget where it
 *  tells one. */
export function quotaLines(usage: UsageAccount | undefined, gateway: LauncherQuotaAnswer | undefined, now: number): QuotaLine[] {
  const live = usage && liveAccounts([usage], now)[0];
  if (live?.windows.length) {
    return [...live.windows].sort((a, b) => Number(!!a.model) - Number(!!b.model) || windowMinutes(a) - windowMinutes(b))
      .map((w) => ({ name: windowName(w), ...(w.model ? { model: w.model } : {}), used: within(w.used_percent), back: backAt(w.resets_at, now) }));
  }
  const budget = gateway?.quota?.budget?.length ? gateway.quota.budget : [weeklyQuota(gateway)?.window].filter((w) => w !== undefined);
  return budget.flatMap((w) => {
    const used = w.exhausted ? 1 : w.used_ratio ?? (w.used !== undefined && w.limit ? w.used / w.limit : undefined);
    return used === undefined ? [] : [{ name: windowName({ label: w.label, window_minutes: 0 }), used: within(used * 100), back: backAt(w.resets_at, now) }];
  });
}

/** What is said in place of a quota: a prepaid balance, or how one comes to a gateway's models. */
export function accountNote(a: Pick<ModelAccount, "gateway" | "usage">, gateway: LauncherQuotaAnswer | undefined): string {
  if (a.usage?.balance) return t("settings-models.balance", { amount: balanceText(a.usage.balance) });
  if (!a.gateway) return "";
  const own = ownAddress(a.gateway), free = Boolean(gateway?.quota && quotaUnlimited(gateway.quota));
  return own ? t(free ? "settings-models.own_unlimited" : "settings-models.own") : t(free ? "settings-models.by_key_unlimited" : "settings-models.by_key");
}

// ── is there something to do ────────────────────────────

/** What a person can do about it: sign in again, give another key, have it tried again. Nothing, but wait, for a quota. */
export type Remedy = "login" | "key" | "retry";

export interface Trouble {
  text: string;
  remedy?: Remedy;
  /** Where it is, for the remedy. */
  launcher?: string;
  machine?: string;
}

/** The kinds of a failed check, worst first, and what to do about each. */
const REASONS: [RegExp, string, Remedy][] = [
  [/^(?:not_logged_in|onboarding|launcher_profile_auth)$/, "settings-models.trouble_login", "login"],
  [/^auth$/, "settings-models.trouble_key", "key"],
  [/^launcher_binary_missing$/, "settings-models.trouble_missing", "retry"],
  [/^cli_outdated$/, "settings-models.trouble_outdated", "retry"],
  [/^model_route$/, "settings-models.trouble_model", "retry"],
  [/^(?:timeout|upstream|launcher_proxy)$/, "settings-models.trouble_silent", "retry"],
  [/./, "settings-models.trouble_other", "retry"],
];

/** The one thing wrong with an account, or none. It is about what runs on it now, or about all it has when nothing does:
 *  a command nobody uses and nobody signed in with is no news. A computer is named only where the others do well. */
export function accountTrouble<L extends PageLauncher>(a: ModelAccount<L>, o: {
  quota: readonly QuotaLine[];
  records: readonly LauncherHealthRecord[];
  inUse: ReadonlySet<string>;
  online: (machine: string) => boolean;
  nameOf: (machine: string) => string;
  now: number;
}): Trouble | undefined {
  const empty = o.quota.filter((q) => !q.model && q.used >= 100);
  const usedUp = (back?: string): Trouble => ({ text: back ? t("settings-models.used_up_until", { time: back }) : t("settings-models.used_up") });
  if (empty.length) return usedUp(empty.at(-1)!.back);
  const members = a.members.some((m) => o.inUse.has(m.launcher.name)) ? a.members.filter((m) => o.inUse.has(m.launcher.name)) : a.members;
  const machines = [...new Set(members.flatMap((m) => m.machines))].filter(o.online);
  const failed: LauncherHealthRecord[] = [];
  for (const machine of machines) {
    const here = members.filter((m) => m.machines.includes(machine)).map((m) => o.records.find((r) => r.machine === machine && r.launcher === m.launcher.name));
    if (here.length && here.every((r) => r && launcherFailing(r))) failed.push(here[0]!);
  }
  if (!failed.length) return undefined;
  const spent = failed.filter((r) => r.kind === "usage_limit");
  if (spent.length === machines.length) return usedUp(backAt(spent[0].resets_at, o.now));
  const other = failed.filter((r) => r.kind !== "usage_limit");
  if (!other.length) return undefined;
  const [, key, remedy] = REASONS.find(([kind]) => other.some((r) => kind.test(r.kind || "other")))!;
  const same = other.filter((r) => REASONS.find(([kind]) => kind.test(r.kind || "other"))![1] === key);
  const reason = t(key);
  const text = same.length === machines.length ? reason
    : t("settings-models.on_machines", { machines: formatList(same.map((r) => o.nameOf(r.machine)), { type: "conjunction", style: "narrow" }), reason });
  return { text, remedy, launcher: same[0].launcher, machine: same[0].machine };
}

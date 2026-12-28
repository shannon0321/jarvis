// What the open palette lists (palette.ts is its state): the app's commands and their filter, terminal panes, places to go
// to, and the order of its groups. Pure, and loaded with the palette.
import type { ReactNode } from "react";
import { t } from "../i18n";
import { chordParts, SCOPE_LABEL, SHORTCUTS, DIGITS, type Platform } from "./shortcuts";
import type { Route } from "./router";
import type { Tab } from "./settings-href";
import type { AgentState } from "./types";
import type { PaneState, TermSpace } from "./terminals";
import type { AgentSurface } from "./agent-kind";
import type { IconName } from "../ui/icons";
import type { PaletteCommand } from "./palette";

export interface AppCommandInput {
  /** Which commands have a handler here (shortcuts.ts handlerOf). */
  available: (id: string) => boolean;
  run: (id: string, digit?: number) => void;
  /** The machines, in the order ⌘1–9 counts them. */
  machines: { id: string; name: string }[];
  /** Commands that have no shortcut ("New agent…"). */
  extra?: PaletteCommand[];
  platform?: Platform;
}

/** The registered commands with their chords, grouped by where they work; the machine command becomes one per machine. */
export function appCommands(input: AppCommandInput): PaletteCommand[] {
  const out: PaletteCommand[] = [];
  for (const def of SHORTCUTS) {
    if (!input.available(def.id)) continue;
    const chord = def.chord;
    const section = SCOPE_LABEL[def.scope];
    if (chord.endsWith(`+${DIGITS}`)) {
      input.machines.slice(0, 9).forEach((m, i) => {
        out.push({ id: `app:${def.id}:${i + 1}`, title: t("lib-palette.switch_machine", { name: m.name }), section, icon: def.icon, chord: chord.replace(DIGITS, String(i + 1)), keywords: t("lib-palette.machine_keywords"), run: () => input.run(def.id, i + 1) });
      });
      continue;
    }
    out.push({ id: `app:${def.id}`, title: def.label, section, icon: def.icon, chord, run: () => input.run(def.id) });
  }
  return [...out, ...(input.extra ?? [])];
}

/** The keycaps of a command's chord ([] without one). */
export const commandKeys = (c: Pick<PaletteCommand, "chord">, platform?: Platform): string[] => (c.chord ? chordParts(c.chord, platform) : []);

/** Shared name/metadata matching for commands and immediate chat previews. Query is already lowercased. */
export function matchPaletteWords(title: string, query: string, context: string): number {
  if (!query) return 1;
  const name = title.toLowerCase();
  if (name.startsWith(query)) return 100;
  if (name.includes(query)) return 80;
  const hay = context.toLowerCase();
  return query.split(/\s+/).every((word) => name.includes(word) || hay.includes(word)) ? 40 : 0;
}

/** The commands that match what is typed after `>`, the best first (the order they came in otherwise); all of them when nothing is typed. */
export function filterCommands(commands: readonly PaletteCommand[], text: string): PaletteCommand[] {
  const query = text.trim().toLowerCase().replace(/\s+/g, " ");
  if (!query) return [...commands];
  return commands
    .map((c, i) => ({ c, i, s: matchPaletteWords(c.title, query, [c.section, c.keywords, c.id].join(" ")) }))
    .filter((x) => x.s > 0)
    .sort((a, b) => b.s - a.s || a.i - b.i)
    .map((x) => x.c);
}

// ── terminal panes ───────────────────────────────────────

/** One machine's terminal tree (lib/terminals.ts), and the agent sessions it already lists as conversations. */
export interface MachinePanes {
  mid: string;
  machine: string;
  spaces: readonly TermSpace[];
  /** Session ids of the machine: an agent pane that is one of them is found as a conversation, not twice. */
  sessionIds: ReadonlySet<string>;
}

export interface TerminalHit {
  key: string;
  mid: string;
  /** The id the terminal opens by (an agent session's id, or "pane:<pane>"). */
  id: string;
  title: string;
  /** The place and what runs: machine › workspace › tab. */
  trail: string;
  detail: string;
  /** The agent in the pane ("" for a plain shell), and the client it runs in. */
  agent: string;
  surface?: AgentSurface;
  state: PaneState;
  to: Route;
  score: number;
}

/** How many panes a jump lists with nothing typed (a long list of shells would bury the conversations). */
export const IDLE_PANES = 8;

/** The terminal panes ⌘K finds: those whose row or surroundings hold every word typed. Nothing typed: the first few. */
export function terminalHits(machines: readonly MachinePanes[], query: string): TerminalHit[] {
  const words = query.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const out: TerminalHit[] = [];
  const seen = new Set<string>();
  for (const m of machines) {
    for (const sp of m.spaces) {
      for (const tab of sp.tabs) {
        for (const p of tab.panes) {
          const key = `p:${m.mid}/${p.id}`;
          if (m.sessionIds.has(p.id) || seen.has(key)) continue;
          let s = 0.5;
          if (words.length) {
            const title = p.title.toLowerCase();
            const joined = words.join(" ");
            s = title.startsWith(joined) ? 90 : title.includes(joined) ? 70 : words.every((w) => `${p.haystack} ${m.machine.toLowerCase()}`.includes(w)) ? 35 : 0;
            if (!s) continue;
          }
          seen.add(key);
          out.push({
            key,
            mid: m.mid,
            id: p.id,
            title: p.title,
            trail: [m.machine, sp.label, tab.label === sp.label ? "" : tab.label].filter(Boolean).join(" › "),
            detail: p.detail,
            agent: p.agent,
            surface: p.surface,
            state: p.state,
            to: { name: "terminal", mid: m.mid, id: p.id },
            score: s,
          });
        }
      }
    }
  }
  out.sort((a, b) => b.score - a.score);
  return words.length ? out : out.slice(0, IDLE_PANES);
}

// ── "Go to" (the Mac's quick open, MacQuickOpen) ──────────

/** Mac's match: the title starting with what is typed, then holding it, then every word somewhere; 1 with nothing typed. */
function textScore(title: string, hay: readonly (string | undefined)[], text: string): number {
  const q = text.trim().toLowerCase();
  if (!q) return 1;
  const ti = title.toLowerCase();
  if (ti.startsWith(q)) return 100;
  if (ti.includes(q)) return 80;
  const all = [...hay, title].filter(Boolean).join(" ").toLowerCase();
  const words = q.split(/\s+/).filter(Boolean);
  return words.length && words.every((w) => all.includes(w)) ? 40 : 0;
}

/** A page ⌘K goes to: the sidebar's entries (NavPage) and Settings' own pages, with the other words they answer to. */
export interface PlaceInput {
  key: string;
  title: string;
  icon: IconName;
  to: Route | string;
  /** More words that find it, space-separated (outbox send queue…). */
  words?: string;
  /** What it is called, in either language: typed whole, it goes above everything that only holds the words. */
  names?: readonly string[];
  /** The page it is part of, said at the row's end. */
  within?: string;
  /** Drawn in place of the icon: whom a chat with a colleague is with. */
  picture?: ReactNode;
}

/** Settings' pages, listed only once something is typed: what each is called and the other words that find it. */
export const SETTINGS_WORDS: Readonly<Record<Tab, { names: readonly string[]; words: string }>> = {
  names: { names: ["names", "name", "名字"], words: "assistant profile avatar face photo 助手 头像 形象 照片" }, // i18n-ignore
  general: { names: ["general", "通用"], words: "appearance language theme 外观 语言 主题" }, // i18n-ignore
  notifications: { names: ["notifications", "通知"], words: "notification sound 提示音" }, // i18n-ignore
  models: { names: ["models", "model", "模型"], words: "provider quota 额度" }, // i18n-ignore
  devices: { names: ["devices", "设备"], words: "phone browser 手机 浏览器" }, // i18n-ignore
  rules: { names: ["rules", "规矩"], words: "rule 规则" }, // i18n-ignore
  wiring: { names: ["capabilities", "wiring", "hooks", "能力与流转", "钩子"], words: "mcp tools 能力 流转 工具 记录" }, // i18n-ignore
  connections: { names: ["external assistants", "connections", "外部助手"], words: "a2a 连接" }, // i18n-ignore
};

export interface PlaceHit {
  key: string;
  place: PlaceInput;
  score: number;
}

/** A page asked for by its whole name: above a title that only starts with what is typed (100), in a tier of its own. */
const NAMED = 120;

/** The pages whose name or words match, in the sidebar's order (all of them with nothing typed); one asked for by name first. */
export function placeHits(places: readonly PlaceInput[], text: string): PlaceHit[] {
  const asked = text.trim().toLowerCase().replace(/\s+/g, " ");
  return places.flatMap((p) => {
    const named = p.names && [p.title.toLowerCase(), ...p.names].includes(asked);
    const score = named ? NAMED : textScore(p.title, [...(p.names ?? []), ...(p.words ?? "").split(/\s+/)], text);
    return score ? [{ key: `p:${p.key}`, place: p, score }] : [];
  }).sort((a, b) => Number(b.score === NAMED) - Number(a.score === NAMED));
}

/** Of Agents that match equally well, the one waiting for the owner goes first, then the one at work. */
export const urgency = (state: AgentState): number => (state === "needs_you" ? 0 : state === "working" ? 1 : 2);

/** The groups in their order, empty ones dropped, unless a later group has a better kind of match (typing "Settings" puts "Go to"
 *  above a conversation that merely mentions it): by the best score's tier (score / 20), ties in the order given. */
export function orderGroups<T extends { score: number }>(groups: readonly (readonly T[])[]): T[][] {
  const tier = (g: readonly T[]) => Math.floor(Math.max(...g.map((x) => x.score)) / 20);
  return groups
    .map((g, i) => ({ g, i }))
    .filter((x) => x.g.length > 0)
    .sort((a, b) => tier(b.g) - tier(a.g) || a.i - b.i)
    .map((x) => [...x.g]);
}

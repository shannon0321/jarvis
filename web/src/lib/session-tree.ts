// A computer's Agents the way its host arranges them: space → tab (a slot) → panes. A Session is one Agent's pane; the sessions of
// one slot are that tab's panes. When the tab's first pane is an Agent, the hub folds the others under it as its workers
// (lib/team.ts, #5180), so a tab here has several panes only when they are peers. A space the host nests under another
// (`parent_space_id`) stands inside it; when the parent has no live Agent the child stays at the top (#2073).
import { stateOf } from "./format";
import type { Route, SessionView } from "./router";
import { isAgentListRow, sessionListState } from "./session-list-state";
import type { AgentState, Machine, Session } from "./types";

// AGENTS/protocol/agent-states.md "Unified states": what a folded row shows for everything under it, and which pane a tab opens on.
const URGENCY: AgentState[] = ["needs_you", "working", "unread", "idle", "unknown", "offline"];

const urgency = (s: Session) => URGENCY.indexOf(stateOf(s));

/** The most urgent of `list` (needs you > working > unread > seen); the first in order among equals. */
export function mostUrgent(list: readonly Session[]): Session | undefined {
  return list.reduce<Session | undefined>((best, s) => (!best || urgency(s) < urgency(best) ? s : best), undefined);
}

// herdr counts its panes up in base 36 ("w4R:pW", "w4R:p2E", "w4R:p3A"): the order they were opened in. Another host's
// ids that end in a decimal number ("tmux:%11") are ordered by it; ids without a trailing number carry no order and go last.
function paneNumber(s: Session): number {
  const herdr = s.pane_id?.match(/:p([0-9A-Za-z]+)$/);
  if (herdr) {
    const n = parseInt(herdr[1]!, 36);
    if (Number.isFinite(n)) return n;
  }
  const numbered = s.pane_id?.match(/(\d+)$/);
  return numbered ? Number(numbered[1]) : Number.MAX_SAFE_INTEGER;
}

const placeOf = (s: Session) => s.pane_index ?? Number.MAX_SAFE_INTEGER;

/** A tab's panes in their order: their place in the tab's layout (`pane_index`, #2320; panes without one after), then
 *  the order herdr opened them in (the number in the pane id), then the session id. */
export function paneOrder(a: Session, b: Session): number {
  return placeOf(a) - placeOf(b) || paneNumber(a) - paneNumber(b) || a.session_id.localeCompare(b.session_id);
}

/** The tab's "Lead" (#2320): the agent in the tab's first pane (`pane_index` 0, top left, the one the others were split
 *  from). None when the tab has one agent, or that pane is a shell or not placed: the agents are then peers. */
export function launcherOf(panes: readonly Session[]): Session | undefined {
  return panes.length > 1 ? panes.find((s) => s.pane_index === 0) : undefined;
}

/** A waiting session stays on its own address until first input. A tab can
 * otherwise replace it with another occupant before its successor is known. */
export function paneRoute(s: Session): Route {
  return !s.awaiting_first_message && s.space_id && s.slot_id
    ? { name: "tab", mid: s.machine_id, space: s.space_id, slot: s.slot_id, sid: s.session_id }
    : { name: "session", mid: s.machine_id, sid: s.session_id };
}

/** The `/t/…` an old `/s/<mid>/<sid>` link stands for: its pane's tab, when the session is known and has one (#1996). */
export function tabOfSessionLink(all: Session[], r: { mid: string; sid: string; view?: SessionView }): Route | undefined {
  const s = all.find((x) => x.machine_id === r.mid && x.session_id === r.sid);
  const to = s && paneRoute(s);
  return to?.name === "tab" ? { ...to, ...(r.view && { view: r.view }) } : undefined;
}

/** What `/t/<mid>/<space>/<slot>[/<sid>]` opens: the asked-for pane when the tab has it, else the session `sid` (the
 *  tab's ids changed with a herdr restart), else the tab's most urgent pane; undefined when none of them is there. */
export function resolveTab(all: Session[], r: { mid: string; space: string; slot: string; sid?: string }): Session | undefined {
  const mine = all.filter((s) => s.machine_id === r.mid && !s.assistant);
  const tab = mine.filter((s) => s.space_id === r.space && s.slot_id === r.slot).sort(paneOrder);
  const asked = r.sid ? mine.find((s) => s.session_id === r.sid) : undefined;
  if (asked && tab.includes(asked)) return asked;
  return asked ?? mostUrgent(tab.filter((s) => stateOf(s) !== "offline")) ?? tab[0];
}

/** The conversation a `/t/…` page shows: the tab's pane, or — only while the session list is not in yet — the session
 *  its link names. Once the list is in and neither is there, none (the page says the tab is gone). */
export function tabPagePane(tabPane: Session | undefined, r: { mid: string; sid?: string }, loaded: boolean): { mid: string; sid: string } | undefined {
  if (tabPane) return { mid: tabPane.machine_id, sid: tabPane.session_id };
  return !loaded && r.sid ? { mid: r.mid, sid: r.sid } : undefined;
}

interface TabTree {
  spaceId: string;
  slotId: string;
  /** In pane order (paneOrder). */
  sessions: Session[];
  /** The pane it opens on: the most urgent. */
  lead: Session;
}

export interface SpaceTree {
  key: string;
  name: string;
  tabs: TabTree[];
  /** Sessions of a host without tabs, right under the space. */
  loose: Session[];
  /** Spaces nested under this one, in the computer's order. */
  children: SpaceTree[];
}

export interface MachineTree {
  machine: Machine;
  spaces: SpaceTree[];
  /** Sessions outside any space. */
  other: Session[];
}

const keyOfSpace = (kind: string | undefined, id: string) => `${kind ?? ""}:${id}`;
const last = (index: number | undefined) => index ?? Number.MAX_SAFE_INTEGER;

/** The live Agents (`sessions` may hold any: assistants, offline ones and those of a computer that is away are left out), every level
 *  in its host's own order. */
export function buildMachineTree(machines: Machine[], sessions: Session[]): MachineTree[] {
  const live = groupBy(sessions.filter((s) => isAgentListRow(s) && sessionListState(s) !== "offline"), (s) => s.machine_id);
  return machines.map((machine) => {
    const mine = machine.online ? live.get(machine.id) ?? [] : [];
    const first = new Map<SpaceTree, Session>();
    for (const [key, list] of groupBy(mine.filter((s) => s.space_id), (s) => keyOfSpace(s.space_kind, s.space_id!))) first.set(buildSpace(key, list), list[0]!);
    const spaces = [...first.keys()].sort((a, b) => last(first.get(a)!.space_index) - last(first.get(b)!.space_index) || a.name.localeCompare(b.name) || a.key.localeCompare(b.key));
    return { machine, spaces: nestChildren(spaces, first), other: mine.filter((s) => !s.space_id).sort(paneOrder) };
  });
}

/** `spaces` (sorted; `first`: a session of each) with each child moved under its parent; a child whose parent is not there, or whose
 *  parents loop back to it, stays where it is. */
function nestChildren(spaces: SpaceTree[], first: ReadonlyMap<SpaceTree, Session>): SpaceTree[] {
  const byKey = new Map(spaces.map((sp) => [sp.key, sp]));
  const parentOf = (sp: SpaceTree): SpaceTree | undefined => {
    const { parent_space_id: id, space_kind: kind } = first.get(sp)!;
    const parent = id ? byKey.get(keyOfSpace(kind, id)) : undefined;
    return parent === sp ? undefined : parent;
  };
  const loops = (sp: SpaceTree) => {
    const seen = new Set<SpaceTree>([sp]);
    for (let p = parentOf(sp); p; p = parentOf(p)) {
      if (seen.has(p)) return true;
      seen.add(p);
    }
    return false;
  };
  const top: SpaceTree[] = [];
  for (const sp of spaces) ((loops(sp) ? undefined : parentOf(sp))?.children ?? top).push(sp);
  return top;
}

function groupBy<T>(list: T[], key: (x: T) => string): Map<string, T[]> {
  const out = new Map<string, T[]>();
  for (const x of list) {
    const k = key(x);
    const at = out.get(k);
    if (at) at.push(x);
    else out.set(k, [x]);
  }
  return out;
}

function buildSpace(key: string, list: Session[]): SpaceTree {
  const { space_name, space_id } = list[0]!;
  const tabs = [...groupBy(list.filter((s) => s.slot_id), (s) => s.slot_id!)].map(([slotId, panes]): TabTree => ({ spaceId: space_id!, slotId, sessions: panes.sort(paneOrder), lead: mostUrgent(panes)! }));
  tabs.sort((a, b) => last(a.sessions[0]!.slot_index) - last(b.sessions[0]!.slot_index) || a.slotId.localeCompare(b.slotId));
  return { key, name: space_name || space_id || "", tabs, loose: list.filter((s) => !s.slot_id).sort(paneOrder), children: [] };
}

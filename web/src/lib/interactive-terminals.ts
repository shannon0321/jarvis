// The interactive terminals Agents opened with `personad tty-exec`, on the shown assistant's computers (server
// assistant/terminalwait): GET /api/v1/interactive-terminals for that assistant (its header, as lib/saved-prompts.ts),
// then its `interactive_terminals` event, which replaces the whole list on every change. Another manager's events are
// its own page's. The list is read again after each reconnect, which may have missed one, and when the shown assistant
// or the sign-in changes; until then the earlier one's list is not shown. The main conversation offers each one's
// terminal from it. The owner types into that terminal over the hub's terminal stream; nothing here
// carries input. A hub from before the route answers 404 and lists none. Only lazy chunks import this module.
import { useEffect, useSyncExternalStore } from "react";
import { t } from "../i18n";
import { api, credentialOwner, getToken, subscribeCredentialOwner } from "./api";
import { currentHeaders, defaultKnown, fromShownManager, onDefaultManager, onManagerChoice, shownManager } from "./manager-choice";
import { onHubEvent } from "./store";

export const INTERACTIVE_TERMINALS_EVENT = "interactive_terminals";

export interface InteractiveTerminalWait {
  id: string;
  machine_id: string;
  machine_name?: string;
  session_id: string;
  session_title?: string;
  todo_id?: string;
  todo_title?: string;
  title?: string;
  hint?: string;
  /** A prompt is on the terminal now (a password, a code, a confirmation). */
  waiting: boolean;
  started_at?: string;
  /** The web app's path of the session's terminal view. */
  terminal_url: string;
}

/** Who waits, in the row's own words: the Agent's title, else its to-do's, else "An Agent". */
export function waitingAgent(x: InteractiveTerminalWait): string {
  return x.session_title || x.todo_title || t("main-terminal-wait.agent_fallback");
}

const text = (v: unknown) => (typeof v === "string" ? v : undefined);

/** The list as the wire carries it, its malformed entries left out (a manager may be older or newer than this page). */
export function terminalsFrom(raw: unknown): InteractiveTerminalWait[] {
  if (!Array.isArray(raw)) return [];
  const out: InteractiveTerminalWait[] = [];
  const seen = new Set<string>();
  for (const v of raw) {
    if (!v || typeof v !== "object") continue;
    const o = v as Record<string, unknown>;
    const id = text(o.id), machine = text(o.machine_id), session = text(o.session_id);
    if (!id || !machine || !session || seen.has(id)) continue;
    seen.add(id);
    out.push({
      id, machine_id: machine, session_id: session, waiting: o.waiting === true,
      machine_name: text(o.machine_name), session_title: text(o.session_title), todo_id: text(o.todo_id), todo_title: text(o.todo_title),
      title: text(o.title), hint: text(o.hint), started_at: text(o.started_at),
      terminal_url: text(o.terminal_url) || `/s/${encodeURIComponent(machine)}/${encodeURIComponent(session)}?view=term`,
    });
  }
  return out;
}

const EMPTY: InteractiveTerminalWait[] = [];
let list = EMPTY;
let known = false; // the hub answered or refused, for this owner
let reads = 0;
let stop: (() => void)[] | null = null;
const listeners = new Set<() => void>();
// Which assistant and which sign-in the list is: a list of another one is never shown, and an answer or an event that
// was meant for one the page has since left is dropped.
let owner = "";
const ownerNow = () => JSON.stringify([credentialOwner(), shownManager()]);

function replace(next: InteractiveTerminalWait[], answered = true) {
  list = next.length ? next : EMPTY;
  known = answered;
  listeners.forEach((l) => l());
}

/** The shown assistant changed, or the sign-in did: its list is not the one before. */
function settleOwner() {
  const now = ownerNow();
  if (now === owner) return;
  owner = now;
  reads++; // an answer still on its way is the earlier assistant's
  replace(EMPTY, false);
}

async function read() {
  settleOwner();
  const mine = ++reads;
  const asked = owner;
  const current = () => mine === reads && asked === ownerNow();
  try {
    const body = await api<{ terminals?: unknown }>("/interactive-terminals", {
      token: getToken(), tokenOwner: credentialOwner(), headers: currentHeaders(), isAuthContextCurrent: current,
    });
    if (current()) replace(terminalsFrom(body.terminals));
  } catch {
    // an older hub, or offline: the list stays as the events left it
    if (current()) replace(list);
  }
}

function start() {
  if (stop) return;
  owner = ownerNow();
  const reload = () => void read();
  stop = [
    onHubEvent(INTERACTIVE_TERMINALS_EVENT, (msg) => {
      // another manager's terminals are its own assistant page's (lib/manager-choice.ts)
      if ((msg.manager != null && typeof msg.manager !== "string") || (defaultKnown() && !fromShownManager(msg))) return;
      if (!Array.isArray(msg.terminals)) return;
      const next = terminalsFrom(msg.terminals);
      // A partial replacement would remove commands still waiting for the owner.
      if (next.length !== msg.terminals.length) return;
      settleOwner();
      reads++; // a read still on its way is older than this
      replace(next);
    }),
    onHubEvent("hello", reload),
    onManagerChoice(reload),
    onDefaultManager((was) => { if (!was.settled && was.id === shownManager()) reload(); }),
    subscribeCredentialOwner(reload),
  ];
  reload();
}

function subscribe(l: () => void) {
  listeners.add(l);
  return () => listeners.delete(l);
}

/** The shown assistant's interactive terminals on its computers, the oldest command first; empty until the hub answers. */
export function useInteractiveTerminals(): InteractiveTerminalWait[] {
  useEffect(start, []);
  return useSyncExternalStore(subscribe, () => list, () => EMPTY);
}

/** The terminal in which this conversation's Agent waits for the owner to type, if it does. */
export const useTerminalWait = (mid: string, sid: string): InteractiveTerminalWait | undefined =>
  useInteractiveTerminals().find((x) => x.waiting && x.machine_id === mid && x.session_id === sid);

/** Whether that list was read: until then an empty one says nothing. */
export const useInteractiveTerminalsKnown = (): boolean => useSyncExternalStore(subscribe, () => known, () => false);

/** For tests: forget the list and start again on the next use. */
export function resetInteractiveTerminals() {
  stop?.forEach((off) => off());
  stop = null;
  list = EMPTY;
  known = false;
  owner = "";
  reads++;
  listeners.clear();
}

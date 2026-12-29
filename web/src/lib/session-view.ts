// An agent's page switches its middle in place between its conversation and its terminal,
// as Moshi's session page does: a "Terminal | Chat" switch in the header and ⌘J. Which one shows is the address's
// `?view=chat|term`; an address without it shows what that agent's page showed last (kept per browser), else the
// conversation. Pure helpers here, so they are tested without a DOM; the hook is the page's side of it.
import { harnessCapabilities, interactiveTerminalPane, legacyExternalTranscriptPresentation, sessionHarnessBehavior, transcriptHost } from "./harness-capabilities";
import { useCallback, useEffect, useRef, useState } from "react";
import { isStoppedAgent, sessionCan, stateOf } from "./format";
import { aliasOwners } from "./sessions-delta";
import { paneRoute } from "./session-tree";
import { navigate, useRoute, type Route, type SessionView } from "./router";
import { isPaneAddress } from "./pane-address";
import type { Interaction, Session } from "./types";

const KEY = "persona.sessionView";
/** How many agents' last view are kept; the oldest go first. */
const KEEP = 300;

type Store = Pick<Storage, "getItem" | "setItem">;

export const otherView = (v: SessionView): SessionView => (v === "term" ? "chat" : "term");

/** The agent has a terminal to show in place: its source lets a terminal open, and its pane is live or it is a stopped
 *  Agent (#4754), whose terminal is the shell it left, or Resume when that is gone. */
export function canShowTerminal(s: Session | undefined): boolean {
  return Boolean(s && !s.deleted && (interactiveTerminalPane(s) ||
    harnessCapabilities(s).supports_terminal_view && (stateOf(s) !== "offline" || s.capabilities !== undefined)));
}

export function sessionShellCwd(session: Session | undefined, main: boolean): string | undefined {
  if (!session || session.deleted) return undefined;
  return main || session.source_kind === "runtime" && !canShowTerminal(session) ? session.cwd : undefined;
}

/** The terminal indicator follows the current pane or screen card. A failed send remains in the outbox as a receipt. */
export function terminalWaits(
  s: Session | undefined,
  interactions: readonly Pick<Interaction, "kind" | "interactive_terminal_id" | "supervisor_pending" | "delegating">[],
): boolean {
  if (!s || !canShowTerminal(s)) return false;
  const terminal = s.facets?.interactive_terminal;
  if (terminal) return s.status === "blocked" && interactions.some((ix) => ix.kind === "screen" &&
    ix.interactive_terminal_id === terminal.id && !ix.supervisor_pending && !ix.delegating);
  return s.status === "blocked" || interactions.some((ix) => ix.kind === "screen");
}

/** What sits where an agent chat's composer goes: the composer, or a stopped Agent's read-only line (#4754) with
 *  Terminal and Resume. Not for the assistant's chats, or while the computer is offline (the composer's offline line
 *  says that, and Resume could not reach it). */
export function composerSlot(s: Session | undefined, o: { assistant?: boolean; offline?: boolean } = {}): "composer" | "stopped" {
  return !o.assistant && !o.offline && isStoppedAgent(s) ? "stopped" : "composer";
}

/** The composer says "view-only": a row whose source or capabilities refuse sending. A native row from an older node
 *  (no capabilities) is not one: a message still resumes it there. */
export function viewOnlyRow(s: Session | undefined): boolean {
  return Boolean(s && !sessionCan(s, "send") && (s.source_kind || s.capabilities));
}

/** The same agy conversation may appear under a terminal row while a managed pane owns it. */
export function agyTerminalAlias(rows: Session[], sid: string): string | undefined {
  if (!sid.startsWith("agy-") || rows.some((row) => row.session_id === sid)) return;
  const owner = aliasOwners(rows).get(sid);
  if (owner?.pane_id && sessionHarnessBehavior(owner).companionResume && canShowTerminal(owner)) return owner.session_id;
}

/** Host-specific ways to continue a transcript-only conversation. */
export function externalTranscript(s: Session | undefined): ReturnType<typeof transcriptHost> {
  if (!s || !viewOnlyRow(s) || s.is_subagent || s.parent_thread_id) return;
  return transcriptHost(s);
}

export function codexDesktopThreadLink(s: Session): string | undefined {
  const id = s.source_thread_id;
  if (id && /^[0-9a-f]{8}(?:-[0-9a-f]{4}){3}-[0-9a-f]{12}$/i.test(id)) return `codex://threads/${id}`;
}

export function externalTranscriptAction(session?: Session) {
  const host = externalTranscript(session);
  if (!host || !session) return;
  const presentation = legacyExternalTranscriptPresentation(host, Boolean(session.capabilities?.takeover?.released_desktop));
  return { ...presentation, link: presentation.openDesktop ? codexDesktopThreadLink(session) : undefined };
}

/** The view to draw: the address's, else the one remembered, else the conversation; always the conversation when there is no terminal. */
export function resolveView(url: SessionView | undefined, remembered: SessionView | undefined, canTerminal: boolean): SessionView {
  return canTerminal ? (url ?? remembered ?? "chat") : "chat";
}

const keyOf = (mid: string, sid: string) => `${mid}/${sid}`;

function readAll(store: Store): Record<string, SessionView> {
  try {
    const v: unknown = JSON.parse(store.getItem(KEY) ?? "null");
    if (!v || typeof v !== "object" || Array.isArray(v)) return {};
    return Object.fromEntries(Object.entries(v).filter(([, x]) => x === "chat" || x === "term")) as Record<string, SessionView>;
  } catch {
    return {};
  }
}

/** What an agent's page showed last in this browser. */
export function readView(mid: string, sid: string, store: Store = localStorage): SessionView | undefined {
  return readAll(store)[keyOf(mid, sid)];
}

export function rememberView(mid: string, sid: string, view: SessionView, store: Store = localStorage) {
  const all = readAll(store);
  if (all[keyOf(mid, sid)] === view) return;
  delete all[keyOf(mid, sid)]; // set again below, so the newest sits last
  all[keyOf(mid, sid)] = view;
  const keys = Object.keys(all);
  for (const k of keys.slice(0, Math.max(0, keys.length - KEEP))) delete all[k];
  try {
    store.setItem(KEY, JSON.stringify(all));
  } catch {
    // a full or blocked store: the view is just not remembered
  }
}

/**
 * Where a terminal opened from a list of panes (the "Terminal" page's tree, the sidebar's, ⌘K) goes: an agent's pane to its
 * page in the terminal view, a plain shell (it has no conversation) to the "Terminal" page.
 */
export function terminalTarget(mid: string, id: string, sessions: readonly Session[]): Route {
  if (!isPaneAddress(id)) {
    const s = sessions.find((x) => x.session_id === id);
    if (s && canShowTerminal(s)) return { ...paneRoute(s), view: "term" } as Route;
  }
  return { name: "terminal", mid, id };
}

/** The agent page's own view: what shows, and how to switch it (the address changes, in place: Back leaves the page). */
export function useSessionView(mid: string, sid: string, canTerminal: boolean): [SessionView, (v: SessionView) => void] {
  const route = useRoute();
  const [remembered, setRemembered] = useState(() => readView(mid, sid));
  const onPage = route.name === "session" || route.name === "tab";
  const view = resolveView(onPage ? route.view : undefined, remembered, canTerminal);
  useEffect(() => {
    if (!canTerminal) return;
    rememberView(mid, sid, view);
    setRemembered(view);
  }, [mid, sid, view, canTerminal]);
  // one function for the page's life, reading the address when called: the chat's header is memoized on it
  const at = useRef(route);
  at.current = route;
  const setView = useCallback((v: SessionView) => {
    const now = at.current;
    if (now.name !== "session" && now.name !== "tab") return;
    navigate({ ...now, view: v }, true);
  }, []);
  return [view, setView];
}

import { t } from "../i18n";
import { stateOf } from "./format";
import { isSupervisorSession, unopened } from "./seen-outbox";
import type { Session, WorkState } from "./types";
import { usageLimitLabel } from "./usage-limit";

export { endedUnexpectedly } from "./session-list-state";

// the host kinds a pane ref may be prefixed with (keep in step with Kinds in server/internal/host/host.go); herdr's ids go bare and may hold a colon
const HOST_KINDS = ["botmux"];

/** The host tool a pane belongs to, from its ref (`botmux:…`; anything else is herdr's); "" for none. */
export function paneHost(pane: string | undefined): string {
  if (!pane) return "";
  const kind = pane.slice(0, pane.indexOf(":"));
  return HOST_KINDS.includes(kind) ? kind : "herdr";
}

/** The host tool a session lives in, from its pane ref; "" for none. */
export function sessionHost(s: Session): string {
  return paneHost(s.pane_id);
}

/** Where an agent was opened (#2526): "feishu" for a botmux session (a Feishu group's topic), "terminal" for a pane of a
 *  terminal host, "desktop" for a desktop app's own chat (a Codex App thread); undefined for the rest (other runtimes,
 *  history no host lists), which carry no mark. */
export type SessionSource = "feishu" | "terminal" | "desktop";

/** A source's name: its mark's tooltip and what a screen reader says for it. */
export function sourceName(source: SessionSource): string {
  return t(`lib-agent-groups.source_${source}`);
}

export interface AgentMutes {
  spaces: string[];
  sessions: string[];
  allowed?: string[];
}

/** The hub waits it out: it wakes it (wake_at), or it wakes itself (its background tasks, a /loop). */
function hubWaits(w?: WorkState): boolean {
  if (!w || w.phase !== "blocked" || w.on === "user") return false;
  return Boolean(w.wake_at) || (w.on === "external" && !w.wait && !w.agent);
}

export function isWaiting(s: Session): boolean {
  const waiting = typeof s.waiting === "boolean" ? s.waiting
    : Boolean(s.loop || s.background?.length || s.subagents?.some((a) => a.running) || s.workflows?.some((w) => w.running) || hubWaits(s.work));
  return ["idle", "unknown"].includes(stateOf(s)) && waiting;
}

const NO_MUTES: AgentMutes = { spaces: [], sessions: [] };

/** Awaiting Reply (#5096, AGENTS/protocol/agent-states.md): seen, but it stopped on a question to the user nobody has answered yet
 *  (`awaits_reply`), and not muted. Such an agent is not quiet. */
export function awaitsReply(s: Session, mutes: AgentMutes = NO_MUTES): boolean {
  return !isSupervisorSession(s) && stateOf(s) === "idle" && Boolean(s.awaits_reply) && !isMuted(s, mutes);
}

/** Just finished (#9751, AGENTS/protocol/agent-states.md): seen as far as its state goes, but the hub's triage found its turn
 *  done before anybody looked, less than three hours ago (`work.just_finished`), and not muted. Such an agent is not
 *  quiet. */
export function justFinished(s: Session, mutes: AgentMutes = NO_MUTES): boolean {
  return !isSupervisorSession(s) && stateOf(s) === "idle" && Boolean(s.work?.just_finished) && !isMuted(s, mutes);
}

/** Finished, not opened (#14447, AGENTS/protocol/agent-states.md): seen as far as its state goes, but its last turn ended
 *  after the owner last looked (lib/seen-outbox.ts unopened), however long ago and whatever the triage concluded; not
 *  stopped by a usage limit (it goes on by itself, and its row says when) and not muted. Its row keeps Just finished's
 *  mark until it is opened (Just finished's own word for the first three hours). Such an agent is not quiet; it ranks
 *  and counts as Seen. */
export function finishedUnopened(s: Session, mutes: AgentMutes = NO_MUTES): boolean {
  return unopened(s) && !usageLimitLabel(s) && !isMuted(s, mutes);
}

/** Nothing to look at: seen (or unknown), not waiting on the hub or itself, not waiting for the user's reply, not
 *  just finished, and not finished since the owner last opened it. */
export function isQuiet(s: Session, mutes: AgentMutes = NO_MUTES): boolean {
  return ["idle", "unknown"].includes(stateOf(s)) && !isWaiting(s) && !awaitsReply(s, mutes) && !justFinished(s, mutes) && !finishedUnopened(s, mutes);
}

function isMuted(s: Session, mutes: AgentMutes): boolean {
  const key = `${s.machine_id}/${s.session_id}`;
  if (mutes.sessions.includes(key)) return true;
  if (mutes.allowed?.includes(key)) return false;
  return Boolean(s.space_name && mutes.spaces.includes(`${s.machine_id}/${s.space_name}`));
}

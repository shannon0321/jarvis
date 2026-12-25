// "Close finished terminals" of the Terminals page (#4754): the terminals stopped Agents left, previewed, confirmed, then
// closed. Pure, tested without a DOM.
import { api, enc } from "./api";
import type { TermSpace } from "./terminals";

/** How many of a computer's panes are terminals stopped Agents left (`agent_session`). */
export function finishedCount(spaces: readonly TermSpace[]): number {
  return spaces.reduce((n, sp) => n + sp.tabs.reduce((m, tab) => m + tab.panes.filter((p) => p.agentSession).length, 0), 0);
}

// ── Close finished terminals (`POST /machines/{mid}/panes/close_finished`, AGENTS/protocol/protocol.md) ──

interface FinishedPane {
  pane: string;
  session_id: string;
  tab_id?: string;
  workspace_id?: string;
}
interface KeptPane {
  pane: string;
  session_id: string;
  /** Why the node kept it (a program in front of the shell…), in the node's words: not shown. */
  why?: string;
}
export interface CloseFinishedResult {
  closed: FinishedPane[];
  kept: KeptPane[];
  preview: boolean;
}

type Post = (path: string, init: { method: "POST"; json: unknown }) => Promise<unknown>;
const post: Post = (path, init) => api(path, init);

function result(raw: unknown): CloseFinishedResult {
  const r = (raw ?? {}) as Partial<CloseFinishedResult>;
  return { closed: Array.isArray(r.closed) ? r.closed : [], kept: Array.isArray(r.kept) ? r.kept : [], preview: r.preview === true };
}

/** What "Close finished terminals" would close on `mid` now, closing nothing. */
export async function previewFinished(mid: string, call: Post = post): Promise<CloseFinishedResult> {
  return result(await call(`/machines/${enc(mid)}/panes/close_finished`, { method: "POST", json: { preview: true } }));
}

/** Closes exactly `panes` (the ones the user confirmed), each checked again on the computer. */
export async function closeFinished(mid: string, panes: readonly string[], call: Post = post): Promise<CloseFinishedResult> {
  return result(await call(`/machines/${enc(mid)}/panes/close_finished`, { method: "POST", json: { panes: panes.join(",") } }));
}

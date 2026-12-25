// Resume (#4754) opens the Agent without sending a message,
// through `POST /sessions {machine_id, resume_session_id}`. The chat's
// read-only line and the terminal's not-running state both start it, so how it went is kept here, per session, and
// both show the same progress and the same error. A pure store, tested without a DOM.
import { harnessCapabilities } from "./harness-capabilities";
import { useSyncExternalStore } from "react";
import { api, errorText } from "./api";
import { isStoppedAgent } from "./format";
import type { Session } from "./types";

/** Resume in terminal (#5521): whether an Agent's menu offers to bring it back in a terminal on its computer. "available"
 *  for a stopped Agent (the node marks one so only where herdr can host the resume); "hidden" while it runs (in
 *  Persona's terminal or in one of its own: a second claude would write the same transcript), while it starts, for
 *  assistant conversations, for the desktop apps' sessions (a message reopens those in the app, #4300) and for the rows
 *  of older nodes, which don't say. iOS: `TerminalResume`. */
export type TerminalResume = "available" | "hidden";

export function terminalResume(s: Session | undefined): TerminalResume {
  if (!s || s.assistant || s.starting || (s.status !== "offline" && s.status !== "interrupted")) return "hidden";
  const agent = harnessCapabilities(s).resumable_when_started;
  return isStoppedAgent(s) || (agent && !s.archived && !s.pane_id && s.capabilities?.send && s.capabilities.terminal) ? "available" : "hidden";
}

export type ResumeState =
  | { phase: "idle" }
  | { phase: "resuming" }
  | { phase: "failed"; error: string }
  /** `at`: when it came back, so a terminal reconnects once for it. */
  | { phase: "done"; at: number };

const IDLE: ResumeState = { phase: "idle" };
const states = new Map<string, ResumeState>();
const listeners = new Set<() => void>();
const keyOf = (mid: string, sid: string) => `${mid}/${sid}`;

function put(key: string, state: ResumeState) {
  if (state.phase === "idle") states.delete(key);
  else states.set(key, state);
  listeners.forEach((l) => l());
}

export function resumeState(mid: string, sid: string): ResumeState {
  return states.get(keyOf(mid, sid)) ?? IDLE;
}

export function subscribeResume(listener: () => void): () => void {
  listeners.add(listener);
  return () => listeners.delete(listener);
}

type Post = (path: string, init: { method: "POST"; json: unknown }) => Promise<unknown>;

/** Resumes the stopped Agent `sid` on `mid`; true when the hub started it. A second press while one is out does nothing. */
export async function resumeAgent(mid: string, sid: string, post: Post = (path, init) => api<{ session: Session }>(path, init)): Promise<boolean> {
  const key = keyOf(mid, sid);
  if (states.get(key)?.phase === "resuming") return false;
  put(key, { phase: "resuming" });
  try {
    await post("/sessions", { method: "POST", json: { machine_id: mid, resume_session_id: sid } });
    put(key, { phase: "done", at: Date.now() });
    return true;
  } catch (e) {
    put(key, { phase: "failed", error: errorText(e) });
    return false;
  }
}

/** Resume in terminal (#5521): shows the session's terminal (`openTerminal`), where the resumed Agent comes up, and
 *  resumes it there. The one action behind the stopped line's Resume and the title's menu › Resume in terminal. */
export function resumeInTerminal(mid: string, sid: string, openTerminal: () => void, post?: Post): Promise<boolean> {
  openTerminal();
  return resumeAgent(mid, sid, post);
}

export function useResume(mid: string, sid: string): ResumeState {
  return useSyncExternalStore(subscribeResume, () => resumeState(mid, sid));
}

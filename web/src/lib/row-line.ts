// What an Agent's row and its tip can say beside its name: how it stands, or that words of yours wait unsent. Never a piece of
// what it said or asks (the owner's rule, 2026-12-24): its name says what it is about, the mark has its state, its conversation
// the words.
import { t } from "../i18n";
import { attentionReason, failureReason, restedFor, stateOf } from "./format";
import { interruption } from "./todos";
import { usageLimitLabel } from "./usage-limit";
import { waitsForFirstMessage } from "./codex-waiting";
import type { Session } from "./types";
import { waitEnd } from "./waits";
import type { AgentLook } from "./agent-look";

/** As much of a draft as a tip shows. */
const MAX = 160;

/** Why it stands as it does, in its host's words or the model service's: what it waits for you with, what stopped it, when its
 *  quota is back, or that a Codex opened without a message waits for its first one, from here or its terminal
 *  (lib/codex-waiting.ts); "" for one that simply goes on or is done. */
export function rowReason(s: Session): string {
  return attentionReason(s) ?? failureReason(s) ?? usageLimitLabel(s) ?? interruption(s)?.reason
    ?? (waitsForFirstMessage(s) && stateOf(s) === "idle" ? t("sidebar.codex_waiting") : "");
}

/** What stands at the end of an Agent's row in the sidebar: when it goes on, or is looked at again, where it waits, else for how long it
 *  has rested. Nothing while it works or asks: its mark says so. */
export function rowEnd(s: Session, { state, wait }: AgentLook, now: number): string {
  if (state === "working" || state === "needs_you") return "";
  const rested = now - Date.parse(s.updated_at ?? "");
  return waitEnd(wait, now) || (rested >= 0 ? restedFor(rested) : "");
}

/** That words wait unsent in a conversation's box (#5568), and which; just "Draft" where only quotes do; "" where nothing does. */
export function draftLine(d: { text: string; quoted: boolean }): string {
  const text = d.text.replace(/\s+/g, " ").trim().slice(0, MAX);
  return text ? t("todos.kicker_line", { kicker: t("sidebar.draft") }) + text : d.quoted ? t("sidebar.draft") : "";
}

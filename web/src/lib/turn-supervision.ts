import { workToolFailed } from "./tool-outcome";
import { assistantBlocks } from "./assistant-fences";
import { parseCallArgs, personaToolAddress } from "./persona-tool-address";
import { isPersonaTool } from "./tool-identity";
import { questionCardPosted } from "./tool-detail";
import { canonicalizeMcpToolName, isQuestionTool } from "./tool-registry";
import { isAnswerText } from "./turn-content";
import { isOwnerSupervisionInput } from "./turn-input";
import { blockOrder } from "./turn-position";
import { interruptNotice, isTransparentAnswer } from "./turn-upcast";
import type { Step } from "./timeline-types";
import type { Item } from "./types";

/** User-facing native questions and Persona's own visibility tools. */
export function supervisionTool(rawName?: string): "notify_user" | "ask_user" | "task_review" | undefined {
  const name = canonicalizeMcpToolName(rawName);
  const bare = name?.startsWith("mcp__") && isPersonaTool(name) ? name.slice(name.lastIndexOf("__") + 2) : name;
  if (isQuestionTool(bare)) return "ask_user";
  return bare === "notify_user" || bare === "task_review" ? bare : undefined;
}

/** A reply that drew the owner a card (a closed ```persona-view block, not an example inside another code block). The
 *  hub shows such a round too (views_inline.go), but a live page never receives that stamp. */
const drawsCard = (i: Item) => i.role === "assistant" && i.kind === "text" && /persona-view/i.test(i.text ?? "") &&
  assistantBlocks(i.text!).some((b) => b.language === "persona-view" && b.complete);

/** Visibility is round-wide and derived again after every page merge. Arguments alone never prove success.
 *  A round shows only by an action that reached the owner; its closing words are its record, shown only when an action
 *  meant for the owner failed. */
export function supervisionVisible(ordered: Item[], results: ReadonlyMap<string, Item> | ((use: Item) => Item | undefined), live: boolean): boolean {
  if (ordered.some(drawsCard)) return true; // also over an archived stamp from before the hub counted cards
  // Persona's own verdict on a supervision round (the TurnLedger) is read first; the tool derivation below only serves
  // a round without one.
  const stamp = ordered.find((i) => i.turn_visibility)?.turn_visibility;
  if (stamp) return stamp === "shown" || ordered.some(isOwnerSupervisionInput); // a level-user message is shown whatever happened in it
  if (ordered.some((i) => i.supervisionUser || i.fold?.supervision_user || isOwnerSupervisionInput(i))) return true;
  let missed = false;
  for (const use of ordered) {
    if (use.kind !== "tool_use") continue;
    const name = supervisionTool(use.tool_name);
    if (!name) continue;
    const result = typeof results === "function" ? results(use) : use.tool_use_id ? results.get(use.tool_use_id) : undefined;
    // A pending question can already have a card, and a released question keeps its card.
    if (!result) {
      if (name === "ask_user" && live) return true;
      continue;
    }
    if (workToolFailed(result)) {
      if (name === "ask_user" && questionCardPosted(result.text)) return true;
      if (name !== "task_review") missed = true;
      continue;
    }
    if (name === "task_review") {
      if (reviewReachesOwner(use.tool_input)) return true;
      continue;
    }
    return true;
  }
  return !live && missed && hasBackgroundReply(ordered);
}

/** A task_review that sends the owner a card: an acceptance (also of what cannot be done) or an escalated decision;
 *  closing a plan only takes its card down. Older transcripts name it by verdict. */
function reviewReachesOwner(input: Record<string, unknown> | undefined): boolean {
  if (!input) return false;
  if (typeof input.todo_id === "string" && input.todo_id.startsWith("plan_")) return false;
  const close = input.close as { outcome?: unknown } | undefined;
  return !!input.accept || !!input.escalate || close?.outcome === "cannot" || input.verdict === "accepted" || input.verdict === "needs_user";
}

/** `waiting`: when to look again is set, which settles nothing. */
type TurnVerdict = "accepted" | "rework" | "waiting" | "cannot" | "cancelled";

/** What the turn decided about the task `todo`, by its last task_review that went through and gave a verdict: the call's own
 *  verb, or the verdict an older transcript names. Undefined when it gave none. */
export function turnVerdict(steps: readonly Step[], todo: string): TurnVerdict | undefined {
  let verdict: TurnVerdict | undefined;
  for (const step of steps) {
    if (step.kind !== "tool" || !step.result) continue;
    const { name, args } = personaToolAddress(step.use), input = name === "task_review" ? parseCallArgs(args) : undefined;
    if (input?.todo_id !== todo || workToolFailed(step.result)) continue;
    const { outcome } = (input.close ?? {}) as { outcome?: unknown };
    verdict = input.accept || input.verdict === "accepted" ? "accepted" : input.rework || input.verdict === "rework" ? "rework"
      : input.wait || input.verdict === "parked" ? "waiting" : outcome === "cannot" ? "cannot" : outcome === "unwanted" ? "cancelled" : verdict;
  }
  return verdict;
}

/** An answer ends the round's work. Older runtimes also emit plain intermediate text before their next call. */
function hasBackgroundReply(items: Item[]): boolean {
  let last: Item | undefined;
  for (const item of items) {
    const relevant = isAnswerText(item) || item.kind === "tool_use" || item.kind === "thinking" || item.kind === "fold" ||
      item.wake || item.model_refusal || interruptNotice(item);
    if (relevant && (!last || blockOrder(last, item) < 0)) last = item;
  }
  return !!last && isAnswerText(last) && !isTransparentAnswer(last);
}

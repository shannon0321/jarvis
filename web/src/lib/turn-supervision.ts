import { workToolFailed } from "./tool-outcome";
import { assistantBlocks } from "./assistant-fences";
import { supervisionSections } from "./supervision-sections";
import { taskPlanTools } from "./persona-action-cards";
import { isRecord, toolString } from "./persona-tool-address";
import { personaToolCall } from "./persona-tool-call";
import { isPersonaTool } from "./tool-identity";
import { questionCardPosted } from "./tool-detail";
import { canonicalizeMcpToolName, isQuestionTool } from "./tool-registry";
import { isAnswerText } from "./turn-content";
import { isOwnerSupervisionInput } from "./turn-input";
import { blockOrder } from "./turn-position";
import { interruptNotice, isTransparentAnswer } from "./turn-upcast";
import type { Step, UserMessage } from "./timeline-types";
import type { Item } from "./types";

/** A report joining a running turn has its own disclosure. Its next model step can serve several inputs.
 *  Older histories lack the steer facet, but a plan addressed to another root still rules out sole ownership. */
export function reportStartsWork(message: UserMessage, steps: readonly Step[]): boolean {
  const input = message.rawInput?.[0], via = input?.facets?.input?.via;
  if (input?.queued || via === "queued" || via === "steer") return false;
  const { meta, sections } = supervisionSections(input?.text ?? message.text);
  const ids = meta?.todo_ids?.length ? meta.todo_ids : sections.map(section => section.todo);
  if (!ids.length) return true;
  const elsewhere = (task: unknown) => {
    const parent = isRecord(task) && toolString(task.part_of);
    return !!parent && !ids.includes(parent);
  };
  return !steps.some(step => {
    if (step.kind !== "tool") return false;
    const plan = personaToolCall(step.use, taskPlanTools)?.args;
    return elsewhere(plan) || Array.isArray(plan?.tasks) && plan.tasks.some(elsewhere);
  });
}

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

/** `waiting`: when to look again is set, which settles nothing. `asked`: what it asks is with the owner, or from a supervisor
 *  Agent with the conversation above it. */
type TurnVerdict = "accepted" | "rework" | "waiting" | "cannot" | "cancelled" | "asked";

const SPOKEN = new Set(["task_review", "decision_request", "ask_escalate", "report_to_supervisor", "agent_send", "interaction_answer"]);

/** The spoken Persona call of a step, as a tool of the runtime's or from its shell. */
const rawCallOf = (step: Step) => step.kind === "tool" ? personaToolCall(step.use, SPOKEN) : null;

/** The call of a step that went through, as a tool of the runtime's or from its shell. */
const callOf = (step: Step) => step.kind === "tool" && step.result && !workToolFailed(step.result) ? personaToolCall(step.use, SPOKEN) : null;

/** What the turn decided about the task `todo`: the last review of it, by its own verb or the verdict an older transcript
 *  names, else that a question about it was passed on. Undefined when it decided nothing. */
export function turnVerdict(steps: readonly Step[], todo: string): TurnVerdict | undefined {
  let verdict: TurnVerdict | undefined, asked = false;
  for (const step of steps) {
    const { name, args: input = {} } = callOf(step) ?? {};
    // a supervisor Agent of a single task need not say which one it reports on
    if (name === "report_to_supervisor") asked ||= (toolString(input.todo_id) || todo) === todo && (input.kind === "question" || input.kind === "blocked");
    if (input.todo_id !== todo) continue;
    asked ||= name === "decision_request" || name === "ask_escalate" || name === "task_review" && (!!input.escalate || input.verdict === "needs_user");
    if (name !== "task_review") continue;
    const { outcome } = (input.close ?? {}) as { outcome?: unknown };
    verdict = input.accept || input.verdict === "accepted" ? "accepted" : input.rework || input.verdict === "rework" ? "rework"
      : input.wait || input.verdict === "parked" ? "waiting" : outcome === "cannot" ? "cannot" : outcome === "unwanted" ? "cancelled" : verdict;
  }
  return verdict ?? (asked ? "asked" : undefined);
}

/** Whether the step wrote to an Agent. */
export const wroteToAgent = (step: Step) => ["agent_send", "interaction_answer"].includes(callOf(step)?.name ?? "");

/** The task or Agent a spoken call (MCP, wrapped or shell-invoked) targets. */
export function spokenTarget(step: Step): { of: "session" | "todo"; id: string } | undefined {
  const call = rawCallOf(step);
  if (!call) return undefined;
  const sid = toolString(call.args.session_id), tid = toolString(call.args.todo_id);
  if (call.name === "agent_send" || call.name === "interaction_answer") return sid ? { of: "session", id: sid } : tid ? { of: "todo", id: tid } : undefined;
  return tid ? { of: "todo", id: tid } : undefined;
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

import { collaborationTools } from "./persona-action-cards";
import { toolString } from "./persona-tool-address";
import { personaToolCall } from "./persona-tool-call";
import type { Step } from "./timeline-types";
import type { Item } from "./types";

type A2AToolKind = "create" | "send";

function collaborationCall(name: string, args: Record<string, unknown>): { kind: A2AToolKind; args: Record<string, unknown>; tool: string } | null {
  if (name === "a2a_create" || name === "agent_create" || name === "agent_start") return { kind: "create", args, tool: name };
  if ((name === "a2a_send" || name === "interaction_answer") && toolString(args.session_id) ||
    name === "agent_send" && (toolString(args.text) || args.interrupt === true || args.task) && (toolString(args.session_id) || toolString(args.todo_id))) {
    return { kind: "send", args, tool: name };
  }
  return null;
}

export function unwrapToolCall(use: Item) {
  const call = personaToolCall(use, collaborationTools);
  return call ? collaborationCall(call.name, call.args) : null;
}

/** The canonical facet is optional on history served by older nodes. */
export function isA2ACardStep(step: Step): boolean {
  if (step.kind !== "tool") return false;
  const projected = step.result?.facets?.collaboration ?? step.use.facets?.collaboration;
  return projected?.kind === "create" || projected?.kind === "send" || unwrapToolCall(step.use) !== null;
}

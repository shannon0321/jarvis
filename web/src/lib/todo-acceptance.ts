// Who recorded what on a to-do's acceptance: each criterion's evidence (the hub's own check, the supervisor, an Agent),
// the typed check declared for a criterion, and who accepted the to-do. All fields read are optional; an older hub's
// ledger says none of it and reads as it did.
import { t } from "../i18n";
import { agentPlace } from "./agent-role";
import { checklist, type CheckKind, type ChecklistEntry } from "./supervision";
import { criterionOwners, teamMembers } from "./todo-members";
import { acceptanceActor } from "./todo-supervisor";
import type { Todo } from "./todos";
import type { TodoConversationRef } from "./types";

/** Who recorded a criterion's evidence: the hub (a typed check it ran, or its judgment), the supervisor Agent, Main where
 *  it supervises the task itself, or an Agent. */
export type Recorder = { kind: "hub" } | { kind: "supervisor" } | { kind: "main" } |
  { kind: "conversation"; conversation?: TodoConversationRef } | { kind: "agent"; name?: string };

/** The recorder of a criterion; undefined when the ledger names none (an older hub, or nothing recorded yet). */
export function recorderOf(todo: Pick<Todo, "agents">, by: string | undefined, conversation?: TodoConversationRef): Recorder | undefined {
  if (conversation) return conversation.is_main ? { kind: "main" } : { kind: "conversation", conversation };
  const v = by?.trim();
  if (!v) return undefined;
  if (v === "hub" || v === "judge") return { kind: "hub" };
  // an Agent is named by its computer and session, a conversation by its ID alone
  if (v.startsWith("supervisor:")) return v.includes("/") ? { kind: "supervisor" } : { kind: "conversation" };
  if (v.startsWith("agent:")) {
    const ref = v.slice("agent:".length);
    const agent = (todo.agents ?? []).find((a) => `${a.machine_id}/${a.session_id}` === ref);
    // one of several by the part it was given, a helper by its title, as in the task's tree; the one that does the work is that
    const named = agent && (agent.assignment || agent.source === "spawned") ? !agent.assignment && agent.title?.trim() || agentPlace(todo)(agent) : undefined;
    return { kind: "agent", name: named };
  }
  return undefined;
}

/** "Checked by Persona", "Checked by the supervisor", "Checked by Main chat", "Reported by the worker" (a helper, or one of several, by its name). */
export function recorderLabel(r: Recorder): string {
  if (r.kind === "hub") return t("todos.recorded_by_hub");
  if (r.kind === "supervisor") return t("todos.recorded_by_supervisor");
  if (r.kind === "main") return t("todos.recorded_by_main");
  if (r.kind === "conversation") {
    return r.conversation?.title ? t("todos.recorded_by_conversation", { title: r.conversation.title }) : t("todos.recorded_by_main");
  }
  return r.name ? t("todos.recorded_by_agent_named", { name: r.name }) : t("todos.recorded_by_agent");
}

/** The typed check declared for the criterion, if any. */
export function checkKindOf(todo: Pick<Todo, "supervision">, criterion: string): CheckKind | undefined {
  const text = criterion.trim();
  return todo.supervision?.checks?.find((c) => c.criterion.trim() === text)?.kind;
}

/** The kind's name for the check mark: "Pull request merged", "CI green". */
export function checkKindLabel(kind: CheckKind): string {
  return t(`todos.check_kind_${kind}`);
}

/** A checklist entry with who recorded it and the check declared for it, for the page's rows. */
export interface CriterionRow extends ChecklistEntry {
  number: number;
  recorder?: Recorder;
  check?: CheckKind;
  /** The roles of the members that answer for it, on a task several Agents share. */
  owners?: string[];
}

export function criterionRows(todo: Todo): CriterionRow[] {
  const doneWhen = todo.supervision?.done_when ?? [];
  const conversations = todo.supervision_log?.criterion_conversations;
  const team = teamMembers(todo).length > 0;
  return checklist(todo.supervision).map((c, i) => {
    const owners = team ? criterionOwners(todo, c.criterion) : [];
    return {
      ...c,
      number: doneWhen.indexOf(c.criterion) >= 0 ? doneWhen.indexOf(c.criterion) + 1 : i + 1,
      recorder: c.evidence || c.at ? recorderOf(todo, c.by, conversations && Object.hasOwn(conversations, c.criterion) ? conversations[c.criterion] : undefined) : undefined,
      check: checkKindOf(todo, c.criterion),
      owners: owners.length ? owners : undefined,
    };
  });
}

/** Who accepted the to-do: the hub's own checks, its supervisor Agent, or a conversation; undefined while no acceptance
 *  stands. */
export type Acceptor = "hub" | "supervisor_agent" | "conversation";

export function acceptedBy(todo: Todo): Acceptor | undefined {
  const by = acceptanceActor(todo);
  if (!by) return undefined;
  return by.kind === "hub" ? "hub" : by.kind === "run" ? "supervisor_agent" : "conversation";
}

export function acceptedByLabel(who: Acceptor): string {
  return t(`todos.accepted_by_${who}`);
}

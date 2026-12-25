// A question that nobody answered in time. It waits on its to-do then, and whoever asked it went on without the answer. To the owner it is a
// question like any other, so here it is made one: the same card, keys, drafts and receipt, alone and beside others. Only where its answer goes
// is its own (card-answer.ts), and the card says it.
import { openAsk, type Todo } from "./todos";
import type { Interaction } from "./types";

/** `final`: the answer cannot be undone. `fixed`: it is one of those offered, in no words of the owner's own. */
interface Late { todo: Todo; round: string; final: boolean; fixed: boolean }

export const lateOf = (ix: Interaction): Late | undefined => (ix as Interaction & { late?: Late }).late;

// the same one for the same to-do, as every card has its own
const made = new WeakMap<Todo, Interaction>();

/** The question `todo` waits for an answer to, if this page may give it. */
export function lateQuestion(todo: Todo): Interaction | undefined {
  const known = made.get(todo);
  if (known) return known;
  const ask = openAsk(todo), answer = todo.view?.actions?.find((action) => action.kind === "answer_question");
  if (todo.view?.attention?.state !== "actionable" || !answer?.round || !ask) return undefined;
  const fixed = answer.form_ref !== "ask.questions";
  const questions = !fixed ? ask.questions ?? []
    : ask.options?.length ? [{ question: ask.question || ask.verdict, recommend: ask.recommend, options: ask.options.map(({ label, leads_to }) => ({ label, description: leads_to })) }] : [];
  if (!questions.length) return undefined;
  const late: Late = { todo, round: answer.round, final: Boolean(answer.requires_confirm), fixed };
  // no conversation has it any more: neither an Agent's page nor its rights say who may answer it
  const ix = { id: todo.id, kind: "question", machine_id: "", session_id: "", manager: todo.manager, created_at: answer.round, questions, late } as Interaction;
  made.set(todo, ix);
  return ix;
}

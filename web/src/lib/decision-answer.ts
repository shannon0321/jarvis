// Sends the owner's answer to a decision, from its own card or together with others.
import { clearDecisionDrafts, selectedPreset, setDecisionDraft, type CardDraft } from "./decision-drafts";
import { sendEcho, settleEcho, type Answered } from "./decision-echo";
import { resolveDecision, resolveDecisions, type DecisionAnswer, type Refusal } from "./decision-resolution";
import { DECISIONS_CHANGED } from "./decisions";
import { holdDecision, releaseDecision } from "./seal";
import type { DecisionAction, ExternalDecision } from "./types";

/** An answer as Main shows it (lib/decision-echo.ts). */
export const echoOf = (answer: DecisionAnswer): Answered => {
  const { d, draft } = answer;
  return { id: d.id, version: d.state_hash, tells: [{ id: d.id, question: d.card.title, action_id: draft.selection, answer: choiceOf(answer), todo_id: d.todo_id }] };
};

/** What was chosen, in the words the hub keeps: the owner's own on one line. */
const choiceOf = ({ d, draft }: DecisionAnswer) => selectedPreset(d, draft)?.label ?? draft.customText.trim().replace(/\s+/g, " ");

/** The question stays listed until its answer arrived. One that did not keeps its draft, and the card says why; one that waits
 *  no more is held there too, until the owner has read that (dismissDecision). */
function settle(answer: DecisionAnswer, refused: Refusal | undefined) {
  const { d, draft } = answer;
  if (refused) {
    // nothing said of an earlier try stays beside what is said of this one
    setDecisionDraft(d, { selection: draft.selection, customText: draft.customText, ...refused });
    if (!refused.gone) releaseDecision(d, false);
    return;
  }
  clearDecisionDrafts([d.id]);
  releaseDecision(d, true);
}

const changed = () => window.dispatchEvent(new Event(DECISIONS_CHANGED));

export async function sendDecision(d: ExternalDecision, draft: CardDraft): Promise<{ choice: string; preset?: DecisionAction } | undefined> {
  holdDecision(d);
  const echo = sendEcho([echoOf({ d, draft })]);
  const refused = await resolveDecision({ d, draft });
  settleEcho(echo, new Set(refused && [d.id]));
  settle({ d, draft }, refused);
  changed();
  return refused ? undefined : { choice: choiceOf({ d, draft }), preset: selectedPreset(d, draft) };
}

/** Whether each arrived, in order. */
export async function sendDecisions(answers: readonly DecisionAnswer[]): Promise<boolean[]> {
  if (!answers.length) return [];
  for (const { d } of answers) holdDecision(d);
  const refused = await resolveDecisions(answers);
  answers.forEach((answer, i) => settle(answer, refused[i]));
  changed();
  return refused.map((why) => !why);
}

/** Takes a question that waits no more off the list, with the answer that came too late. */
export function dismissDecision(d: ExternalDecision) {
  clearDecisionDrafts([d.id]);
  releaseDecision(d, false);
}

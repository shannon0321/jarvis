// Answering several of the questions that wait at once: which of them this page can answer beside others, what is chosen on
// each, and sending the chosen ones together. What is chosen is the card's own draft, so every place a card stands agrees.
import { t } from "../i18n";
import { answerCard } from "./card-answer";
import { echoOf, sendDecisions } from "./decision-answer";
import { sendEcho, settleEcho } from "./decision-echo";
import { draftFor, draftReady, getDecisionDraftsSnapshot, setDecisionDraft } from "./decision-drafts";
import { restoreDecisionOptions } from "./decisions";
import { answerBlock } from "./format";
import { answeredFields, clearInteractionDraft, readInteractionDraft } from "./interaction-drafts";
import { lateQuestion } from "./late-question";
import type { OwnerAction } from "./owner-actions";
import { isConnectionApproval, optionDisplay } from "./tool-detail";
import type { ExternalDecision, Interaction, Session } from "./types";

/** A question whose answer can wait beside others: a decision, or an Agent's own question. An approval, a pairing, a
 *  terminal or a task that did not start is answered on its card alone. */
export type StagedAction = Extract<OwnerAction, { kind: "decision" | "interaction" }>;

/** `sessionOf`: the Agent that asks. What this page may not answer for it is only shown. */
export function stagedAction(action: OwnerAction, sessionOf: (ix: Interaction) => Session | undefined): StagedAction | undefined {
  if (action.kind === "decision") return action;
  if (action.kind === "task_action") {
    const interaction = action.action.kind === "question" ? lateQuestion(action.todo) : undefined;
    return interaction && { kind: "interaction", id: action.id, revision: action.revision, interaction };
  }
  if (action.kind !== "interaction") return undefined;
  const ix = action.interaction;
  return ix.kind === "question" && !isConnectionApproval(ix) && !ix.interactive_terminal_id && answerBlock(ix, sessionOf(ix)) === null ? action : undefined;
}

const decisionOf = (d: ExternalDecision) => ({ d: restoreDecisionOptions(d), draft: draftFor(getDecisionDraftsSnapshot(), d) });

/** An answer is chosen or written on it, whole. */
export function isChosen(action: StagedAction): boolean {
  if (action.kind === "interaction") return Boolean(answeredFields(action.interaction, readInteractionDraft(action.interaction)));
  const { d, draft } = decisionOf(action.decision);
  return draftReady(d, draft);
}

/** Takes the choice on it back. */
export function clearChoice(action: StagedAction) {
  if (action.kind === "interaction") return clearInteractionDraft(action.interaction);
  const { d, draft } = decisionOf(action.decision);
  setDecisionDraft(d, { selection: "", customText: draft.customText });
}

/** Sends the answer chosen on each, the decisions in one request. One that did not arrive is back in the tray, where its card says why;
 *  gives back what there is to say of those whose card is gone. */
export async function sendChosen(actions: readonly StagedAction[]): Promise<string[]> {
  const decisions = actions.filter((action) => action.kind === "decision"), asked = actions.filter((action) => action.kind === "interaction");
  const answersTo = ({ interaction: ix }: (typeof asked)[number]) => answeredFields(ix, readInteractionDraft(ix)) ?? {};
  const echo = sendEcho(actions.map((action) => action.kind === "decision" ? echoOf(decisionOf(action.decision))
    // an Agent's card can ask several
    : { id: action.id, version: action.revision, tells: Object.entries(answersTo(action)).map(([question, answer]) => ({ id: action.id, question, answer: optionDisplay(answer).text })) }));
  const [sent, answered] = await Promise.all([
    sendDecisions(decisions.map((action) => decisionOf(action.decision))),
    Promise.all(asked.map((action) => answerCard(action.interaction, { answers: answersTo(action) }))),
  ]);
  // one that somebody else had answered is not this answer's
  settleEcho(echo, new Set([...decisions.filter((_, i) => !sent[i]), ...asked.filter((_, i) => { const r = answered[i]; return !r.ok || r.already; })].map(({ id }) => id)));
  return answered.flatMap((r) => r.ok ? r.already ? t("chat-interactions.already_answered") : [] : r.shown ? [] : r.error);
}

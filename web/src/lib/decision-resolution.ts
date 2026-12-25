import { ApiError, api, enc, errorText, isTransient } from "./api";
import { t } from "../i18n";
import { DECISION_CUSTOM_ACTION, type CardDraft } from "./decision-drafts";
import type { ExternalDecision } from "./types";

export interface DecisionAnswer { d: ExternalDecision; draft: CardDraft }
/** Why an answer did not go through, for the card. `gone`: somebody was faster, and the question waits no more.
 *  `details`: what got in the way, in words, where `error` only says that it did not arrive. */
export interface Refusal { error: string; details?: string; gone?: true }

/** The most the hub's assistant takes at once (server/internal/assistant/decisions maxBatch). */
const BATCH = 20;

/** Somebody was faster or the question changed, else it was not delivered, which sending it again may settle. */
function refusal(code: string | undefined, away = false, why?: string): Refusal {
  if (code === "decision_not_pending") return { error: t("decisions.not_pending"), gone: true };
  if (code === "decision_state_changed") return { error: t("decisions.changed") };
  return { error: t(away ? "decisions.not_delivered_away" : "decisions.not_delivered"), details: why };
}
const refusalOf = (e: unknown) => refusal(e instanceof ApiError ? e.code : undefined, isTransient(e), errorText(e));

const pickOf = ({ d, draft }: DecisionAnswer) => ({
  action_id: draft.selection,
  ...(draft.selection === DECISION_CUSTOM_ACTION ? { custom_text: draft.customText.trim() } : {}),
  expected_state_hash: d.state_hash,
});

/** Sends one answer: why it was refused, or nothing once it is in. */
export async function resolveDecision(answer: DecisionAnswer): Promise<Refusal | undefined> {
  try {
    await api(`/decisions/${enc(answer.d.id)}/resolve`, { method: "POST", json: pickOf(answer) });
  } catch (e) {
    return refusalOf(e);
  }
}

/** Sends several in one request, so that whoever waits for more than one of them hears of them once. What became of each, in
 *  order, as resolveDecision says it. */
export async function resolveDecisions(answers: readonly DecisionAnswer[]): Promise<(Refusal | undefined)[]> {
  const out: (Refusal | undefined)[] = [];
  for (let from = 0; from < answers.length; from += BATCH) {
    const part = answers.slice(from, from + BATCH);
    try {
      const { results } = await api<{ results: { id: string; ok: boolean; code?: string }[] }>("/decisions/batch-resolve", { method: "POST", json: { items: part.map((answer) => ({ id: answer.d.id, ...pickOf(answer) })) } });
      const said = new Map(results.map((result) => [result.id, result]));
      out.push(...part.map(({ d }) => said.get(d.id)?.ok ? undefined : refusal(said.get(d.id)?.code)));
    } catch (e) {
      out.push(...part.map(() => refusalOf(e)));
    }
  }
  return out;
}

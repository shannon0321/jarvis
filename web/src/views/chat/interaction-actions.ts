import { t } from "../../i18n";
import { answerCard } from "../../lib/card-answer";
import { sendChosen, type StagedAction } from "../../lib/decision-batch";
import type { Interaction } from "../../lib/types";
import { toast } from "../../ui/atoms";

/** Answers a card: the chat's cards and the overview's quick answers (Home, #4090) send through this. */
export async function resolve(ix: Interaction, body: Record<string, unknown>) {
  const r = await answerCard(ix, body);
  if (!r.ok) r.shown || toast(r.error, "error");
  else if (r.already) toast(t("chat-interactions.already_answered"), "info");
  return r.ok;
}

/** Sends what is chosen on cards of the tray over Main's message box. */
export async function sendFromTray(actions: readonly StagedAction[]) {
  for (const said of await sendChosen(actions)) toast(said, "info");
}

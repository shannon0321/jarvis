// What a permission card is answered with from outside the card (a notification's buttons), and which of them only its own
// form can answer.
import { t } from "../i18n";
import type { Resolution } from "./answered";
import { isConnectionApproval, isLauncherApproval, isSecretHandoff } from "./tool-detail";
import type { Interaction } from "./types";

/** A permission card only its own form can allow: it has fields to fill in (#4987) or a hand-off card (#3962),
 *  approved only on the card. Its quick paths (a row's answers, a notification's buttons) open the chat instead. */
export function needsFieldValues(ix: Interaction): boolean {
  return ix.kind === "permission" && (!!ix.fields?.length || isSecretHandoff(ix) || isConnectionApproval(ix) || isLauncherApproval(ix));
}

/** What a permission card's "Allow" sends. */
export const allowBody = (): Resolution => ({ allow: true });
/** What a permission card's "Deny" sends: the agent reads the message. */
export const denyBody = (): Resolution => ({ allow: false, message: t("chat-interactions.denied_message") });

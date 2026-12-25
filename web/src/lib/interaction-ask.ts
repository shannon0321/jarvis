// Lightweight interaction summary helpers kept outside lib/inbox.ts so first-screen and chat code do not pull in the inbox store.
import { t } from "../i18n";
import { interactionAgentName } from "./agent-kind";
import type { Interaction } from "./types";

/** What it waits for: "Claude is asking you", "Plan waiting for your approval"…; Persona's ask_user and other agents by
 *  name: the card's own name for an agent the app doesn't know (a runtime's label for it, #8142), never its id. */
export function interactionTitle(ix: Interaction): string {
  if (ix.kind === "question" && (ix.tool_name === "ask_user" || ix.assistant_question === "waiting" || ix.assistant_question === "later")) {
    return t("lib-interaction-ask.ix_persona_asks");
  }
  const name = interactionAgentName(ix.agent, ix.agent_label);
  if (name && ix.kind === "question") return t("lib-interaction-ask.ix_named_asks", { name });
  if (name && ix.kind === "permission") return t("lib-interaction-ask.ix_named_permission", { name });
  if (ix.kind === "elicitation") return ix.elicitation?.mode === "url" ? t("lib-interaction-ask.ix_elicitation_url") : t("lib-interaction-ask.ix_elicitation_form");
  return { question: t("lib-interaction-ask.ix_claude_asks"), plan: t("lib-interaction-ask.ix_plan"), permission: t("lib-interaction-ask.ix_permission"), screen: t("lib-interaction-ask.ix_screen") }[ix.kind];
}

/** What it asks, in a line. */
export function interactionAsk(ix: Interaction): string {
  const input = ix.tool_input as { description?: unknown; command?: unknown } | undefined;
  const str = (v: unknown) => (typeof v === "string" ? v : "");
  switch (ix.kind) {
    case "question":
      return ix.questions?.[0]?.question || ix.summary || "";
    case "permission":
      return ix.summary || str(input?.description) || str(input?.command) || ix.tool_title || ix.tool_name || "";
    case "screen":
      return ix.dialog?.question || ix.summary || "";
    case "elicitation":
      return ix.elicitation?.message?.trim() || ix.summary || "";
    default:
      return ix.summary || "";
  }
}

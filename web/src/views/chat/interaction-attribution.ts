import { t } from "../../i18n";
import { clock } from "../../lib/format";
import { lateOf } from "../../lib/late-question";
import { isSide } from "../../lib/side-fold";
import { openAsk } from "../../lib/todos";
import type { Interaction } from "../../lib/types";

const FROM_MAX = 48;

/** "From subagent · <type>" for a subagent's card, its type on one line and cut to FROM_MAX; for a child session's card
 *  on its parent's page (#5120, `folded_under`), the child's title the same way, "From worker · <title>" for a lead's
 *  worker's (#5180, `folded_as`) and "From side session · <title>" for a side session's (#7944); empty otherwise. */
export function permissionFrom(ix: Pick<Interaction, "agent_id" | "agent_type" | "folded_under" | "folded_as" | "session_title">): string {
  const oneLine = (s: string | undefined) => (s ?? "").replace(/\s+/g, " ").trim();
  const name = ix.folded_under ? oneLine(ix.session_title) || t("chat-subagentcard.untitled_task") : ix.agent_id?.trim() ? oneLine(ix.agent_type) : "";
  if (!name || (!ix.folded_under && name.toLowerCase() === "main")) return "";
  const agent = name.length > FROM_MAX ? `${name.slice(0, FROM_MAX - 1)}…` : name;
  if (ix.folded_under && isSide(ix)) return t("lib-elicitation.from_side", { agent });
  return ix.folded_under && ix.folded_as === "worker" ? t("lib-elicitation.from_worker", { agent }) : t("lib-elicitation.from_subagent", { agent });
}

/** What is different about a question that ran out, a sentence to a line: nobody waits for its answer any more, and where that goes now. */
export function lateLines(ix: Interaction): string {
  const late = lateOf(ix), ask = late && openAsk(late.todo);
  if (!late || !ask) return "";
  return [
    !late.fixed && t("chat-interactions.late"),
    late.final && t("chat-interactions.late_final"),
    ask.deadline && ask.default !== "never" && t("chat-interactions.late_deadline", { time: clock(ask.deadline) }),
  ].filter(Boolean).join("\n");
}

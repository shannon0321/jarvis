import { useContext } from "react";
import { t } from "../../i18n";
import { restoreDecisionOptions } from "../../lib/decisions";
import { useMissionPart } from "../../lib/mission-store";
import type { ExternalDecision } from "../../lib/types";
import { StreamSettledBar } from "../../ui/CardFrame";
import { TrayCard } from "../chat/interaction-card-context";
import { DecisionQuestionView } from "./DecisionCards";
import { useDecisionAnswer } from "./use-decision-answers";

/** A decision that waits for the owner. Alone, a click on an answer sends it; beside others it only chooses, and the card's
 *  own button or the foot of the tray (TrayCard) sends. What has to be confirmed is never sent by the click. Sent, it closes
 *  to one line where it stood; in the tray it leaves for Main, which says the rest (cockpit/carry.ts). */
export function DecisionCard({ decision }: { decision: ExternalDecision }) {
  const d = restoreDecisionOptions(decision);
  const tray = useContext(TrayCard);
  const { draft, sending, settled, edit, submit, dismiss } = useDecisionAnswer(d, tray !== null);
  const alone = useMissionPart((mission) => mission.needs.length === 1);
  if (settled) {
    return <StreamSettledBar data={{ "data-decision-settled": d.id }} label={t("decisions.settled_picked", { choice: settled.choice })} summary={d.card.title} time={settled.at} />;
  }
  return <DecisionQuestionView d={d} draft={draft} busy={sending} brief={tray !== null} mode={tray?.sends === "foot" ? "staged" : tray || alone ? "direct" : "own"}
    onEdit={edit} onChosen={tray?.onChosen} onSubmit={(answer) => void submit(answer)} onDismiss={dismiss} />;
}

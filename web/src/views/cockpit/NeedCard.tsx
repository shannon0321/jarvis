import { RoomAnswer } from "../people/RoomAnswer";
import { useEffect } from "react";
import { useColumn } from "../../lib/entry";
import type { InteractiveTerminalWait } from "../../lib/interactive-terminals";
import { useShownManager } from "../../lib/manager-choice";
import type { MissionNeed } from "../../lib/mission";
import { inspectedSession } from "../../lib/panel";
import { hasProof } from "../../lib/proof";
import { A2APairingTray } from "../assistant/A2APairingTray";
import PersonalTaskActionRow from "../assistant/PersonalTaskActionRow";
import { DecisionCard } from "../assistant/TaskDecision";
import TerminalWaitRow from "../assistant/TerminalWaitRow";
import { InteractionCard } from "../chat/InteractionCard";
import { PartBoundary } from "../PartBoundary";
import { TodoActionPanel } from "../TodoActionPanel";
import { useMissionPart } from "./mission-context";
import { ProofStrip, readProof } from "./ProofStrip";
import { useRailControls } from "./rail-context";
import { Recovery } from "./Recovery";

/** The task a card shows the proof of: not for a reminder, nor for work that broke off or never began, which ask nothing
 *  that was checked. */
const judged = ({ action, todo }: MissionNeed) => action.kind === "task_action" && action.action.kind !== "question" ? undefined : todo;

/** The card that answers one question, in the tray over the message box. Over it, how its task stands (ProofStrip.tsx). */
export function NeedBody({ need, onTerminal }: { need: MissionNeed; onTerminal: (terminal: InteractiveTerminalWait) => void }) {
  const { action } = need;
  const manager = useShownManager();
  const todo = judged(need), column = useColumn(), { stands, floating, agent } = useRailControls();
  // the column beside the card may show the same task's page, where its proof stands already
  const onPage = todo && (stands || floating) && column.task?.id === todo.id && !column.panel && !inspectedSession(column, agent);
  // the asks behind this one are read ahead, so that each comes whole
  const needs = useMissionPart((mission) => mission.needs);
  useEffect(() => needs.forEach((other) => {
    const task = judged(other);
    if (task) readProof(task);
  }), [needs]);
  let body;
  switch (action.kind) {
    case "interaction": body = <InteractionCard ix={action.interaction} />; break;
    case "room_question": body = <div className="flex flex-wrap items-center justify-between gap-2 p-2 text-meta">
      <span className="min-w-0 [overflow-wrap:anywhere]">{action.prompt.text} {action.prompt.if_yes}</span>
      <RoomAnswer room={action.room} line={action.id} />
    </div>; break;
    case "decision": body = <DecisionCard decision={action.decision} />; break;
    case "task_action":
      body = action.action.kind === "personal" ? <PersonalTaskActionRow todo={action.todo} revision={action.revision} />
        : action.action.kind === "recovery" ? <Recovery todo={action.todo} interrupted={action.action.id === "interrupted"} />
        : <TodoActionPanel todo={action.todo} />;
      break;
    case "pairing": body = <A2APairingTray items={[action.pairing]} manager={manager} />; break;
    case "terminal_input": body = <TerminalWaitRow terminal={action.terminal} onOpen={() => onTerminal(action.terminal)} />; break;
    default: { const exhaustive: never = action; return exhaustive; }
  }
  return <PartBoundary resetKey={need.key}>{todo && !onPage && hasProof(todo) && <ProofStrip todo={todo} compact />}{body}</PartBoundary>;
}

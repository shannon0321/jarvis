import type { InteractiveTerminalWait } from "../../lib/interactive-terminals";
import { useShownManager } from "../../lib/manager-choice";
import type { MissionNeed } from "../../lib/mission";
import { A2APairingTray } from "../assistant/A2APairingTray";
import PersonalTaskActionRow from "../assistant/PersonalTaskActionRow";
import { DecisionCard } from "../assistant/TaskDecision";
import TerminalWaitRow from "../assistant/TerminalWaitRow";
import { InteractionCard } from "../chat/InteractionCard";
import { PartBoundary } from "../PartBoundary";
import { TodoActionPanel } from "../TodoActionPanel";
import { Recovery } from "./Recovery";

/** The card that answers one question, in the tray over the message box. */
export function NeedBody({ need, onTerminal }: { need: MissionNeed; onTerminal: (terminal: InteractiveTerminalWait) => void }) {
  const { action } = need;
  const manager = useShownManager();
  let body;
  switch (action.kind) {
    case "interaction": body = <InteractionCard ix={action.interaction} />; break;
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
  return <PartBoundary resetKey={need.key}>{body}</PartBoundary>;
}

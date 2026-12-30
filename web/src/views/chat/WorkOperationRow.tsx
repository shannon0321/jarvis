import type { RoomReceipt } from "../../lib/room-activity";
import { WorkFeedCard } from "../assistant/WorkFeedCard";
import type { WorkOperation } from "../../lib/work-operation";
import { A2ACard } from "./A2ACard";
import { ScheduleActionCard } from "./ScheduleActionCard";
import { WorkToolCard } from "./WorkToolCard";

export function WorkOperationRow({ operation, mid, healed, receipt }: { operation: WorkOperation; mid: string; healed?: boolean; receipt?: RoomReceipt }) {
  let body;
  switch (operation.card) {
    case "collaboration": body = <A2ACard operation={operation} mid={mid} healed={healed} receipt={receipt} />; break;
    case "schedule": body = <ScheduleActionCard operation={operation} />; break;
    case "dispatch": body = <WorkToolCard operation={operation} healed={healed} />; break;
    case "handoff": body = <WorkFeedCard operation={operation} />; break;
    default: { const exhaustive: never = operation; return exhaustive; }
  }
  return <div data-work-operation={operation.id} data-work-kind={operation.kind} data-work-outcome={operation.outcome} data-work-evidence={operation.evidence}>{body}</div>;
}

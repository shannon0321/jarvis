import type { AgentState } from "../../lib/types";
import { STATE_LABEL, stateName } from "../../lib/state-labels";
import { StatusMark } from "../StatusMark";

/** A state as a word in a pill; `awaiting`: seen and awaiting the user's reply, a quiet pending mark (#5096). */
export function StatePill({ state, awaiting = false, dot = true }: { state: AgentState; awaiting?: boolean; /** false beside a dot that already says the state (an Agent's header, #3956): the words alone */ dot?: boolean }) {
  const tone: Record<AgentState, string> = {
    needs_you: "bg-field text-attention",
    working: "bg-field text-status-working",
    unread: "bg-green-tint text-green",
    idle: "bg-field text-ink-2",
    offline: "bg-field text-ink-3",
    unknown: "bg-field text-ink-3",
  };
  const reply = awaiting && state === "idle";
  const marked = dot && (state === "working" || state === "needs_you");
  return (
    <span className={`inline-flex h-5.5 shrink-0 items-center gap-1.5 whitespace-nowrap rounded-chip ${marked ? "pl-2.5 pr-2" : "px-2"} text-label leading-none font-medium tracking-[-0.005em] transition-colors duration-150 ${reply ? "bg-field text-green" : tone[state]}`} data-state-pill="">
      {marked && <StatusMark state={state} size="sm" label={false} />}
      {reply ? stateName("awaits_reply") : STATE_LABEL[state]}
    </span>
  );
}

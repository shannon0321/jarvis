// What the chat hands down to its rows without threading props through every step: the background tasks and their
// calls (to badge a call that went to the background and name a notice's call), the subagents (their cards), the
// workflow runs' calls (their cards), the items that came in live (their words fade in), and the key the open / closed
// state is kept under, and where the child sessions' cards go.
import { createContext, useContext } from "react";
import type { ChildPlace } from "../../lib/child-cards";
import type { ExternalOrigin } from "../../lib/conversation-origins";
import { emptyTaskIndex, type TaskIndex } from "../../lib/tasks";
import type { Subagent } from "../../lib/types";
import { NO_WORKFLOW_CALLS, type WorkflowCalls } from "../../lib/workflows";
import type { WorkLineStyle } from "../../lib/work-groups";

export interface ChatContextValue {
  tasks: TaskIndex;
  /** Monotonic click times for sends from this view, indexed by the echoed message ID. */
  localSendTimes?: ReadonlyMap<string, number>;
  /** The session's subagents, by the tool_use_id of the call that launched them. */
  subagents: Subagent[];
  /** Prefixes the keys of what the reader opened (expanded.ts): one chat's groups do not open another's. */
  scope: string;
  /** Brings the call with this tool_use_id into view, opening the groups it is folded in (a background task's
   *  "Jump to the step that started it"). */
  jumpToCall?: (call: string) => void;
  /** The Workflow calls whose run the hub lists (#3434): they draw the run's card, and a running one stays out of the
   *  folded work. Only which runs there are, not their progress (each card reads that), so it seldom changes. */
  workflowCalls?: WorkflowCalls;
  /** Conversation identity; both styles share the collapsed work-line default (#2602). */
  lineStyle?: WorkLineStyle;
  /** Whether this chat is a Supervisor Agent's own session, shared by transcript projection and message rendering. */
  supervisor?: boolean;
  /** Its supervisor or Main is at work on it, which a line at the chat's end says (WorkerSupervisionCard.tsx). */
  handedOn?: boolean;
  /** What runs the chat's subagents, as its agent is called ("Claude Code", "Codex", a runtime's provider label, #8142);
   *  unset: Claude Code. */
  harness?: string;
  /** The message an extension opened this conversation with and where it came from (#3758, `externalOpening`), with
   *  the extension that opened it (`openerOf`) and the conversation's manager, so its mark is the rows' (#10358). */
  opening?: { id: string; origin: ExternalOrigin; opened_by?: string; manager?: string };
  /** The child sessions drawn as cards in this chat (#5120, lib/child-cards.ts), by the exchange each sits in. The same
   *  map while none moved: a child's own updates redraw only its card. */
  children?: ReadonlyMap<string, ChildPlace[]>;
  /** The chat is drawn inside another page's panel (the Team panel's worker, ChatView `embedded`): what would open in
   *  the side panel opens in place instead, since that panel is the one it is drawn in (a workflow card, #5421). */
  embedded?: boolean;
}

export const ChatContext = createContext<ChatContextValue>({ tasks: emptyTaskIndex(), subagents: [], scope: "", workflowCalls: NO_WORKFLOW_CALLS });

export function useChatContext() {
  return useContext(ChatContext);
}


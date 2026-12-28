import type { BriefCriterion, BriefEvent, BriefResult, TaskBrief } from "./brief";
import type { ViewAction } from "./extension-wire";
import type { FeedItem, PlanTask, TaskPlan, TaskWorkspace } from "./feed";
import { boolean, id, list, number, oneOf, record, sequence, shape, string } from "./wire-guards";

const key = (value: unknown): value is string => id(value) && !Object.hasOwn(Object.prototype, value);
const time = (value: unknown): value is string => string(value)
  && /^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d+)?(?:Z|[+-]\d\d:\d\d)$/.test(value)
  && Number.isFinite(Date.parse(value));
const strings = list(string);
const stringMap = (value: unknown): value is Record<string, string> => record(value) && Object.values(value).every(string);
const optionalBranch = shape<{ branch?: string }>({}, { branch: string });

const workspaceModes = oneOf("new", "none");
const existingWorkspace = shape<{ existing: string }>({ existing: id });
const newWorkspace = shape<{ new: { branch?: string } }>({ new: optionalBranch });
const backendWorkspace = shape<{ backend: { operation_id: string; host?: string } }>({
  backend: shape<{ operation_id: string; host?: string }>({ operation_id: string }, { host: string }),
});
const containerWorkspace = shape<{ container: { selected_repo_ids?: string[]; operation_id?: string; host?: string } }>({
  container: shape<{ selected_repo_ids?: string[]; operation_id?: string; host?: string }>({}, {
    selected_repo_ids: strings, operation_id: string, host: string,
  }),
});
const workspace = (value: unknown): value is TaskWorkspace =>
  workspaceModes(value) || existingWorkspace(value) || newWorkspace(value) || backendWorkspace(value) || containerWorkspace(value);

const briefRequest = shape<NonNullable<TaskBrief["request"]>>({ text: string, at: string }, {
  truncated: boolean, conversation: string, message_id: string,
});
const briefEvent = shape<BriefEvent>({ at: string, kind: string }, {
  todo_id: string, by: string, change: string, why: string, done_when: strings, expect_minutes: number,
  added: strings, dropped: strings, approval: briefRequest, auto: boolean, act: string, member: string,
  round: number,
});
const briefCriterion = shape<BriefCriterion>({ criterion: string, state: string }, {
  evidence: string, change: string, changed_at: string,
});
const briefResult = shape<BriefResult>({ at: string, criteria: list(briefCriterion) }, {
  todo_id: string, by: string, verdict: string, also_done: strings,
});
const brief = shape<TaskBrief>({ id, created_at: string, started_by: string }, {
  request: briefRequest, trigger: string, trigger_title: string, reason: string, conversation: string,
  done_when: strings, expect_minutes: number, reconstructed: boolean,
  handover: string, log: list(briefEvent), result: briefResult, criteria: strings,
  expect_minutes_now: number, clock_at: string, due_at: string, overdue_at: string,
});

const planTask = shape<PlanTask>({ title: string, prompt: string, machine: string, cwd: string }, {
  workspace,
  workspace_resolved: shape<NonNullable<PlanTask["workspace_resolved"]>>({ machine: string, path: string }, {
    branch: string, workspace_id: string, created: boolean,
  }),
  launcher: string, model: string, tier: string, permission: string, ultracode: boolean,
  auto_supervisor: boolean, effort: string, todo_id: key,
  started_agents: list(shape<{ machine_id: string; session_id: string }>({ machine_id: key, session_id: key })), wake: string, new_agent: string, reuse_todo: key, related_to: strings, after: strings,
  queue: shape<NonNullable<PlanTask["queue"]>>({}, { claimed: boolean, blockers: strings }),
  error: string, error_code: string, error_args: stringMap, retry_with: strings, brief,
});
const plan = shape<TaskPlan>({ id: key, conversation: key, tasks: list(planTask), state: oneOf("started", "dismissed") }, {
  space: string, manager: key, created_at: time,
});

const feedItem = shape<FeedItem>({ id, conversation: key, at: time,
  kind: oneOf("plan", "task", "answered", "receipt", "routed", "review", "report", "notice", "brief", "rule", "memory"),
}, { after_seq: sequence, ref: key, body: record });

export function isFeedItem(value: unknown): value is FeedItem {
  if (!feedItem(value)) return false;
  const embedded = value.body?.plan;
  return value.kind !== "plan" || embedded === undefined
    || (plan(embedded) && embedded.id === value.ref && embedded.conversation === value.conversation);
}

export function decodeFeedEvent(frame: Record<string, unknown>): FeedItem | undefined {
  const { item, conversation, manager } = frame;
  if (isFeedItem(item) && (conversation === undefined || conversation === item.conversation)
    && (manager === undefined || key(manager))) return item;
}

export function decodePlanEvent(frame: Record<string, unknown>): TaskPlan | undefined {
  const incoming = frame.plan;
  if (plan(incoming) && (frame.conversation === undefined || frame.conversation === incoming.conversation)
    && (frame.manager === undefined || key(frame.manager))) return incoming;
}

const viewAction = shape<ViewAction>({ key, action: string, client_msg_id: string, status: string, at: string }, {
  page: string, values: stringMap, revision: sequence, error: string, updated_at: string, kind: string,
  version: sequence, text: string,
});

export const FEED_WINDOW_FEATURE = "feed_window_v1";

export interface FeedPage {
  items: FeedItem[];
  plans: TaskPlan[];
  view_actions: ViewAction[];
  view_blocks: string[];
  nextCursor: string | undefined;
  legacyTail: string | undefined;
  order?: "asc" | "desc";
}

/** A missing cursor on the opening page identifies the old HTTP contract. A non-string cursor is malformed. */
export function decodeFeedPage(value: unknown): FeedPage | undefined {
  if (!record(value)) return;
  const nextCursor = string(value.next_cursor) ? value.next_cursor : undefined;
  if (nextCursor === undefined && Object.hasOwn(value, "next_cursor")) return;
  if (nextCursor === undefined && !Object.hasOwn(value, "items")) return;
  if (value.items != null && !Array.isArray(value.items)) return;
  const rows: unknown[] = value.items ?? [];
  const items = rows.filter(isFeedItem);
  const tail = rows.at(-1);
  // The old protocol advances only from a complete page whose final row decoded.
  const legacyTail = nextCursor === undefined && rows.length === 500 && tail === items.at(-1) ? items.at(-1)?.at : undefined;
  const plans = record(value.plans) ? Object.entries(value.plans).flatMap(([id, row]) => plan(row) && row.id === id ? [row] : []) : [];
  const actions = Array.isArray(value.view_actions) ? value.view_actions : record(value.view_actions) ? Object.values(value.view_actions) : [];
  return {
    items, plans, nextCursor, legacyTail,
    order: value.order === "desc" ? "desc" : undefined,
    view_actions: actions.filter(viewAction),
    view_blocks: Array.isArray(value.view_blocks) ? value.view_blocks.filter(key) : [],
  };
}

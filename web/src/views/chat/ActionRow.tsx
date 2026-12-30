import { RowBoundary } from "./RowBoundary";
// One tool call in a work group, drawn the same for every agent: [kind][verb][what it worked on][›] … [+N -N][status].
// The kind's mark comes from the call's canonical kind, so a command looks the same whether Claude Code, Codex
// or Antigravity ran it. A command and the like open in place (what went in, what came out, in full); an edit
// opens the changes side panel; a read opens the file in the side panel.
import { memo, useId, useMemo, useState } from "react";
import { useExpanded } from "./expanded";
import { diffLines, type Op } from "../../lib/diff-lines";
import { fileName, toolFile } from "../../lib/files";
import { openPanel } from "../../lib/panel";
import { agentTitle } from "../../lib/agent-title";
import { getSession, useStore } from "../../lib/store";
import { shellCallOutcome, taskBadge } from "../../lib/tasks";
import { launchedTaskID } from "../../lib/task-association";
import { ownEntry, personaCall, personaCallTarget, personaSubject, personaToolVerb, SUBJECT_KEYS, toolChip, toolDisplayName, toolLabel } from "../../lib/turn-labels";
import type { Item, ToolOutcome } from "../../lib/types";
import { commandText, itemFacets } from "../../lib/turn-upcast";
import { planProgress, planTodos, toolDurationLabel, toolDurationMs, type Activity, type ToolStep } from "../../lib/work-groups";
import { copyText, cx, IconButton, Spinner } from "../../ui/atoms";
import { Disclosure, DisclosurePanel } from "../../ui/Disclosure";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { CHEVRON_ON_HOVER, CHEVRON_SLOT, CHEVRON_STEP, ROW_CHROME, ROW_HOVER, STATUS_SLOT } from "../../ui/work-row";
import { describeTool } from "../../lib/tool-registry";
import { NARROW, useMedia } from "../../ui/media-query";
import { PathText } from "../../ui/PathLinks";
import { patchDiffs } from "../../lib/tool-detail";
import { changePath, editLines, multiEdits } from "../../lib/turn-changes";
import { useChatContext } from "./chat-context";
import { useFullText } from "./FullText";
import { hasStepDetail, showsResult, StepDetail } from "./StepDetail";
import { useReveal } from "./search-reveal";
import { StepTelemetry } from "./StepTelemetry";
import { Thumb } from "./Steps";
import { t } from "../../i18n";

const ROW = `${ROW_CHROME} items-center ${ROW_HOVER}`;
/** The row's status mark: running, done, or what stopped it. */
const MARK_SLOT = "inline-flex h-[18px] w-4 shrink-0 items-center justify-center";

/** The mark of each canonical tool kind (turn-model-wire.ts ToolKind); a kind a newer node sends is a plain tool. */
const KIND_ICON: Record<string, IconName> = {
  execute: "terminal", read: "read", edit: "pencil", write: "write", delete: "trash", move: "arrowLeftRight",
  search: "search", fetch: "web", web_search: "web", plan: "todo", ask: "chat", mode: "sliders", agent: "agent",
  message: "send", task: "activity", schedule: "clock", workflow: "workflow", artifact: "file", image: "image",
  mcp: "plug", skill: "bolt",
};

/** The mark of each kind of work, on a stretch's line and on the rows of Persona's own tools: the one the app has for the
 *  same thing elsewhere (its page in the navigation, what waits for the owner). */
export const ACTIVITY_ICON: Record<Activity, IconName> = {
  read: "search", run: "terminal", edit: "pencil", web: "web", agent: "agent", plan: "todo",
  agents: "agent", agents_change: "archive", tasks: "todo", tasks_review: "todo", tasks_change: "todo", asked: "ask", report: "send",
  knowledge: "book", knowledge_change: "book", settings: "gear", settings_change: "gear", computers: "machine", chat: "chat", chat_change: "chat", tool: "tool",
};

/** A call's kind mark: what it was by its canonical kind, else by its name (a call from before kinds were sent). */
export function toolKindIcon(use: Item): IconName {
  const own = personaCall(use);
  if (own) return ACTIVITY_ICON[own.tool.did ?? "tool"];
  const kind = itemFacets(use).tool?.kind ?? describeTool(use.tool_name ?? "").kind;
  return ownEntry(KIND_ICON, kind) ?? "tool";
}

const FILE_KINDS = new Set(["read", "edit", "write"]);
/** A call about one web address names it in the colour of a link, as it does a file. */
const ADDRESS = /^https?:\/\/\S+$/;
export const DIFF_TOOLS = new Set(["Edit", "Write", "MultiEdit"]);

/** cindy's verbAggregator (its Chinese wording is the zh-Hans text). */
const VERB: Record<string, string> = {
  Edit: t("chat-actionrow.verb_edit"),
  MultiEdit: t("chat-actionrow.verb_edit"),
  NotebookEdit: t("chat-actionrow.verb_edit"),
  Write: t("chat-actionrow.verb_create"),
  Bash: t("chat-actionrow.verb_run"),
  Read: t("chat-actionrow.verb_read"),
  Glob: t("chat-actionrow.verb_search"),
  Grep: t("chat-actionrow.verb_search"),
  LS: t("chat-actionrow.verb_list"),
  WebFetch: t("chat-actionrow.verb_visit"),
  WebSearch: t("chat-actionrow.verb_visit"),
};

/** Claude Code's newer tools (iOS ToolPresentation.knownVerb, #2986): what each did, then what it was about. */
const DONE: Record<string, string> = {
  TaskList: t("chat-actionrow.verb_task_list"),
  TaskGet: t("chat-actionrow.verb_task_get"),
  TaskStop: t("chat-actionrow.verb_task_stop"),
  KillShell: t("chat-actionrow.verb_task_stop"),
  KillBash: t("chat-actionrow.verb_task_stop"),
  TaskOutput: t("chat-actionrow.verb_task_output"),
  BashOutput: t("chat-actionrow.verb_task_output"),
  SendMessage: t("chat-actionrow.verb_send_message"),
  ListAgents: t("chat-actionrow.verb_list_agents"),
  ScheduleWakeup: t("chat-actionrow.verb_schedule_wakeup"),
  CronCreate: t("chat-actionrow.verb_cron_create"),
  CronList: t("chat-actionrow.verb_cron_list"),
  CronDelete: t("chat-actionrow.verb_cron_delete"),
  RemoteTrigger: t("chat-actionrow.verb_remote_trigger"),
  Monitor: t("chat-actionrow.verb_monitor"),
  LSP: t("chat-actionrow.verb_lsp"),
  EnterWorktree: t("chat-actionrow.verb_enter_worktree"),
  ExitWorktree: t("chat-actionrow.verb_exit_worktree"),
  SendUserFile: t("chat-actionrow.verb_send_file"),
  Artifact: t("chat-actionrow.verb_artifact"),
  PushNotification: t("chat-actionrow.verb_push_notification"),
  ReportFindings: t("chat-actionrow.verb_report_findings"),
  ToolSearch: t("lib-turns.tool_load_tools"), // drawn only where it failed
  WaitForMcpServers: t("chat-actionrow.verb_wait_mcp"),
  ListMcpResourcesTool: t("chat-actionrow.verb_list_mcp_resources"),
  ReadMcpResourceTool: t("chat-actionrow.verb_read_mcp_resource"),
  Skill: t("chat-actionrow.verb_skill"),
};

/** More of a subject than the widest row shows: the row itself cuts it where it ends, with one "…". */
const PARAM_MAX = 200;
const paramText = (text: string) => text.trim().slice(0, PARAM_MAX);

const str = (v: unknown) => (typeof v === "string" ? v.trim() : "");
export interface ActionPresentation {
  /** Localized action verb, except for commands which lead directly with their command. */
  verb?: string;
  param?: { text: string; title?: string };
  /** A file the call worked on: drawn as a chip with its name. */
  file?: string;
}

/** The title of the Agent's chat or the task a call names by its id, followed in the store: a row drawn before the title
 *  is known gets it when it comes. `said`: the task that the line over it is about, whose name stands there. */
export function useTargetTitle(use: Item | undefined, said?: string): string | undefined {
  const target = useMemo(() => {
    const call = use && personaCall(use);
    return call && personaCallTarget(call);
  }, [use]);
  return useStore((s) => !target || target.id === said ? undefined
    : target.of === "todo" ? s.todos.find((todo) => todo.id === target.id)?.title : agentTitle(s, undefined, target.id));
}

/** How a call reads in its row (cindy's describeToolUse + extractDisplayParam). One of Persona's own tools reads as what
 *  it did and to what ("Read task", then the task's title), whichever way it was called. Without `title` (useTargetTitle)
 *  it says what it did alone, never the id. */
export function presentAction(use: Item, outcome?: ToolOutcome, title?: string): ActionPresentation {
  const own = personaCall(use);
  if (own) {
    const about = personaSubject(own, title);
    // a title or a sentence has a start of its own; a command follows its verb as a file does
    return { verb: t(`lib-turns.${own.tool.verb}`), ...(about ? { param: { text: own.tool.did === "run" ? paramText(about) : `· ${paramText(about)}`, title: about } } : {}) };
  }
  const tool = itemFacets(use).tool;
  const name = tool?.name ?? use.tool_name ?? "";
  const inp = (use.tool_input ?? {}) as Record<string, unknown>;
  if (tool?.kind === "execute") {
    const cmd = commandText(inp);
    const desc = str(inp.description);
    return { param: { text: cmd || desc || t("chat-actionrow.verb_run_command"), title: desc || cmd || undefined } };
  }
  if (FILE_KINDS.has(tool?.kind ?? "")) {
    const file = outcome?.files?.[0];
    const path = tool?.locations?.[0]?.path ?? file?.path ?? str(inp.file_path ?? inp.path ?? inp.notebook_path);
    // one written over was there before: an edit
    const over = file && !file.created && (file.adds || file.dels);
    const verb = tool?.kind === "read" ? t("chat-actionrow.verb_read")
      : tool?.kind === "write" && !over ? t("chat-actionrow.verb_create") : t("chat-actionrow.verb_edit");
    return { verb, ...(path ? { file: path, param: { text: paramText(fileName(path)), title: path } } : {}) };
  }
  if (name === "Grep" || name === "Glob") {
    const subject = [str(inp.pattern), str(inp.path) || str(inp.glob)].filter(Boolean).join(" · ");
    return { verb: VERB[name], param: { text: paramText(subject), title: subject } };
  }
  if (name === "WebFetch") return { verb: VERB[name], param: { text: paramText(str(inp.url)), title: str(inp.url) } };
  if (name === "WebSearch") return { verb: VERB[name], param: { text: paramText(str(inp.query)) } };
  if (name === "LS") return { verb: VERB[name], param: { text: paramText(str(inp.path)) } };
  if (tool?.kind === "mcp") {
    // what the call was about: the agent's own one-line summary of it where it sent one (Antigravity's), else its
    // input; a facet made up here for an older item only has its kind's name
    const about = use.facets?.tool?.title?.trim() || toolChip(use);
    // the phone's tools and the former knowledge ones read as their family, then what they did
    const family = personaToolVerb(name);
    if (family) {
      const what = [family.what, about].filter(Boolean).join(" · ");
      return { verb: family.verb, ...(what ? { param: { text: paramText(what), title: name } } : {}) };
    }
    // another server's tool in words ("GitHub · Create issue"), then what it was about
    const what = [toolDisplayName(name), about].filter(Boolean).join(" · ");
    return { verb: t("chat-actionrow.verb_call"), param: { text: paramText(what), title: name } };
  }
  const chip = toolChip(use);
  const done = ownEntry(DONE, name);
  if (done) return { verb: done, ...(chip ? { param: { text: paramText(chip), title: chip } } : {}) };
  return { verb: ownEntry(VERB, name) ?? t("chat-actionrow.verb_call"), param: { text: paramText(chip ? `${toolLabel(name)} · ${chip}` : toolLabel(name)), title: chip || undefined } };
}

/** A plan written whole reads as what it is and how far along it was then, "Update plan 2/3"; one refused or failed
 *  changed nothing, so it says only what it tried. Any other call keeps its own verb and subject. */
export function planUpdate(step: ToolStep): ActionPresentation | undefined {
  const plan = step.result?.facets?.plan ?? step.use.facets?.plan;
  if (plan?.mode !== "replace" && step.use.facets?.tool?.kind !== "plan") return undefined;
  const status = step.result?.outcome?.status;
  if (step.result?.is_error || status === "denied" || status === "blocked") return { verb: t("chat-actionrow.verb_update_plan") };
  const todos = planTodos(step);
  if (!todos.length) return { verb: t("chat-actionrow.verb_update_plan") };
  const { done, total } = planProgress(todos);
  return { verb: t("chat-actionrow.verb_update_plan"), param: { text: `${done}/${total}`, title: todos.map((todo) => todo.content).join("\n") } };
}

/** A call in the words of its row: the live line names the step it is at with them (WorkGroup.tsx). */
export function rowWords(step: ToolStep, title?: string): string {
  const { verb, param } = planUpdate(step) ?? presentAction(step.use, step.result?.outcome, title);
  return [verb, param?.text].filter(Boolean).join(" ");
}

// ── diffs ──

/** A line diff of an edit's old and new text (lib/compare.ts's Myers diff); too big to diff: all out, all in. Its
 *  lines are lib/turn-changes.ts editLines' (a final newline ends the last line where both sides allow it), which the
 *  changed-files card and the hub's folds count the same way. */
export function lineDiff(oldText: string, newText: string): Op[] {
  const [a, b] = editLines(oldText, newText);
  return diffLines(a, b) ?? [...a.map((text) => ({ kind: "del" as const, text })), ...b.map((text) => ({ kind: "add" as const, text }))];
}

/** An edit's changes, one diff per change (MultiEdit has several; Write is all new). */
export function editDiffs(use: Item, outcome?: ToolOutcome): Op[][] | null {
  const kind = itemFacets(use).tool?.kind;
  if (kind !== "edit" && kind !== "write") return null;
  const input = use.tool_input ?? {};
  if (outcome?.patch) return patchDiffs(outcome.patch);
  if (typeof input.diff === "string") {
    const hunks = patchDiffs(input.diff, str(input.change));
    return hunks.length ? hunks : null;
  }
  if (input.edits !== undefined) {
    const edits = multiEdits(input.edits);
    return edits.length ? edits.map(({ old_string, new_string }) => lineDiff(old_string, new_string)) : null;
  }
  if (typeof input.old_string === "string" || typeof input.new_string === "string") {
    return [lineDiff(String(input.old_string ?? ""), String(input.new_string ?? ""))];
  }
  return kind === "write" && typeof input.content === "string" ? [lineDiff("", input.content)] : null;
}

export function diffStats(diffs: Op[][]): { add: number; del: number } {
  let add = 0;
  let del = 0;
  for (const d of diffs) for (const l of d) l.kind === "add" ? add++ : l.kind === "del" && del++;
  return { add, del };
}

/** What a call opens to in place: its input as text. */
export function inlineInput(use: Item): string {
  const tool = itemFacets(use).tool;
  const name = tool?.name ?? use.tool_name ?? "";
  const inp = (use.tool_input ?? {}) as Record<string, unknown>;
  if (tool?.kind === "execute") {
    return [commandText(inp), str(inp.cwd) && `cwd: ${str(inp.cwd)}`].filter(Boolean).join("\n");
  }
  if (name === "Grep") return [`pattern: ${str(inp.pattern)}`, ...["path", "glob", "type", "output_mode"].filter((k) => str(inp[k])).map((k) => `${k}: ${str(inp[k])}`)].join("\n");
  if (name === "Glob") return str(inp.path) ? `${str(inp.pattern)}\nin: ${str(inp.path)}` : str(inp.pattern);
  if (name === "WebFetch") return [str(inp.url), str(inp.prompt)].filter(Boolean).join("\n");
  if (name === "WebSearch") return str(inp.query);
  if (name === "Monitor") return str(inp.command) || str((inp.ws as Record<string, unknown> | undefined)?.url);
  return argumentLines(inp);
}

function inputJSON(value: object, space?: number): string {
  try {
    return JSON.stringify(value, null, space);
  } catch (error) {
    if (!(error instanceof RangeError || error instanceof TypeError)) throw error;
    return t("chat-actionrow.input_unavailable");
  }
}

/** Any other call's input as `key: value` lines, not a JSON dump (iOS ToolArgumentsDetail, #2986): the telling fields
 *  first, then the rest by name; text as written, lists of words joined, anything nested as one line of JSON. */
export function argumentLines(inp: Record<string, unknown>): string {
  const keys = [...SUBJECT_KEYS.filter((k) => Object.hasOwn(inp, k)), ...Object.keys(inp).filter((k) => !SUBJECT_KEYS.includes(k)).sort()];
  const shown = (v: unknown): string => {
    if (typeof v === "string") return v.trim();
    if (v === null) return "null";
    if (Array.isArray(v) && v.every((x) => x === null || typeof x !== "object")) return v.map(String).join(", ");
    if (typeof v === "object") return Object.keys(v).length ? inputJSON(v) : "";
    return String(v);
  };
  return keys.flatMap((k) => {
    const value = shown(inp[k]);
    return value ? [`${k}: ${value}`] : [];
  }).join("\n");
}

interface ActionRowProps {
  conceal?: boolean;
  step: ToolStep;
  running?: boolean;
  mid: string;
  sid: string;
  trace?: boolean;
  inlineEdit?: boolean;
  /** The task that the line over it names (WorkProps.about). */
  about?: string;
}

export const ActionRow = memo(function ActionRow(props: ActionRowProps) {
  return <RowBoundary row={props.step}><ActionContent {...props} /></RowBoundary>;
});

function ActionContent({
  conceal,
  step,
  running,
  mid,
  sid,
  trace,
  inlineEdit,
  about,
}: ActionRowProps) {
  const { use, result, images } = step;
  const tool = itemFacets(use).tool;
  const name = tool?.name ?? use.tool_name ?? "";
  const { tasks, scope } = useChatContext();
  const outcome = result?.outcome;
  const target = useTargetTitle(use, about);
  const p = useMemo((): ActionPresentation => {
    if (!conceal) return planUpdate(step) ?? presentAction(use, outcome, target);
    const own = personaCall(use);
    return { verb: own ? t(`lib-turns.${own.tool.verb}`) : t("lib-work-groups.work") };
  }, [conceal, step, use, outcome, target]);
  const diffs = useMemo(() => editDiffs(use, outcome), [use, outcome]);
  const files = Array.isArray(outcome?.files) ? outcome.files.filter((file) => file != null) : undefined;
  const stats = files?.some((file) => file.adds != null || file.dels != null)
    ? files.reduce((sum, file) => ({ add: sum.add + (file.adds ?? 0), del: sum.del + (file.dels ?? 0) }), { add: 0, del: 0 })
    : diffs ? diffStats(diffs) : null;
  // kept by the chat, not the row (expanded.ts): a row drawn again (a group regrouped, a line rebuilt) stays as the reader left it
  const [open, setOpen] = useExpanded(`${scope}act:${use.id}`);

  const call = use.tool_use_id;
  const executeKind = tool?.kind === "execute";
  const shellOutcome = executeKind ? shellCallOutcome(tasks, call, result) : undefined;
  const sessionRow = shellOutcome?.background && !shellOutcome.terminal ? getSession(mid, sid) : undefined;
  const bgStillRunning = Boolean(
    shellOutcome?.background &&
    !shellOutcome.terminal &&
    shellOutcome.taskId && sessionRow?.background?.some((b) => b.id === shellOutcome.taskId),
  );
  const effectiveRunning = Boolean(running) || bgStillRunning;
  const bg = !executeKind && call && (tasks.started.has(call) || tasks.notes.has(call)) ? taskBadge(tasks.notes.get(call) ?? []) : null;
  const rawOutcomeStatus = outcome?.status ?? (result ? itemFacets(result).tool?.status : undefined);
  const outcomeStatus = shellOutcome ? shellOutcome.terminal ? shellOutcome.outcomeStatus : "background" : rawOutcomeStatus;
  const exitCode = shellOutcome?.exitCode ?? (typeof outcome?.exit_code === "number" ? outcome.exit_code : undefined);
  // refused or interrupted is no error
  const denied = outcomeStatus === "denied" || outcomeStatus === "blocked";
  const stopped = denied || outcomeStatus === "interrupted";
  const error = !stopped && Boolean(
    (shellOutcome?.terminal ? shellOutcome.outcomeStatus === "failed" : result?.is_error) ||
    outcomeStatus === "failed" || outcomeStatus === "timed_out" ||
    (exitCode !== undefined && exitCode !== 0),
  );
  // a call that went on in the background or was stopped did not finish here: its own mark, not a check
  const statusIcon: IconName = error || denied ? "x" : outcomeStatus === "background" ? "clock" : stopped ? "minus" : "check";
  const statusLabel = effectiveRunning ? t("chat-actionrow.status_running")
    : outcomeStatus === "background" ? t("chat-actionrow.status_background")
    : outcomeStatus === "interrupted" ? t("chat-actionrow.status_interrupted")
    : denied ? t("chat-actionrow.status_denied")
    : outcomeStatus === "timed_out" ? t("chat-actionrow.status_timed_out")
    : outcomeStatus === "no_match" ? t("chat-actionrow.status_no_match")
    : error ? t("chat-actionrow.status_error") : t("chat-actionrow.status_done");
  // beside its mark, which alone does not say it: what stopped the call, else the code its command failed with
  const ended = stopped || outcomeStatus === "timed_out" ? statusLabel : exitCode ? t("chat-actionrow.exit_code", { code: exitCode }) : undefined;
  const inlineChange = Boolean(inlineEdit && !trace && diffs?.some((diff) => diff.length));
  const inPlace = trace || inlineChange || !FILE_KINDS.has(tool?.kind ?? "");
  const quietDone = !effectiveRunning && !error && statusIcon === "check";
  // how the call ended, read out after the row's words: inside a button with its own name, the mark is otherwise silent
  const statusId = useId();
  // the call's own elapsed time (#8163): a quiet suffix; on a compact layout one that was not measured, or stands beside a
  // word, is in the hover title alone
  const narrow = useMedia(NARROW);
  const duration = toolDurationLabel(step);
  const took = narrow && (ended || !inlineChange && outcome?.duration_ms == null) ? null : duration;
  const rawDurationMs = toolDurationMs(step);
  const hasTelemetry =
    (rawDurationMs !== null && rawDurationMs > 0) ||
    Boolean(use.usage?.length || result?.usage?.length || (typeof use.ttft_ms === "number" && use.ttft_ms >= 0));
  const stepItems = useMemo(() => [use, result], [use, result]);

  const activate = () => {
    if (trace || inlineChange) return setOpen((o) => !o);
    if (diffs) {
      const path = p.file ?? "";
      const cwd = getSession(mid, sid)?.cwd;
      return openPanel({ kind: "changes", mid, sid, at: { path: path ? changePath(path, cwd) : "", call } });
    }
    if (inPlace) return setOpen((o) => !o);
    const f = toolFile(name, use.tool_input);
    if (f) openPanel({ kind: "file", mid, path: f.path, cwd: getSession(mid, sid)?.cwd, line: f.line });
  };
  const ids = useMemo(() => [use.id, ...(result ? [result.id] : [])], [use.id, result]);
  // a search hit in its input or output (search-reveal.ts): its detail opens in place
  useReveal(scope, ids, () => {
    if (!inPlace || inlineChange || open) return;
    setOpen(true);
    return () => setOpen(false);
  });
  const label = [p.verb, p.param?.text].filter(Boolean).join(" ");
  // on a compact layout the duration stays in the hover title, not in the crowded row
  const rowTitle = [p.param?.title, narrow && duration].filter(Boolean).join(" · ") || undefined;
  // A supervision trace is historical: show the original parameters/result, never today's file in the side panel.
  const detail = open && !trace && hasStepDetail(use);
  const execute = tool?.kind === "execute" && !trace;
  const inputs = (use.tool_input ?? {}) as Record<string, unknown>;
  const input = open && !detail ? trace ? inputJSON(inputs, 2) : execute ? commandText(inputs) : inlineInput(use) : "";
  const cwd = execute ? str(inputs.cwd) : "";
  const description = tool?.kind === "execute" ? str(inputs.description) : "";
  const copyable = execute ? commandText(inputs) : input;
  const full = useFullText(result, mid, sid);
  const rawOutput = result && (trace || showsResult(use, result)) ? full.text : "";
  const output = shellOutcome?.detail && (!rawOutput || Boolean(launchedTaskID(rawOutput))) ? shellOutcome.detail : rawOutput;
  // an edit that failed or was refused changed no lines
  const hasStats = Boolean(!error && !stopped && stats && (stats.add > 0 || stats.del > 0));
  return (
    <div
      className="flex min-w-0 flex-col"
      data-action-row={name}
      data-running={effectiveRunning ? "true" : undefined}
      data-tool-use={call}
      data-items={ids.join(" ")}
    >
      <button
        type="button"
        onClick={activate}
        aria-expanded={inPlace ? open : undefined}
        aria-label={label || name}
        aria-describedby={statusId}
        title={rowTitle}
        className={cx(ROW, "focus-ring-inset", conceal && "min-h-11!")}
      >
        <span aria-hidden data-tool-kind className={cx(STATUS_SLOT, effectiveRunning ? "text-ink" : "transition-colors duration-150 group-hover:text-ink motion-reduce:transition-none")}>
          <Icon name={toolKindIcon(use)} size={15} />
        </span>
        <span
          data-row-words
          className={cx("min-w-0 truncate text-[length:var(--chat-secondary)] transition-colors duration-150 motion-reduce:transition-none", effectiveRunning ? "text-ink" : "text-tool-ink group-hover:text-ink")}
        >
          {p.verb}
          {p.verb && p.param && " "}
          {p.param && (p.file ? <span data-file-chip className="font-mono text-[0.94em] text-accent-ink">{p.param.text}</span>
            : ADDRESS.test(p.param.text) ? <span className="text-accent-ink">{p.param.text}</span> : p.param.text)}
        </span>
        {/* File diffs always show their disclosure affordance. */}
        <span aria-hidden className={cx(CHEVRON_SLOT, !inPlace && CHEVRON_STEP, !inlineChange && !(inPlace && open) && CHEVRON_ON_HOVER)}>
          <Chevron open={inPlace && open} from={inPlace ? "down" : "right"} size={13} />
        </span>
        {/* the mark comes first: the times of all rows end in one column, and nothing moves as a spinner goes. A call that
            simply finished says so only to a screen reader (the row's description); the line itself stays quiet, as Codex's */}
        <span className={quietDone && !hasStats && !took && !bg ? "sr-only" : "ml-auto flex shrink-0 items-center gap-2 pl-2"}>
          <span
            id={statusId}
            role="img"
            aria-label={exitCode !== undefined && exitCode !== 0 ? `${statusLabel} · ${t("chat-actionrow.exit_code", { code: exitCode })}` : statusLabel}
            title={statusLabel}
            data-tool-outcome={outcomeStatus}
            className={cx(
              MARK_SLOT,
              effectiveRunning ? "text-status-working" : error ? "text-red" : "text-tool-ink/60 transition-colors duration-150 group-hover:text-ink motion-reduce:transition-none",
              quietDone && "sr-only",
              ended && "-mr-1",
            )}
          >
            {effectiveRunning ? <Spinner size={12} /> : <Icon name={statusIcon} size={12} />}
          </span>
          {hasStats && stats && (
            <span className="flex shrink-0 gap-1 font-mono text-label font-medium tabular-nums">
              {stats.add > 0 && <span className="text-diff-add-fg">+{stats.add}</span>}
              {stats.del > 0 && <span className="text-diff-del-fg">-{stats.del}</span>}
            </span>
          )}
          {ended && <span data-tool-ended data-tool-exit-code={exitCode} className="shrink-0 whitespace-nowrap font-mono text-label text-tool-ink">{ended}</span>}
          {took && <span data-tool-duration className="shrink-0 whitespace-nowrap font-mono text-label text-tool-ink tabular-nums">{ended && "· "}{took}</span>}
          {bg && <span className={cx("shrink-0 rounded-[4px] px-1 text-submeta font-medium whitespace-nowrap", bg.failed ? "bg-red-tint text-red" : "bg-field text-ink-2")}>{bg.text}</span>}
        </span>
      </button>
      {inlineChange && open && diffs && (
        <div className="mx-3 mb-2.5 overflow-x-auto" data-inline-edit-diff><DiffBlocks diffs={diffs} /></div>
      )}
      {images.length > 0 && (
        <div className="flex min-w-0 flex-wrap gap-1.5 py-2 pl-8">
          {images.map((im) => (
            <Thumb key={im.id} item={im} name={images.length === 1 && p.file ? fileName(p.file) : undefined} mid={mid} sid={sid} />
          ))}
        </div>
      )}
      {inPlace && !inlineChange && (
        <Disclosure open={open}>
          <DisclosurePanel>
            <div className={cx("mt-1 mb-2.5 cursor-text select-text", !conceal && "ml-1.5 overflow-hidden rounded-[12px] bg-inset/80 shadow-[inset_0_0_0_1px_var(--line-strong)]")} data-inline-detail>
              <div className="flex min-h-9 items-center gap-2 pr-1.5 pl-3.5">
                <span data-card-title className="shrink-0 text-label font-medium text-ink-2">{execute ? t("chat-actionrow.card_shell") : p.verb || toolLabel(name)}</span>
                {description && <span data-card-about className="min-w-0 truncate text-label text-tool-ink" title={description}>{description}</span>}
                {copyable && <IconButton icon="copy" label={t("chat-actionrow.copy_call")} size={26} iconSize={13} className="ml-auto shrink-0" onClick={() => void copyText(copyable)} />}
              </div>
              <div className={cx("pb-2 font-mono text-ink", conceal ? "text-[length:var(--chat-secondary)]" : "px-3.5 text-label leading-[18px]")}>
                {hasTelemetry && (
                  <StepTelemetry items={stepItems} durationMs={rawDurationMs} className="mb-2 border-b border-line/60 pb-1.5" />
                )}
                {detail && (
                  <div className="font-sans">
                    <StepDetail use={use} result={result} />
                  </div>
                )}
                {input && <pre className="m-0 whitespace-pre-wrap [overflow-wrap:anywhere]">{execute ? `$ ${input}` : <PathText text={input} />}</pre>}
                {execute && cwd && <div className="mt-0.5 truncate text-tool-ink" title={cwd}>{cwd}</div>}
                {output && (
                  <>
                    {(input || detail) && <div className="my-2.5 h-px bg-line/60" />}
                    <pre className={cx("m-0 whitespace-pre-wrap [overflow-wrap:anywhere]", error ? "text-red" : "text-tool-ink")}>{output}</pre>
                    {full.more}
                  </>
                )}
                {!input && !detail && !output && <span className="font-sans text-tool-ink">{t("chat-actionrow.no_content")}</span>}
              </div>
              <div data-card-status={outcomeStatus ?? (effectiveRunning ? "running" : "done")} className={cx("flex items-center justify-end gap-1.5 px-3.5 pb-2.5 text-label", error ? "text-red" : "text-tool-ink")}>
                {effectiveRunning ? <Spinner size={11} /> : <Icon name={statusIcon} size={12} />}
                <span>{statusLabel}</span>
                {/* the code a command reported, zero too: the row says only one that failed */}
                {exitCode !== undefined && <span data-tool-exit-code={exitCode} className="font-mono">· {t("chat-actionrow.exit_code", { code: exitCode })}</span>}
              </div>
            </div>
          </DisclosurePanel>
        </Disclosure>
      )}
    </div>
  );
}

/** How many lines of a diff are drawn before the rest is asked for: a new file can have thousands, three elements each. */
export const DIFF_FOLD_LINES = 400;

/** The first `max` lines of an edit's changes (cut inside the change they end in), and how many lines that leaves out. */
export function foldDiffs(diffs: Op[][], max = DIFF_FOLD_LINES): { shown: Op[][]; hidden: number } {
  const total = diffs.reduce((n, d) => n + d.length, 0);
  if (total <= max) return { shown: diffs, hidden: 0 };
  const shown: Op[][] = [];
  let left = max;
  for (const d of diffs) {
    if (left <= 0) break;
    shown.push(d.slice(0, left));
    left -= d.length;
  }
  return { shown, hidden: total - max };
}

export function DiffBlocks({ diffs }: { diffs: Op[][] }) {
  const [whole, setWhole] = useState(false);
  const { shown, hidden } = whole ? { shown: diffs, hidden: 0 } : foldDiffs(diffs);
  return <>{shown.map((d, n) => (
    <div key={n} className="min-w-fit overflow-hidden rounded-[10px] bg-inset/60 py-1 font-mono text-label leading-[1.6]">
      {d.map((l, i) => (
        <div key={i} className={cx("flex min-w-fit pr-3", l.kind === "add" && "bg-diff-add-bg", l.kind === "del" && "bg-diff-del-bg")} data-diff-line={l.kind}>
          <span className={cx("w-6 shrink-0 text-center select-none", l.kind === "add" ? "text-diff-add-fg" : l.kind === "del" ? "text-diff-del-fg" : "text-ink-3")}>{l.kind === "add" ? "+" : l.kind === "del" ? "−" : " "}</span>
          <span className="whitespace-pre text-ink">{l.text || " "}</span>
        </div>
      ))}
    </div>
  ))}
  {hidden > 0 && <button type="button" data-diff-more onClick={() => setWhole(true)}
    className="touch-hit sticky left-0 self-start rounded-control px-2 py-1 text-label font-medium text-accent-ink hover:bg-hover">
    {t("chat-actionrow.show_all_lines", { count: hidden + DIFF_FOLD_LINES })}
  </button>}</>;
}

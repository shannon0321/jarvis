// Pure entity reference recognition, context filtering, AST transformation, and
// local store matching for main-chat assistant replies (to-dos, agents,
// decisions, and task plans). Zero transport/store imports keep this module
// pure and cache-friendly: cached Markdown ASTs hold only entity kind & raw ID,
// while EntityReference subscribes to live store updates at render time.

import { sessionTitle, stateOf } from "./format";
import { defaultManager, sameManager } from "./manager-choice";
import { matchMachineRef, matchSessionPrefix } from "./session-link";
import type { TaskPlan } from "./feed";
import { isClosed, type Todo } from "./todos";
import type {
  EntityReferenceCandidate,
  EntityReferenceKind,
  ExternalDecision,
  Machine,
  Session,
} from "./types";

export type { EntityReferenceCandidate, EntityReferenceKind };

export interface EntityRef {
  kind: EntityReferenceKind;
  /** Exact source text as written in Markdown (preserved verbatim when rendering). */
  raw: string;
  /** Normalized lookup identifier (session part for `machine/session`, else `raw`). */
  id: string;
  /** Explicit machine prefix when written as `machine/session`. */
  machine?: string;
  /** True only for bare 8-char hex tokens requiring explicit agent context and a real session hit. */
  bareHex?: boolean;
  start: number;
  end: number;
}

export interface EntityRefParseOptions {
  /** Surrounding clause/paragraph/table-header text used for bare-hex context checks. */
  contextText?: string;
  /** Immediate sibling text preceding an inline code span (same clause wins over later clauses). */
  beforeText?: string;
  /** Immediate sibling text following an inline code span. */
  afterText?: string;
  /** True on the trailing leaf of a streaming reply whose last character is an identifier char. */
  streamingOpenTail?: boolean;
}

export interface LocalEntitySnapshot {
  todos: readonly Todo[];
  sessions: readonly Session[];
  archivedSessions: readonly Session[];
  machines: readonly Machine[];
  decisions: readonly ExternalDecision[];
  plans: Readonly<Record<string, TaskPlan>>;
  todosLoaded: boolean;
  sessionsLoaded: boolean;
  sessionsPaged: boolean;
  manager?: string;
}

export interface LocalEntityMatch {
  status: "unique" | "ambiguous" | "unresolved" | "wrong_machine";
  candidate?: EntityReferenceCandidate;
  candidates?: EntityReferenceCandidate[];
  /** True when clicking should lazily query the P1 backend batch resolver. */
  needsRemote: boolean;
  /** Matched live session when unique and available in local store. */
  session?: Session;
  /** Matched local todo when unique. */
  todo?: Todo;
  /** Matched local decision when unique. */
  decision?: ExternalDecision;
  /** Matched local plan when unique. */
  plan?: TaskPlan;
}

// ── Pattern definitions ──────────────────────────────────

const URL_MASK_RE = /(?:https?|persona|file|mailto):\/\/[^\s<>()[\]"'`]+|mailto:[^\s<>()[\]"'`]+/gi;
const WIN_PATH_MASK_RE = /\b[A-Za-z]:\\[^\s"'`<>|]+/g;
// Multi-segment file paths, dot-prefixed paths, absolute paths, or filenames with extensions/line numbers.
const FILE_PATH_MASK_RE = /(?:^|(?<=[\s([{"'`,;:：，、]))(?:(?:\.{1,2}\/|\/)[A-Za-z0-9._~/@+-]+|[A-Za-z0-9._-]+(?:\/[A-Za-z0-9._-]+){2,}|[A-Za-z0-9._-]+\/[A-Za-z0-9._-]+\.[A-Za-z][A-Za-z0-9]{0,7}(?::\d+)?)/g;
const GIT_RANGE_MASK_RE = /\b[0-9a-f]{7,40}\.{2,3}[0-9a-f]{7,40}\b/gi;
const HEX_LITERAL_MASK_RE = /\b0x[0-9a-f]+\b/gi;

// Common path, git-ref, API, and branch prefixes that must never be mistaken for `machine/<8-hex>`.
const NON_MACHINE_PREFIXES = new Set([
  "src", "web", "lib", "app", "cmd", "pkg", "bin", "tmp", "etc", "usr", "var", "opt", "home",
  "dist", "build", "docs", "doc", "test", "tests", "spec", "scripts", "server", "client", "assets",
  "internal", "packages", "node_modules", "vendor", "public", "static", "config", "configs",
  "origin", "upstream", "heads", "tags", "refs", "remotes", "commit", "commits", "tree", "blob",
  "pull", "pulls", "merge_requests", "issues", "mr", "pr", "task", "tasks", "fix", "feat",
  "chore", "refactor", "release", "releases", "hotfix", "feature", "bugfix", "branch",
  "api", "v1", "v2", "v3", "http", "https", "s", "t", "a", "todos", "decisions", "plans",
]);

const PREFIXED_AGENT_INNER = "(?:agy|codex|claude)-[0-9a-f]{8}(?:-[0-9a-f]{4,12})*";
const UUID_INNER = "[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}";
const MACHINE_PREFIX_INNER = "[A-Za-z0-9][A-Za-z0-9._-]{0,63}";

// Combined scanner ordered by priority:
// 1) typed IDs (`todo_`, `odc_`, `plan_`),
// 2) `machine/<prefixed-agent|uuid|8..32hex>`,
// 3) standalone prefixed agent (`agy-...`, `codex-...`, `claude-...`),
// 4) bare 8-char hex (validated strictly with context + real session match).
const CANDIDATE_RE = new RegExp(
  [
    `\\b(todo_[0-9a-f]{8,16})\\b`,
    `\\b(odc_[0-9a-f]{12})\\b`,
    `\\b(plan_[0-9a-f]{12})\\b`,
    `(${MACHINE_PREFIX_INNER})\\/(${PREFIXED_AGENT_INNER}|${UUID_INNER}|[0-9a-f]{8,32})`,
    `\\b(${PREFIXED_AGENT_INNER})\\b`,
    `\\b([0-9a-f]{8})\\b`,
  ].join("|"),
  "gi",
);

const EXACT_TODO_RE = /^todo_[0-9a-f]{8,16}$/i;
const EXACT_DECISION_CODE_RE = /^odc_[0-9a-f]{12}$/i;
const EXACT_PLAN_CODE_RE = /^plan_[0-9a-f]{12}$/i;
const EXACT_PREFIXED_AGENT_CODE_RE = new RegExp(`^${PREFIXED_AGENT_INNER}$`, "i");
const EXACT_MACHINE_AGENT_CODE_RE = new RegExp(`^(${MACHINE_PREFIX_INNER})\\/(${PREFIXED_AGENT_INNER}|${UUID_INNER}|[0-9a-f]{8,32})$`, "i");
const EXACT_BARE_HEX_CODE_RE = /^[0-9a-f]{8}$/i;
const ALL_DIGITS_RE = /^\d+$/;
const IDENT_CHAR_RE = /[A-Za-z0-9_-]/;

// Negative context signals that disqualify bare 8-char hex (Git SHAs, commits, MRs, versions, hashes).
// i18n-ignore: matches user/assistant prose terms for git/commit/version exclusion
const NEGATIVE_BARE_HEX_RE = /(?:^|[^A-Za-z])(?:git|commit|commits|sha|sha1|sha256|hash|digest|checksum|rebase|cherry-pick|merge|head|origin|main|master|branch|tag|diff|patch|rev|revision|version|release|build|mr|pr|pull\s*request|issue)(?:$|[^A-Za-z])|[!#]\d+|\bv\d+(?:\.\d+)?|提交|哈希|基线|合入|版本|分支|校验|发布号/i;

// Positive context signals required before treating a bare 8-char hex as an Agent session candidate.
// i18n-ignore: matches user/assistant prose terms for explicit agent/session context
const POSITIVE_AGENT_CONTEXT_RE = /(?:^|[^A-Za-z])(?:agent|agents|session|sessions|worker|workers|supervisor|subagent|lead|pane|chat|archived|offline)(?:$|[^A-Za-z])|会话|代理|执行|督办|子代理|主对话|归档|离线|机器/i;

interface Span {
  start: number;
  end: number;
}

function collectMasks(text: string): Span[] {
  const spans: Span[] = [];
  for (const re of [URL_MASK_RE, WIN_PATH_MASK_RE, FILE_PATH_MASK_RE, GIT_RANGE_MASK_RE, HEX_LITERAL_MASK_RE]) {
    re.lastIndex = 0;
    let m: RegExpExecArray | null;
    while ((m = re.exec(text)) !== null) {
      if (m[0].length > 0) spans.push({ start: m.index, end: m.index + m[0].length });
    }
  }
  return spans;
}

function isMasked(spans: readonly Span[], start: number, end: number): boolean {
  for (const s of spans) {
    if (start < s.end && end > s.start) return true;
  }
  return false;
}

function hasCleanBoundaries(text: string, start: number, end: number, allowSlashInside = false): boolean {
  const prev = start > 0 ? text[start - 1]! : "";
  const next = end < text.length ? text[end]! : "";
  if (prev && (IDENT_CHAR_RE.test(prev) || prev === "/" || prev === "\\" || prev === "." || prev === "@")) return false;
  if (!allowSlashInside && prev === ":") {
    const beforeColon = start >= 2 ? text[start - 2]! : "";
    if (/[A-Za-z0-9]/.test(beforeColon)) return false;
  }
  if (next && (IDENT_CHAR_RE.test(next) || next === "/" || next === "\\")) return false;
  // Reject filename extensions like `todo_12345678.json` or `deadbeef.go`.
  if (next === "." && end + 1 < text.length && /[A-Za-z0-9]/.test(text[end + 1]!)) return false;
  return true;
}

function validMachineSession(machine: string, session: string): boolean {
  if (EXACT_PREFIXED_AGENT_CODE_RE.test(session) || /^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$/i.test(session)) {
    // Explicit prefixed agent ID or full UUID after `<machine>/`: always keep `machine` so a wrong machine
    // name never falls through to matching the inner agent ID on a different machine.
    return !machine.includes("..") && !/^\d+$/.test(machine);
  }
  // `<machine>/<8..32 hex>`: reject common file/git/branch/API prefixes and pure numbers (e.g. dates).
  if (ALL_DIGITS_RE.test(session)) return false;
  if (NON_MACHINE_PREFIXES.has(machine.toLowerCase())) return false;
  if (machine.includes(".") && !/^[a-z0-9-]+(?:\.[a-z0-9-]+)+$/i.test(machine)) return false;
  return true;
}

const CLAUSE_BREAK_RE = /[。！？；;.\n]/;
const COMMA_BREAK_RE = /[，,。！？；;.\n]/;

function clauseBefore(s: string): string {
  for (let i = s.length - 1; i >= 0; i--) {
    if (COMMA_BREAK_RE.test(s[i]!)) return s.slice(i + 1);
  }
  return s;
}

function clauseAfter(s: string): string {
  for (let i = 0; i < s.length; i++) {
    if (COMMA_BREAK_RE.test(s[i]!)) return s.slice(0, i);
  }
  return s;
}

function sentenceBefore(s: string): string {
  for (let i = s.length - 1; i >= 0; i--) {
    if (CLAUSE_BREAK_RE.test(s[i]!)) return s.slice(i + 1);
  }
  return s;
}

function bareHexContextVerdict(beforeRaw: string, afterRaw: string, headerOrBlock?: string): boolean {
  const beforeClause = clauseBefore(beforeRaw).slice(-48);
  const immediateBefore = beforeClause.slice(-28);
  const afterClause = clauseAfter(afterRaw).slice(0, 16);

  // Immediately preceding negative keyword (e.g. "commit deadbeef", "git sha deadbeef", "MR !42 deadbeef") always wins.
  if (NEGATIVE_BARE_HEX_RE.test(immediateBefore)) return false;
  // Immediately preceding explicit Agent/session cue (e.g. "Agent `deadbeef`", "会话 `deadbeef`") wins over later clauses.
  if (POSITIVE_AGENT_CONTEXT_RE.test(immediateBefore)) return true;

  // Otherwise check the full same-clause context plus optional table column header / parent context.
  const beforeSentence = sentenceBefore(beforeRaw).slice(-64);
  const combined = [headerOrBlock ?? "", beforeSentence, afterClause].filter(Boolean).join(" ");
  if (NEGATIVE_BARE_HEX_RE.test(combined)) return false;
  return POSITIVE_AGENT_CONTEXT_RE.test(combined);
}

function bareHexAllowed(raw: string, text: string, start: number, end: number, extraContext?: string): boolean {
  if (ALL_DIGITS_RE.test(raw)) return false;
  const prev = start > 0 ? text[start - 1]! : "";
  const next = end < text.length ? text[end]! : "";
  if (prev === "#" || prev === "!" || prev === "@" || prev === ":" || prev === "/" || prev === "-" || prev === ".") return false;
  if (next === ":" || next === "/" || next === "-" || next === ".") return false;
  const beforeRaw = text.slice(Math.max(0, start - 64), start);
  const afterRaw = text.slice(end, Math.min(text.length, end + 32));
  return bareHexContextVerdict(beforeRaw, afterRaw, extraContext);
}

/** Finds all valid entity references inside plain prose text (outside URLs, paths, git ranges). */
export function findEntityRefs(text: string, opts?: EntityRefParseOptions): EntityRef[] {
  if (!text) return [];
  const masks = collectMasks(text);
  const out: EntityRef[] = [];
  CANDIDATE_RE.lastIndex = 0;
  let m: RegExpExecArray | null;
  while ((m = CANDIDATE_RE.exec(text)) !== null) {
    const raw = m[0];
    const start = m.index;
    const end = start + raw.length;
    if (opts?.streamingOpenTail && end === text.length) continue;
    if (isMasked(masks, start, end)) continue;

    if (m[1]) {
      if (!hasCleanBoundaries(text, start, end)) continue;
      out.push({ kind: "todo", raw, id: raw.toLowerCase(), start, end });
    } else if (m[2]) {
      if (!hasCleanBoundaries(text, start, end)) continue;
      out.push({ kind: "decision", raw, id: raw.toLowerCase(), start, end });
    } else if (m[3]) {
      if (!hasCleanBoundaries(text, start, end)) continue;
      out.push({ kind: "plan", raw, id: raw.toLowerCase(), start, end });
    } else if (m[4] && m[5]) {
      const machine = m[4];
      const session = m[5];
      if (!hasCleanBoundaries(text, start, end, true)) continue;
      if (!validMachineSession(machine, session)) continue;
      out.push({ kind: "agent", raw, id: session, machine, start, end });
    } else if (m[6]) {
      if (!hasCleanBoundaries(text, start, end)) continue;
      out.push({ kind: "agent", raw, id: raw, start, end });
    } else if (m[7]) {
      if (!hasCleanBoundaries(text, start, end)) continue;
      if (!bareHexAllowed(raw, text, start, end, opts?.contextText)) continue;
      out.push({ kind: "agent", raw, id: raw.toLowerCase(), bareHex: true, start, end });
    }
  }
  return out;
}

/** Parses a whole inline `<code>` span as a single entity reference, or returns null (skipping commands/paths/URLs). */
export function parseCodeEntityRef(codeText: string, opts?: EntityRefParseOptions): EntityRef | null {
  if (!codeText || opts?.streamingOpenTail) return null;
  const trimmed = codeText.trim();
  if (!trimmed || /\s/.test(trimmed)) return null;
  if (URL_MASK_RE.test(trimmed)) {
    URL_MASK_RE.lastIndex = 0;
    return null;
  }
  URL_MASK_RE.lastIndex = 0;
  const start = codeText.indexOf(trimmed);
  const end = start + trimmed.length;
  if (EXACT_TODO_RE.test(trimmed)) {
    return { kind: "todo", raw: trimmed, id: trimmed.toLowerCase(), start, end };
  }
  if (EXACT_DECISION_CODE_RE.test(trimmed)) {
    return { kind: "decision", raw: trimmed, id: trimmed.toLowerCase(), start, end };
  }
  if (EXACT_PLAN_CODE_RE.test(trimmed)) {
    return { kind: "plan", raw: trimmed, id: trimmed.toLowerCase(), start, end };
  }
  const machineMatch = EXACT_MACHINE_AGENT_CODE_RE.exec(trimmed);
  if (machineMatch) {
    const machine = machineMatch[1]!;
    const session = machineMatch[2]!;
    if (!validMachineSession(machine, session)) return null;
    return { kind: "agent", raw: trimmed, id: session, machine, start, end };
  }
  if (EXACT_PREFIXED_AGENT_CODE_RE.test(trimmed)) {
    return { kind: "agent", raw: trimmed, id: trimmed, start, end };
  }
  if (EXACT_BARE_HEX_CODE_RE.test(trimmed)) {
    if (ALL_DIGITS_RE.test(trimmed)) return null;
    if (!bareHexContextVerdict(opts?.beforeText ?? "", opts?.afterText ?? "", opts?.contextText)) return null;
    return { kind: "agent", raw: trimmed, id: trimmed.toLowerCase(), bareHex: true, start, end };
  }
  return null;
}

// ── Rehype AST plugin ────────────────────────────────────

type HNode = {
  type: string;
  tagName?: string;
  value?: string;
  properties?: Record<string, unknown>;
  children?: HNode[];
};

const SKIP_TAGS = new Set(["a", "pre", "math", "script", "style", "entity-ref"]);

function isMathNode(n: HNode): boolean {
  const cls = n.properties?.className;
  if (Array.isArray(cls) && cls.some((c) => typeof c === "string" && /katex|math/.test(c))) return true;
  return Boolean(n.properties?.dataMathPending);
}

function nodeText(n: HNode): string {
  if (n.type === "text") return n.value ?? "";
  return (n.children ?? []).map(nodeText).join("");
}

function markRawTodoLabel(link: HNode) {
  const label = link.children?.length === 1 ? link.children[0] : undefined;
  if (!label || (label.type !== "text" && label.tagName !== "code")) return;
  const raw = nodeText(label);
  if (EXACT_TODO_RE.test(raw)) {
    link.properties = { ...link.properties, dataTodoLabel: raw, dataTodoCode: label.tagName === "code" };
  }
}

function lastNonEmptyLeaf(node: HNode): HNode | null {
  if (node.type === "text") return node.value?.trim() ? node : null;
  if (node.type === "element" && (SKIP_TAGS.has(node.tagName ?? "") || isMathNode(node))) return null;
  if (node.type === "element" && node.tagName === "code") {
    return nodeText(node).trim() ? node : null;
  }
  const kids = node.children ?? [];
  for (let i = kids.length - 1; i >= 0; i--) {
    const found = lastNonEmptyLeaf(kids[i]!);
    if (found) return found;
  }
  return null;
}

function tableHeaders(table: HNode): string[] {
  const headers: string[] = [];
  const walkHead = (n: HNode) => {
    if (n.type !== "element") return;
    if (n.tagName === "tr") {
      const cells = (n.children ?? []).filter((c) => c.type === "element" && c.tagName === "th");
      if (cells.length > 0 && headers.length === 0) {
        for (const cell of cells) headers.push(nodeText(cell).trim());
      }
      return;
    }
    if (n.tagName === "thead" || n.tagName === "tbody") {
      for (const c of n.children ?? []) walkHead(c);
    }
  };
  for (const c of table.children ?? []) walkHead(c);
  return headers;
}

function makeEntityNode(ref: EntityRef, inlineCode: boolean, children: HNode[]): HNode {
  const properties: Record<string, unknown> = {
    dataKind: ref.kind,
    dataRaw: ref.raw,
    dataId: ref.id,
  };
  if (ref.machine) properties.dataMachine = ref.machine;
  if (ref.bareHex) properties.dataBare = "1";
  if (inlineCode) properties.dataCode = "1";
  return {
    type: "element",
    tagName: "entity-ref",
    properties,
    children,
  };
}

/**
 * Rehype plugin that wraps recognized entity references in `<entity-ref>` nodes.
 * Runs after `rehypePathLinks` (so real file paths are already `<a>` and skipped)
 * and before `rehypeLinkedCode`. Stores only entity type and raw ID so cached
 * Markdown trees never hold stale titles or statuses.
 */
export function rehypeEntityReferences(opts?: { streamingOpenTail?: boolean }) {
  return () => (tree: HNode) => {
    const tailLeaf = opts?.streamingOpenTail ? lastNonEmptyLeaf(tree) : null;
    walkNode(tree, "", tailLeaf, undefined);
  };
}

function walkNode(node: HNode, contextText: string, tailLeaf: HNode | null, colHeaders: readonly string[] | undefined) {
  if (!node.children) return;

  if (node.type === "element" && node.tagName === "table") {
    const headers = tableHeaders(node);
    for (const child of node.children) walkNode(child, contextText, tailLeaf, headers);
    return;
  }

  if (node.type === "element" && node.tagName === "tr" && colHeaders) {
    let col = 0;
    for (const child of node.children) {
      if (child.type === "element" && (child.tagName === "td" || child.tagName === "th")) {
        const header = colHeaders[col] ?? "";
        const cellContext = header ? `${header} ${nodeText(child)}` : nodeText(child);
        walkNode(child, cellContext, tailLeaf, undefined);
        col++;
      } else {
        walkNode(child, contextText, tailLeaf, colHeaders);
      }
    }
    return;
  }

  // Derive sibling prose context for inline code spans inside paragraphs/list items/table cells.
  const blockContext =
    node.type === "element" && (node.tagName === "p" || node.tagName === "li" || node.tagName === "td" || node.tagName === "th" || node.tagName === "blockquote" || /^h[1-6]$/.test(node.tagName ?? ""))
      ? [contextText, nodeText(node)].filter(Boolean).join(" ")
      : contextText;

  const out: HNode[] = [];
  for (let i = 0; i < node.children.length; i++) {
    const c = node.children[i]!;
    if (c.type === "text" && c.value) {
      const refs = findEntityRefs(c.value, {
        contextText: blockContext,
        streamingOpenTail: tailLeaf !== null && c === tailLeaf,
      });
      if (refs.length === 0) {
        out.push(c);
        continue;
      }
      let cursor = 0;
      for (const ref of refs) {
        if (ref.start > cursor) out.push({ type: "text", value: c.value.slice(cursor, ref.start) });
        out.push(makeEntityNode(ref, false, [{ type: "text", value: ref.raw }]));
        cursor = ref.end;
      }
      if (cursor < c.value.length) out.push({ type: "text", value: c.value.slice(cursor) });
      continue;
    }
    if (c.type !== "element" || SKIP_TAGS.has(c.tagName ?? "") || isMathNode(c)) {
      if (c.tagName === "a") markRawTodoLabel(c);
      out.push(c);
      continue;
    }
    if (c.tagName === "code") {
      // Pass preceding and following sibling text separately so same-clause cues before the token
      // take priority over unrelated later clauses (e.g. "Agent `deadbeef` committed `aeeb2fc1`").
      const prevText = i > 0 ? nodeText(node.children[i - 1]!).slice(-64) : "";
      const nextText = i + 1 < node.children.length ? nodeText(node.children[i + 1]!).slice(0, 32) : "";
      const ref = parseCodeEntityRef(nodeText(c), {
        contextText,
        beforeText: prevText,
        afterText: nextText,
        streamingOpenTail: tailLeaf !== null && c === tailLeaf,
      });
      out.push(ref ? makeEntityNode(ref, true, [c]) : c);
      continue;
    }
    walkNode(c, blockContext, tailLeaf, colHeaders);
    out.push(c);
  }
  node.children = out;
}

// ── Local index & matching ───────────────────────────────

function todoToCandidate(todo: Todo): EntityReferenceCandidate {
  const done = isClosed(todo);
  const cancelled = todo.supervision?.state === "cancelled" || todo.done_by === "cancelled";
  const status = done ? (cancelled ? "cancelled" : "done") : todo.start_error ? "failed" : todo.supervision?.state || "open";
  const activeAgent = (todo.agents ?? []).find((a) => !a.released_at) ?? todo.agents?.[0];
  return {
    kind: "todo",
    id: todo.id,
    machine_id: activeAgent?.machine_id,
    title: todo.title,
    status,
    done,
    updated_at: todo.updated_at ?? todo.created_at,
  };
}

function sessionToCandidate(s: Session, machines: readonly Machine[]): EntityReferenceCandidate {
  const machine = machines.find((m) => m.id === s.machine_id);
  const offline = Boolean(s.archived || (machine && !machine.online) || stateOf(s) === "offline");
  return {
    kind: "agent",
    id: s.session_id,
    machine_id: s.machine_id,
    machine_name: machine?.name || s.machine_id,
    title: sessionTitle(s),
    status: offline ? "offline" : stateOf(s),
    archived: Boolean(s.archived),
    offline,
    todo_id: s.todo?.id,
    updated_at: s.activity_at || s.updated_at,
  };
}

function decisionToCandidate(d: ExternalDecision): EntityReferenceCandidate {
  return {
    kind: "decision",
    id: d.id,
    title: d.card.title,
    status: d.state,
    todo_id: d.todo_id,
    updated_at: d.updated_at || d.created_at,
  };
}

function planToCandidate(plan: TaskPlan, todos: readonly Todo[]): EntityReferenceCandidate {
  const todoIDs = new Set<string>();
  let title = "";
  for (const task of plan.tasks) {
    if (!title && task.title.trim()) title = task.title.trim();
    if (task.todo_id) todoIDs.add(task.todo_id);
    if (task.reuse_todo) todoIDs.add(task.reuse_todo);
  }
  for (const t of todos) {
    if (t.plan_id === plan.id) {
      todoIDs.add(t.id);
      if (!title && t.title.trim()) title = t.title.trim();
    }
  }
  return {
    kind: "plan",
    id: plan.id,
    title,
    status: plan.state,
    conversation_id: plan.conversation,
    todo_ids: [...todoIDs],
    updated_at: plan.created_at,
  };
}

function dedupeSessions(live: readonly Session[], archived: readonly Session[], manager?: string): Session[] {
  const map = new Map<string, Session>();
  const allowed = (s: Session) => !s.manager || sameManager(s.manager, manager);
  for (const s of live) {
    if (!allowed(s)) continue;
    const key = `${s.machine_id}\0${s.session_id}`;
    if (!map.has(key)) map.set(key, s);
  }
  for (const s of archived) {
    if (!allowed(s)) continue;
    const key = `${s.machine_id}\0${s.session_id}`;
    if (!map.has(key)) map.set(key, { ...s, archived: true });
  }
  return [...map.values()];
}

function compareTodosNewest(a: Todo, b: Todo): number {
  const doneDiff = Number(isClosed(a)) - Number(isClosed(b));
  if (doneDiff !== 0) return doneDiff;
  const ta = Date.parse(a.updated_at || a.created_at || "") || 0;
  const tb = Date.parse(b.updated_at || b.created_at || "") || 0;
  return tb - ta || a.id.localeCompare(b.id);
}

// Every chip of a reply asks the same snapshot, so what costs a pass over all rows is worked out once per list and kept
// with it. That holds because the store replaces a list that changed and never edits one in place.
const perList = <L extends readonly unknown[], V>() => {
  const kept = new WeakMap<L, Map<string, V>>();
  return (list: L, key: string, make: () => V): V => {
    let byKey = kept.get(list);
    if (!byKey) kept.set(list, byKey = new Map());
    let value = byKey.get(key);
    if (value === undefined) byKey.set(key, value = make());
    return value;
  };
};
/** A manager as sameManager reads it now: the roster may name another default after a list came in. */
const scopeKey = (manager?: string) => `${defaultManager()}\0${manager || defaultManager()}`;
const scopedCache = perList<readonly Todo[], readonly Todo[]>();
const todosOfManager = (todos: readonly Todo[], manager?: string) => scopedCache(todos, scopeKey(manager), () => todos.filter((t) => sameManager(t.manager, manager)));
const loweredCache = perList<readonly Todo[], { id: string; todo: Todo }[]>();
const loweredTodos = (todos: readonly Todo[]) => loweredCache(todos, "", () => todos.map((todo) => ({ id: todo.id.toLowerCase(), todo })));
const byIdCache = perList<readonly Todo[], Map<string, Todo>>();
const todosById = (todos: readonly Todo[]) => byIdCache(todos, "", () => {
  const byId = new Map<string, Todo>();
  for (const { id, todo } of loweredTodos(todos)) if (!byId.has(id)) byId.set(id, todo);
  return byId;
});
const archivedSeen = new WeakMap<readonly Session[], number>();
let archivedLists = 0;
const listNo = (list: readonly Session[]) => archivedSeen.get(list) ?? (archivedSeen.set(list, ++archivedLists), archivedLists);
const sessionsCache = perList<readonly Session[], Session[]>();
const sessionsOf = (live: readonly Session[], archived: readonly Session[], manager?: string) =>
  sessionsCache(live, `${listNo(archived)}\0${scopeKey(manager)}`, () => dedupeSessions(live, archived, manager));

/** Resolves one entity reference purely against the current local client snapshot. */
export function resolveLocalEntityRef(
  ref: Pick<EntityRef, "kind" | "raw" | "id" | "machine" | "bareHex">,
  snapshot: LocalEntitySnapshot,
): LocalEntityMatch {
  const scopedTodos = todosOfManager(snapshot.todos, snapshot.manager);

  if (ref.kind === "todo") {
    const lower = ref.id.toLowerCase();
    const exact = todosById(scopedTodos).get(lower);
    if (exact) {
      return { status: "unique", candidate: todoToCandidate(exact), todo: exact, needsRemote: false };
    }
    const prefixed = loweredTodos(scopedTodos).filter((e) => e.id.startsWith(lower)).map((e) => e.todo).sort(compareTodosNewest);
    if (prefixed.length === 1 && snapshot.todosLoaded) {
      return { status: "unique", candidate: todoToCandidate(prefixed[0]!), todo: prefixed[0]!, needsRemote: false };
    }
    if (prefixed.length > 1) {
      return {
        status: "ambiguous",
        candidates: prefixed.map(todoToCandidate),
        needsRemote: !snapshot.todosLoaded,
      };
    }
    return { status: "unresolved", needsRemote: true };
  }

  if (ref.kind === "agent") {
    const scopedMachines = snapshot.machines.filter((m) => !m.manager || sameManager(m.manager, snapshot.manager));
    let targetMid: string | undefined;
    if (ref.machine) {
      const m = matchMachineRef(scopedMachines, ref.machine);
      if (!m) {
        // Never fall back to another machine when the explicit machine prefix does not match.
        return { status: "wrong_machine", needsRemote: !ref.bareHex };
      }
      targetMid = m.id;
    }
    const allSessions = sessionsOf(snapshot.sessions, snapshot.archivedSessions, snapshot.manager);
    const match = matchSessionPrefix(allSessions, ref.id, targetMid);
    const hasOfflineMachine = targetMid
      ? scopedMachines.some((m) => m.id === targetMid && !m.online)
      : scopedMachines.some((m) => !m.online);

    if (match.kind === "exact" && match.session) {
      const cand = sessionToCandidate(match.session, scopedMachines);
      // Local archived or offline-only matches still resolve locally for hover preview; clicking an archived
      // or cross-machine-incomplete hit consults P1 only when needed (exact live hits open immediately).
      const needsRemote = Boolean(cand.archived || (!targetMid && hasOfflineMachine));
      return { status: "unique", candidate: cand, session: match.session, needsRemote };
    }
    if (match.kind === "prefix" && match.session) {
      const cand = sessionToCandidate(match.session, scopedMachines);
      // When the session list is paged, still loading, or a target machine is offline, a single local prefix
      // hit might collide with an unloaded or archived session: query P1 on click before opening.
      const needsRemote = Boolean(snapshot.sessionsPaged || !snapshot.sessionsLoaded || hasOfflineMachine || cand.archived);
      return { status: "unique", candidate: cand, session: match.session, needsRemote };
    }
    if (match.kind === "ambiguous") {
      return {
        status: "ambiguous",
        candidates: match.candidates.map((s) => sessionToCandidate(s, scopedMachines)),
        needsRemote: true,
      };
    }
    return { status: "unresolved", needsRemote: !ref.bareHex };
  }

  if (ref.kind === "decision") {
    const lower = ref.id.toLowerCase();
    const d = snapshot.decisions.find((x) => x.id.toLowerCase() === lower);
    if (d) {
      return { status: "unique", candidate: decisionToCandidate(d), decision: d, needsRemote: false };
    }
    return { status: "unresolved", needsRemote: true };
  }

  // plan
  const lower = ref.id.toLowerCase();
  const plan = snapshot.plans[lower] ?? Object.values(snapshot.plans).find((p) => p.id.toLowerCase() === lower);
  if (plan) {
    return { status: "unique", candidate: planToCandidate(plan, scopedTodos), plan, needsRemote: false };
  }
  const linkedTodos = scopedTodos.filter((t) => t.plan_id?.toLowerCase() === lower);
  if (linkedTodos.length > 0) {
    return {
      status: "unique",
      candidate: {
        kind: "plan",
        id: lower,
        title: linkedTodos[0]!.title,
        status: "started",
        todo_ids: linkedTodos.map((t) => t.id),
      },
      needsRemote: true,
    };
  }
  return { status: "unresolved", needsRemote: true };
}

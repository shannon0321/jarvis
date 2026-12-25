import { t } from "../i18n";
import { agentId, agentName, sessionAgent } from "./agent-kind";
import { modelShort } from "./context-usage";
import { baseName, failureReason, sessionTitle, stateOf } from "./format";
import { machineWithHub } from "./mesh";
import { isPinned, type AgentPins } from "./pins";
import { plainMarkdown } from "./plain-markdown";
import { requestHome } from "./child-sessions";
import { rowReason } from "./row-line";
import { inMadeUpFolder, projectName } from "./session-place";
import type { AgentState, Interaction, Machine, Session } from "./types";

export type SearchScope = "all" | "title" | "conversation" | "user" | "assistant" | "errors";

type SinceWindow = "24h" | "7d" | "30d";

interface AgentDimensionFilters {
  query: string;
  scope: SearchScope;
  harnesses: string[];
  projects: string[];
  models: string[];
  machines: string[];
  pinnedOnly: boolean;
  since?: SinceWindow;
}

export const DEFAULT_DIMENSION_FILTERS: AgentDimensionFilters = {
  query: "",
  scope: "all",
  harnesses: [],
  projects: [],
  models: [],
  machines: [],
  pinnedOnly: false,
};

interface FacetOption {
  id: string;
  label: string;
  count: number;
}

interface AgentFacetCounts {
  harnesses: FacetOption[];
  projects: FacetOption[];
  models: FacetOption[];
  machines: FacetOption[];
  pinned: number;
}

export interface ParsedSearchQuery {
  text: string;
  terms: string[];
  machines: string[];
  projects: string[];
  harnesses: string[];
  models: string[];
  states: AgentState[];
  pinned?: boolean;
  hasErrors?: boolean;
  since?: SinceWindow;
}

/** Where a search found an Agent, as its row may quote it: what you wrote, its title or an error. */
export interface EvidenceSnippet {
  role: "user" | "error" | "title";
  roleLabel: string;
  before: string;
  match: string;
  after: string;
}

export interface EvalContext {
  machines: Machine[];
  pins: AgentPins;
  interactions: Interaction[];
  now: number;
}

/** Normalized harness id for a session (`claude`, `codex`, or as reported). Older rows may carry only a
 *  launcher, whose name still says which agent it ran, removed ones included; the hub's search index reads it the same way
 *  (spec/fixtures/session-search). */
export function sessionHarnessId(s: Session): string {
  const { agent } = sessionAgent(s);
  if (agent) return agentId(agent);
  if (s.launcher) {
    const low = s.launcher.trim().toLowerCase();
    for (const k of ["claude", "codex", "opencode", "pi", "gemini", "cursor"]) {
      if (low.includes(k)) return k;
    }
  }
  return agentId(s.agent);
}

function sessionHarnessLabel(s: Session): string {
  const { agent, label } = sessionAgent(s);
  return agentName(agent || s.launcher, label || s.agent_name);
}

/** Normalized project name for a session (from repo_root, space_name, workspace_cwd, or cwd). */
export function sessionProjectName(s: Session): string {
  if (inMadeUpFolder(s)) return projectName(s);
  const repo = baseName(s.repo_root);
  if (repo) return repo;
  if (s.space_name?.trim()) return s.space_name.trim();
  const ws = baseName(s.workspace_cwd);
  if (ws) return ws;
  return baseName(s.cwd) || "";
}

/** Normalized model identifier for a session (from `model` or `launcher`). */
export function sessionModelId(s: Session): string {
  const raw = s.model?.trim() || "";
  if (raw) return modelShort(raw) || raw;
  const launcher = s.launcher?.trim() || "";
  if (!launcher) return "";
  const cleaned = launcher.replace(/^(claude|codex|opencode|gemini|pi)[-_:/\s]+/i, "").trim();
  return modelShort(cleaned) || cleaned;
}

/** Whether a session has an active error, turn error, start refusal, or blocked state. */
export function sessionHasError(s: Session, interactions: readonly Interaction[] = []): boolean {
  if (s.start_error || s.turn_error || failureReason(s) || s.attention_reason) return true;
  if (s.work?.phase === "blocked") return true;
  const st = stateOf(s);
  if (st === "needs_you") return true;
  // a child session's card is its parent's (#5120)
  return interactions.some((ix) => ix.machine_id === s.machine_id && requestHome(ix) === s.session_id);
}

/** Extract available facet options with session counts. */
export function buildAgentFacets(sessions: readonly Session[], machines: readonly Machine[], pins: AgentPins): AgentFacetCounts {
  const harnessMap = new Map<string, { label: string; count: number }>();
  const projectMap = new Map<string, { label: string; count: number }>();
  const modelMap = new Map<string, { label: string; count: number }>();
  const machineMap = new Map<string, { label: string; count: number }>();
  let pinned = 0;

  for (const s of sessions) {
    if (s.assistant) continue;
    if (isPinned(s, pins)) pinned++;

    const hid = sessionHarnessId(s);
    const hlabel = sessionHarnessLabel(s);
    const h = harnessMap.get(hid);
    if (h) h.count++;
    else harnessMap.set(hid, { label: hlabel, count: 1 });

    const proj = sessionProjectName(s);
    if (proj) {
      const p = projectMap.get(proj);
      if (p) p.count++;
      else projectMap.set(proj, { label: proj, count: 1 });
    }

    const mod = sessionModelId(s);
    if (mod) {
      const m = modelMap.get(mod);
      if (m) m.count++;
      else modelMap.set(mod, { label: mod, count: 1 });
    }

    const mid = s.machine_id;
    if (mid) {
      const mname = machineWithHub(mid, [...machines]) || mid;
      const mc = machineMap.get(mid);
      if (mc) mc.count++;
      else machineMap.set(mid, { label: mname, count: 1 });
    }
  }

  const toSorted = (map: Map<string, { label: string; count: number }>): FacetOption[] =>
    [...map.entries()]
      .map(([id, v]) => ({ id, label: v.label, count: v.count }))
      .sort((a, b) => b.count - a.count || a.label.localeCompare(b.label));

  return {
    harnesses: toSorted(harnessMap),
    projects: toSorted(projectMap),
    models: toSorted(modelMap),
    machines: toSorted(machineMap),
    pinned,
  };
}

const SINCE_MS: Record<SinceWindow, number> = {
  "24h": 24 * 3600_000,
  "7d": 7 * 24 * 3600_000,
  "30d": 30 * 24 * 3600_000,
};

function parseSinceToken(raw: string): SinceWindow | undefined {
  const v = raw.trim().toLowerCase();
  if (v === "24h" || v === "1d" || v === "2d" || v === "48h") return "24h";
  if (v === "7d" || v === "1w") return "7d";
  if (v === "30d" || v === "1m") return "30d";
  return undefined;
}

/** Parse structured inline operators (`machine:`, `host:`, `project:`, `repo:`, `cwd:`, `harness:`, `agent:`, `model:`, `state:`, `is:`, `since:`). */
export function parseSearchQuery(raw: string): ParsedSearchQuery {
  const out: ParsedSearchQuery = {
    text: "",
    terms: [],
    machines: [],
    projects: [],
    harnesses: [],
    models: [],
    states: [],
  };
  const tokens = raw.trim().split(/\s+/).filter(Boolean);
  for (const token of tokens) {
    const colon = token.indexOf(":");
    if (colon > 0 && colon < token.length - 1) {
      const key = token.slice(0, colon).toLowerCase();
      const val = token.slice(colon + 1);
      const low = val.toLowerCase();
      if (key === "machine" || key === "host") {
        out.machines.push(low);
        continue;
      }
      if (key === "project" || key === "repo" || key === "cwd" || key === "path") {
        out.projects.push(low);
        continue;
      }
      if (key === "harness" || key === "agent" || key === "launcher") {
        out.harnesses.push(low);
        continue;
      }
      if (key === "model") {
        out.models.push(low);
        continue;
      }
      if (key === "state" || key === "status") {
        if (["needs_you", "working", "unread", "idle", "offline", "unknown"].includes(low)) {
          out.states.push(low as AgentState);
          continue;
        }
      }
      if (key === "is") {
        if (low === "pinned" || low === "pin") {
          out.pinned = true;
          continue;
        }
        if (low === "error" || low === "errors" || low === "failed" || low === "blocked") {
          out.hasErrors = true;
          continue;
        }
        if (["needs_you", "working", "unread", "idle", "offline"].includes(low)) {
          out.states.push(low as AgentState);
          continue;
        }
      }
      if (key === "since" || key === "after" || key === "updated") {
        const sw = parseSinceToken(low);
        if (sw) {
          out.since = sw;
          continue;
        }
      }
    }
    out.terms.push(token);
  }
  out.text = out.terms.join(" ");
  return out;
}

/** Strip noisy tool-output prefixes/dumps for `conversation` ("Without tools") and `assistant` scopes. */
function proseOnlyText(raw: string | undefined): string {
  if (!raw) return "";
  const filteredLines = raw
    .split(/\r?\n/)
    .filter((line) => !/^\s*(\$ |Tool:|tool_use|tool_result|function_call|Running `?[\w./:-]+`?)/i.test(line))
    .join("\n");
  return plainMarkdown(filteredLines).trim();
}

/** Check whether a session's text fields match `terms` under the chosen `SearchScope`. */
export function matchesSearchScope(s: Session, terms: readonly string[], scope: SearchScope, ctx: EvalContext): boolean {
  if (terms.length === 0) {
    return scope === "errors" ? sessionHasError(s, ctx.interactions) : true;
  }
  const haystacks = scopeHaystacks(s, scope, ctx);
  const joined = haystacks.map((h) => h.text.toLowerCase()).join("\n");
  return terms.every((term) => joined.includes(term.toLowerCase()));
}

/** The texts a scope reads, each with whose words they are (⌘K's match reads Full text's too, lib/agent-search.ts). What is
 *  the Agent's, and what is known of its work, is found and never quoted: its row has its title (lib/row-line.ts). */
export function scopeHaystacks(s: Session, scope: SearchScope, ctx: EvalContext): { role: EvidenceSnippet["role"] | "agent"; text: string }[] {
  const title = sessionTitle(s, false);
  const asks = { role: "agent" as const, text: s.asks ?? "" };
  const userAsk = [s.goal?.objective, s.todo?.title].filter(Boolean).join(" · ");
  const assistantProse = [proseOnlyText(s.last_text), proseOnlyText(s.work?.line)].filter(Boolean).join(" · ");
  const errText = [s.start_error, s.turn_error, failureReason(s), s.attention_reason].filter(Boolean).join(" · ");
  const meta = [s.cwd, s.repo_root, s.branch, s.space_name, s.slot_name, sessionHarnessLabel(s), sessionModelId(s), s.activity]
    .filter(Boolean)
    .join(" · ");

  switch (scope) {
    case "title":
      return [{ role: "title", text: [title, s.space_name, s.slot_name].filter(Boolean).join(" · ") }];
    case "conversation":
      return [
        { role: "title", text: title },
        { role: "user", text: userAsk },
        asks,
        { role: "agent", text: assistantProse },
      ];
    case "user":
      return [{ role: "user", text: [userAsk, title].filter(Boolean).join(" · ") }, asks];
    case "assistant":
      return [{ role: "agent", text: assistantProse }];
    case "errors":
      if (!sessionHasError(s, ctx.interactions)) return [];
      return [{ role: "error", text: [errText, title].filter(Boolean).join(" · ") }, { role: "agent", text: assistantProse }];
    case "all":
    default: {
      // while it works, what the hub concluded of its last turn is over
      const closeout = s.work?.closeout;
      const work = stateOf(s) === "working" || s.work?.phase === "working" ? ""
        : s.work?.line || (closeout?.status === "blocked" ? closeout.waiting : closeout?.status === "not_done" ? closeout.missing : "");
      const agentParts = [...new Set([rowReason(s), ...[work, s.last_text, s.asks].map((text) => plainMarkdown(text ?? "")), meta].map((x) => x.trim()).filter(Boolean))];
      return [
        ...(errText ? [{ role: "error" as const, text: errText }] : []),
        ...(userAsk ? [{ role: "user" as const, text: userAsk }] : []),
        { role: "agent", text: agentParts.join(" · ") },
        { role: "title", text: title },
      ];
    }
  }
}

/** Whether the unit at `i` is the second of a character made of two (an emoji): a cut just before it would split it. */
const isLow = (s: string, i: number) => {
  const c = s.charCodeAt(i);
  return c >= 0xdc00 && c <= 0xdfff;
};

/** Build a role-attributed evidence snippet with highlighted match span when a search query is active. */
export function buildEvidenceSnippet(s: Session, query: string, scope: SearchScope, ctx: EvalContext): EvidenceSnippet | null {
  const parsed = parseSearchQuery(query);
  const terms = parsed.terms.length > 0 ? parsed.terms : [];
  if (terms.length === 0 && scope !== "errors") return null;

  const candidates = scopeHaystacks(s, scope, ctx).flatMap(({ role, text }) => role === "agent" || !text.trim() ? [] : [{ role, text }]);
  const roleLabelOf = (role: EvidenceSnippet["role"]): string => {
    switch (role) {
      case "user":
        return t("lib-agent-filter.role_user");
      case "error":
        return t("lib-agent-filter.role_error");
      case "title":
        return t("lib-agent-filter.role_title");
    }
  };

  for (const c of candidates) {
    const text = c.text.replace(/\s+/g, " ").trim();
    if (!text) continue;
    for (const term of terms) {
      const idx = text.toLowerCase().indexOf(term.toLowerCase());
      if (idx >= 0) {
        let start = Math.max(0, idx - 28);
        let end = Math.min(text.length, idx + term.length + 52);
        if (start > 0 && isLow(text, start)) start--;
        if (end < text.length && isLow(text, end)) end++;
        const before = (start > 0 ? "…" : "") + text.slice(start, idx);
        const match = text.slice(idx, idx + term.length);
        const after = text.slice(idx + term.length, end) + (end < text.length ? "…" : "");
        return { role: c.role, roleLabel: roleLabelOf(c.role), before, match, after };
      }
    }
  }

  if (scope === "errors" && sessionHasError(s, ctx.interactions)) {
    const errText = candidates[0]?.text.replace(/\s+/g, " ").trim() ?? "";
    const errCandidate = errText.slice(0, isLow(errText, 90) ? 91 : 90);
    if (errCandidate) {
      return { role: "error", roleLabel: roleLabelOf("error"), before: "", match: errCandidate, after: "" };
    }
  }
  return null;
}

/** What a session must meet to be listed: the menu's choices, the query's operators, and its other words as text. Words
 *  never become filters by themselves (#4397). */
export function dimensionPredicates(rawQuery: string, filters: AgentDimensionFilters): ((s: Session, ctx: EvalContext) => boolean)[] {
  const parsed = parseSearchQuery(rawQuery);
  const predicates: ((s: Session, ctx: EvalContext) => boolean)[] = [];

  const machineTargets = new Set<string>([...filters.machines.map((m) => m.toLowerCase()), ...parsed.machines]);
  if (machineTargets.size > 0) {
    const list = [...machineTargets];
    predicates.push((s, ctx) => {
      const mid = s.machine_id.toLowerCase();
      const mname = machineWithHub(s.machine_id, ctx.machines).toLowerCase();
      return list.some((target) => mid.includes(target) || mname.includes(target));
    });
  }

  const projectTargets = new Set<string>([...filters.projects.map((p) => p.toLowerCase()), ...parsed.projects]);
  if (projectTargets.size > 0) {
    const list = [...projectTargets];
    predicates.push((s) => {
      const proj = sessionProjectName(s).toLowerCase();
      const cwd = (s.cwd || "").toLowerCase();
      return list.some((target) => proj.includes(target) || cwd.includes(target));
    });
  }

  const harnessTargets = new Set<string>([...filters.harnesses.map((h) => h.toLowerCase()), ...parsed.harnesses]);
  if (harnessTargets.size > 0) {
    const list = [...harnessTargets];
    predicates.push((s) => {
      const hid = sessionHarnessId(s).toLowerCase();
      const hlabel = sessionHarnessLabel(s).toLowerCase();
      return list.some((target) => hid.includes(target) || hlabel.includes(target));
    });
  }

  const modelTargets = new Set<string>([...filters.models.map((m) => m.toLowerCase()), ...parsed.models]);
  if (modelTargets.size > 0) {
    const list = [...modelTargets];
    predicates.push((s) => {
      const mod = `${sessionModelId(s)} ${s.model ?? ""} ${s.launcher ?? ""}`.toLowerCase();
      return list.some((target) => mod.includes(target));
    });
  }

  if (filters.pinnedOnly || parsed.pinned === true) {
    predicates.push((s, ctx) => isPinned(s, ctx.pins));
  }

  if (filters.scope === "errors" || parsed.hasErrors === true) {
    predicates.push((s, ctx) => sessionHasError(s, ctx.interactions));
  }

  if (parsed.states.length > 0) predicates.push((s) => parsed.states.includes(stateOf(s)));

  const sinceWindow = filters.since ?? parsed.since;
  if (sinceWindow) {
    const windowMs = SINCE_MS[sinceWindow];
    predicates.push((s, ctx) => {
      const ts = Date.parse(s.updated_at ?? s.state_since ?? "");
      return Number.isFinite(ts) && ctx.now - ts <= windowMs;
    });
  }

  if (parsed.terms.length > 0) predicates.push((s, ctx) => matchesSearchScope(s, parsed.terms, filters.scope, ctx));
  return predicates;
}

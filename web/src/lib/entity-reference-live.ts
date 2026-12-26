// Live store/feed/decision subscriptions, click-time navigation, and lazy P1
// batch resolution for inline entity references. Keeps `src/ui/EntityReference`
// decoupled from direct transport (`api.ts` / `store.ts`) imports.

import { useCallback, useMemo, useSyncExternalStore } from "react";
import { t } from "../i18n";
import {
  getKnownArchivedSessions,
  knownArchivedRev,
  noteArchivedSession,
  subscribeKnownArchived,
} from "./agent-archives";
import { api, errorText } from "./api";
import {
  fetchDecision,
  getCachedDecisions,
  subscribeCachedDecisions,
} from "./decisions";
import {
  resolveLocalEntityRef,
  type EntityRef,
  type LocalEntityMatch,
} from "./entity-references";
import { getFeedState, useFeed } from "./feed";
import { openTask } from "./handoff";
import { itemHeaders, shownManager } from "./manager-choice";
import { href, navigate, type Route } from "./router";
import { sessionLinkRoute } from "./session-link";
import { agentLook } from "./agent-look";
import { rowAlone, taskLook, type TaskState } from "./mission";
import { useMissionPart } from "./mission-store";
import { STATE_LABEL, stateName } from "./state-labels";
import { getSession, getState, useStore } from "./store";
import { toast } from "./toast";
import { isClosed } from "./todos";
import { waitLine } from "./waits";
import type {
  AgentState,
  EntityReferenceCandidate,
  EntityReferenceKind,
  EntityReferenceQuery,
  EntityReferenceResult,
  EntityReferencesResolveResponse,
  ExternalDecision,
  Session,
} from "./types";

export type EntityTone = "working" | "needs_you" | "unread" | "done" | "error" | "muted";

export interface EntityLiveView {
  match: LocalEntityMatch;
  /** False only for bare 8-hex tokens that do not match any real session in the live store. */
  clickable: boolean;
  /** Direct in-app href when the target route is already known locally (enables Ctrl/⌘/middle click). */
  href?: string;
  title?: string;
  machineName?: string;
  statusLabel?: string;
  tone?: EntityTone;
  /** A task, or an Agent that waits: the mark it has everywhere, in place of a dot, and what there is to say of it in a line. */
  mark?: TaskState;
  why?: string;
  archived?: boolean;
  offline?: boolean;
  done?: boolean;
  hint?: string;
}

export type EntityReferenceOverlayPayload =
  | {
      mode: "candidates";
      kind: "todo" | "agent";
      raw: string;
      complete: boolean;
      candidates: EntityReferenceCandidate[];
    }
  | {
      mode: "decision";
      raw: string;
      decision: ExternalDecision;
    }
  | {
      mode: "plan";
      raw: string;
      planId: string;
      title?: string;
      state: string;
      todoIds: string[];
    };

export const FOCUS_DECISION_EVENT = "persona:focus-decision";

export interface FocusDecisionDetail {
  id: string;
  manager?: string;
  handled?: boolean;
}

/** Calls the P1 read-only batch resolver on demand (never during first-screen render). */
export async function resolveEntityReferencesRemote(
  items: readonly EntityReferenceQuery[],
  manager?: string,
): Promise<EntityReferenceResult[]> {
  if (!items.length) return [];
  const res = await api<EntityReferencesResolveResponse>("/assistant/references/resolve", {
    method: "POST",
    json: { items },
    headers: itemHeaders(manager),
  });
  return Array.isArray(res.results) ? res.results : [];
}

function decisionStateLabel(state: string): { label: string; tone: EntityTone } {
  switch (state) {
    case "pending":
      return { label: stateName("needs_you"), tone: "needs_you" };
    case "executing":
      return { label: stateName("working"), tone: "working" };
    case "snoozed":
      return { label: stateName("waiting"), tone: "muted" };
    case "completed":
      return { label: stateName("done"), tone: "done" };
    case "failed":
      return { label: stateName("failed"), tone: "error" };
    case "rejected":
    case "cancelled":
    case "dismissed":
    case "withdrawn":
      return { label: stateName("done"), tone: "muted" };
    default:
      return { label: state, tone: "muted" };
  }
}

function agentTone(state: string, offline?: boolean): EntityTone {
  if (offline || state === "offline") return "muted";
  switch (state) {
    case "needs_you":
      return "needs_you";
    case "working":
      return "working";
    case "unread":
      return "unread";
    default:
      return "muted";
  }
}

function agentStatusLabel(state: string, offline?: boolean): string {
  if (offline || state === "offline") return STATE_LABEL.offline;
  const known = state as AgentState;
  return Object.hasOwn(STATE_LABEL, known) ? STATE_LABEL[known] : STATE_LABEL.unknown;
}

// One list for all the chips of one push: they pass the same three objects.
let flatKept: { sessions: Record<string, Session[]>; summaries: Session[]; taskRows: Record<string, Session>; out: Session[] } | undefined;
function allStoreSessions(sessions: Record<string, Session[]>, summaries: Session[], taskRows: Record<string, Session>): Session[] {
  if (flatKept && flatKept.sessions === sessions && flatKept.summaries === summaries && flatKept.taskRows === taskRows) return flatKept.out;
  const out: Session[] = [];
  const seen = new Set<string>();
  const add = (s: Session) => {
    const key = `${s.machine_id}\0${s.session_id}`;
    if (seen.has(key)) return;
    seen.add(key);
    out.push(s);
  };
  for (const rows of Object.values(sessions)) for (const s of rows) add(s);
  for (const s of summaries) add(s);
  for (const s of Object.values(taskRows)) add(s);
  flatKept = { sessions, summaries, taskRows, out };
  return out;
}

/** Subscribes live to store, feed, passive decision cache, and known archived sessions for one entity reference. */
export function useEntityReferenceLive(
  ref: Pick<EntityRef, "kind" | "raw" | "id" | "machine" | "bareHex">,
  manager?: string,
): EntityLiveView {
  const todos = useStore((s) => s.todos);
  const todosLoaded = useStore((s) => s.todosLoaded);
  const sessionsMap = useStore((s) => s.sessions);
  const sessionSummaries = useStore((s) => s.sessionSummaries);
  const taskRows = useStore((s) => s.taskRows);
  const sessionCounts = useStore((s) => s.sessionCounts);
  const features = useStore((s) => s.features);
  const machines = useStore((s) => s.machines);
  const loaded = useStore((s) => s.loaded);
  const plans = useFeed((f) => f.plans);
  const archivedRevision = useSyncExternalStore(subscribeKnownArchived, knownArchivedRev, knownArchivedRev);
  const subscribeDecisions = useCallback((listener: () => void) => subscribeCachedDecisions(manager, listener), [manager]);
  const decisions = useSyncExternalStore(
    subscribeDecisions,
    () => getCachedDecisions(manager),
    () => getCachedDecisions(manager),
  );

  const view = useMemo((): EntityLiveView => {
    void archivedRevision;
    const flatSessions = allStoreSessions(sessionsMap, sessionSummaries, taskRows);
    const archivedSessions = getKnownArchivedSessions();
    const sessionsPaged = features.includes("sessions_list") && (
      sessionCounts === null || sessionCounts.total > flatSessions.length
    );
    const match = resolveLocalEntityRef(ref, {
      todos,
      sessions: flatSessions,
      archivedSessions,
      machines,
      decisions,
      plans,
      todosLoaded,
      sessionsLoaded: loaded,
      sessionsPaged,
      manager: manager || shownManager(),
    });

    if (ref.bareHex && (match.status === "unresolved" || match.status === "wrong_machine")) {
      return { match, clickable: false };
    }

    if (match.status === "unique" && match.candidate) {
      const c = match.candidate;
      if (ref.kind === "todo" && match.todo) {
        const machine = c.machine_id ? machines.find((m) => m.id === c.machine_id)?.name || c.machine_id : undefined;
        return {
          match,
          clickable: true,
          href: href({ name: "todos", id: c.id }),
          title: c.title,
          machineName: machine,
          done: c.done,
        };
      }
      if (ref.kind === "agent") {
        const route: Route | undefined = c.machine_id
          ? (match.session ? sessionLinkRoute(flatSessions, match.session) : { name: "session", mid: c.machine_id, sid: c.id })
          : undefined;
        return {
          match,
          clickable: true,
          href: !match.needsRemote && route ? href(route) : undefined,
          title: c.title,
          machineName: c.machine_name || c.machine_id,
          statusLabel: agentStatusLabel(c.status || "unknown", c.offline),
          tone: agentTone(c.status || "unknown", c.offline),
          archived: c.archived,
          offline: c.offline,
        };
      }
      if (ref.kind === "decision") {
        const { label, tone } = decisionStateLabel(c.status || "pending");
        return {
          match,
          clickable: true,
          title: c.title,
          statusLabel: label,
          tone,
        };
      }
      if (ref.kind === "plan") {
        const tone: EntityTone = c.status === "started" ? "working" : "muted";
        return {
          match,
          clickable: true,
          title: c.title,
          statusLabel: c.status === "started" ? stateName("working") : stateName("done"),
          tone,
        };
      }
    }

    if (match.status === "ambiguous" && match.candidates) {
      return {
        match,
        clickable: true,
        hint: t("ui-entityref.multiple_matches", { count: match.candidates.length }),
        tone: "muted",
      };
    }

    if (match.status === "wrong_machine" && ref.machine) {
      return {
        match,
        clickable: true,
        hint: t("ui-entityref.wrong_machine", { machine: ref.machine }),
        tone: "muted",
      };
    }

    return {
      match,
      clickable: true,
      hint: t("ui-entityref.lookup_hint"),
    };
  }, [
    archivedRevision,
    decisions,
    features,
    loaded,
    machines,
    manager,
    plans,
    ref,
    sessionCounts,
    sessionSummaries,
    sessionsMap,
    taskRows,
    todos,
    todosLoaded,
  ]);
  // how a task stands is the mission's to say, in the mark, the word and the line the rail has for it; an Agent that rests goes by its task
  const { todo, session } = view.match.status === "unique" ? view.match : {};
  const [mark, word, why] = useMissionPart(({ tasks, online }): [] | [TaskState, string, string] => {
    if (todo) {
      const look = taskLook(tasks.get(todo.id) ?? rowAlone(todo, getSession, Date.now()), online);
      return [look.state, look.word, look.why];
    }
    const look = session && !view.offline && !view.archived ? agentLook(session, tasks.get(session.todo?.id ?? "")) : undefined;
    return look?.state === "waits" ? ["waits", stateName("waiting"), waitLine(look.wait, Date.now())]
      // work of its own that goes on after its turn: a row that says idle is at work
      : look?.state === "working" ? ["live", STATE_LABEL.working, ""] : [];
  });
  return useMemo(() => mark === "waits" || todo && mark ? { ...view, mark, statusLabel: word, why } : mark ? { ...view, tone: "working" as const, statusLabel: word } : view, [view, todo, mark, word, why]);
}

function archivedSessionStub(c: EntityReferenceCandidate): Session {
  return {
    machine_id: c.machine_id ?? "",
    session_id: c.id,
    title: c.title || c.id,
    cwd: "",
    assistant: false,
    started_by_persona: false,
    pending_interactions: 0,
    seen_at: "",
    state: "offline",
    state_since: "",
    status: "offline",
    updated_at: c.updated_at || "",
    archived: true,
  };
}

/** Opens one resolved candidate (to-do straight to detail, agent to its page while keeping archived sessions archived). */
export function openEntityCandidate(candidate: EntityReferenceCandidate, openInNewTab = false) {
  if (candidate.kind === "todo") {
    const route: Route = { name: "todos", id: candidate.id };
    if (openInNewTab) window.open(href(route), "_blank", "noopener");
    else openTask(candidate.id);
    return;
  }
  if (candidate.kind === "agent" && candidate.machine_id) {
    if (candidate.archived) {
      // Preserve archived state locally without ever triggering unarchive/auto-restore.
      noteArchivedSession(archivedSessionStub(candidate));
    }
    const s = getState();
    const flat = allStoreSessions(s.sessions, s.sessionSummaries, s.taskRows);
    const listed = flat.find((x) => x.machine_id === candidate.machine_id && x.session_id === candidate.id);
    const route: Route = listed
      ? sessionLinkRoute(flat, listed)
      : { name: "session", mid: candidate.machine_id, sid: candidate.id };
    if (openInNewTab) {
      window.open(href(route), "_blank", "noopener");
      return;
    }
    navigate(route);
  }
}

/** Tries to locate and flash an already-mounted plan card in the active chat scroller. */
export function focusPlanInChat(planId: string): boolean {
  if (typeof document === "undefined") return false;
  const escaped = typeof CSS !== "undefined" && typeof CSS.escape === "function" ? CSS.escape(planId) : planId;
  const card = document.querySelector<HTMLElement>(`[data-plan-id="${escaped}"]`);
  if (!card) return false;
  card.scrollIntoView?.({ block: "center" });
  card.animate?.([{ outlineColor: "var(--accent)" }, { outlineColor: "transparent" }], { duration: 1800, easing: "ease-out" });
  card.setAttribute("data-search-hit", "");
  window.setTimeout(() => card.removeAttribute("data-search-hit"), 1800);
  return true;
}

/** Asks the tray over Main's message box for an open decision's card (views/cockpit/DecisionFocus.tsx). */
function focusOpenDecision(id: string, manager?: string): boolean {
  if (typeof window === "undefined") return false;
  const detail: FocusDecisionDetail = { id, manager };
  window.dispatchEvent(new CustomEvent<FocusDecisionDetail>(FOCUS_DECISION_EVENT, { detail }));
  return Boolean(detail.handled);
}

function notFoundMessage(kind: EntityReferenceKind, incomplete: boolean): string {
  switch (kind) {
    case "todo":
      return t("ui-entityref.not_found_todo");
    case "agent":
      return t(incomplete ? "ui-entityref.not_found_agent_incomplete" : "ui-entityref.not_found_agent");
    case "decision":
      return t("ui-entityref.not_found_decision");
    case "plan":
      return t("ui-entityref.not_found_plan");
  }
}

/** Handles clicking an inline entity reference, invoking P1 lazy resolution only when needed. */
export async function activateEntityReference(
  ref: Pick<EntityRef, "kind" | "raw" | "id" | "machine" | "bareHex">,
  manager: string | undefined,
  live: LocalEntityMatch,
  openOverlay: (payload: EntityReferenceOverlayPayload) => void,
  openInNewTab = false,
): Promise<void> {
  // 1. Decision: focus its card on the rail while it waits, else fetch historical card via GET /decisions/{id}.
  if (ref.kind === "decision") {
    if (!openInNewTab && focusOpenDecision(ref.id, manager)) return;
    if (live.decision) {
      openOverlay({ mode: "decision", raw: ref.raw, decision: live.decision });
      return;
    }
    try {
      const remote = await fetchDecision(ref.id, manager);
      if (remote) {
        openOverlay({ mode: "decision", raw: ref.raw, decision: remote });
        return;
      }
      const results = await resolveEntityReferencesRemote([{ kind: "decision", raw: ref.id }], manager);
      const hit = results[0]?.match;
      if (hit) {
        const fetched = await fetchDecision(hit.id, manager);
        if (fetched) {
          openOverlay({ mode: "decision", raw: ref.raw, decision: fetched });
          return;
        }
      }
      toast(notFoundMessage("decision", results[0] ? !results[0].complete : false));
    } catch (e) {
      toast(t("ui-entityref.lookup_failed", { error: errorText(e) }), "error");
    }
    return;
  }

  // 2. Plan: locate mounted Feed plan card first, else show associated tasks from feed or P1 backend.
  if (ref.kind === "plan") {
    if (!openInNewTab && focusPlanInChat(ref.id)) return;
    const localPlan = live.plan ?? getFeedState().plans[ref.id];
    if (localPlan && live.candidate) {
      openOverlay({
        mode: "plan",
        raw: ref.raw,
        planId: localPlan.id,
        title: live.candidate.title,
        state: localPlan.state,
        todoIds: live.candidate.todo_ids ?? [],
      });
      return;
    }
    try {
      const results = await resolveEntityReferencesRemote([{ kind: "plan", raw: ref.id }], manager);
      const r = results[0];
      if (r?.status === "unique" && r.match) {
        openOverlay({
          mode: "plan",
          raw: ref.raw,
          planId: r.match.id,
          title: r.match.title,
          state: r.match.status || "open",
          todoIds: r.match.todo_ids ?? [],
        });
        return;
      }
      if (live.candidate) {
        openOverlay({
          mode: "plan",
          raw: ref.raw,
          planId: live.candidate.id,
          title: live.candidate.title,
          state: live.candidate.status || "started",
          todoIds: live.candidate.todo_ids ?? [],
        });
        return;
      }
      toast(notFoundMessage("plan", r ? !r.complete : false));
    } catch (e) {
      toast(t("ui-entityref.lookup_failed", { error: errorText(e) }), "error");
    }
    return;
  }

  // 3. Todo & Agent: open directly when uniquely resolved locally and no remote disambiguation is needed.
  if (live.status === "unique" && live.candidate && !live.needsRemote) {
    openEntityCandidate(live.candidate, openInNewTab);
    return;
  }
  if (live.status === "ambiguous" && live.candidates && !live.needsRemote) {
    openOverlay({
      mode: "candidates",
      kind: ref.kind,
      raw: ref.raw,
      complete: true,
      candidates: live.candidates,
    });
    return;
  }

  // 4. Lazy P1 remote batch lookup for missing, paginated-out, archived, ambiguous, or cross-machine prefixes.
  try {
    const query: EntityReferenceQuery = {
      kind: ref.kind,
      raw: ref.id,
      ...(ref.machine ? { machine: ref.machine } : {}),
    };
    const results = await resolveEntityReferencesRemote([query], manager);
    const r = results[0];
    if (r?.status === "unique" && r.match) {
      openEntityCandidate(r.match, openInNewTab);
      return;
    }
    if (r?.status === "ambiguous" && r.candidates?.length) {
      openOverlay({
        mode: "candidates",
        kind: ref.kind,
        raw: ref.raw,
        complete: r.complete,
        candidates: r.candidates,
      });
      return;
    }
    if (ref.machine && live.status === "wrong_machine") {
      toast(t("ui-entityref.wrong_machine", { machine: ref.machine }));
      return;
    }
    toast(notFoundMessage(ref.kind, r ? !r.complete : false));
  } catch (e) {
    // Graceful fallback when running against an older manager without the P1 route.
    if (live.status === "unique" && live.candidate) {
      openEntityCandidate(live.candidate, openInNewTab);
      return;
    }
    if (live.status === "ambiguous" && live.candidates?.length) {
      openOverlay({
        mode: "candidates",
        kind: ref.kind,
        raw: ref.raw,
        complete: false,
        candidates: live.candidates,
      });
      return;
    }
    toast(t("ui-entityref.lookup_failed", { error: errorText(e) }), "error");
  }
}

/** Reads live todo metadata for an array of todo IDs (used inside the lazy Plan overlay). */
export function useTodosByIds(ids: readonly string[]) {
  const todos = useStore((s) => s.todos);
  const rows = useMissionPart((mission) => mission.tasks), online = useMissionPart((mission) => mission.online);
  return useMemo(() => {
    return ids.map((id) => {
      const todo = todos.find((x) => x.id === id);
      if (!todo) return { id, title: undefined, statusLabel: undefined, done: false };
      return {
        id,
        title: todo.title,
        statusLabel: taskLook(rows.get(id) ?? rowAlone(todo, getSession, Date.now()), online).word,
        done: isClosed(todo),
      };
    });
  }, [ids, todos, rows, online]);
}

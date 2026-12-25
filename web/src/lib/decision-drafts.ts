import type { DecisionAction, ExternalDecision } from "./types";

/** Reserved action_id for a free-form owner custom decision ("Other / custom instruction"). */
export const DECISION_CUSTOM_ACTION = "__custom__";

const STRICT_ENUM_CATEGORIES = new Set(["permission", "pairing", "a2a_pairing", "a2a-pairing", "auth", "access_control", "security_gate"]);
const STRICT_ENUM_SOURCES = new Set(["a2a.pairing", "persona.permission", "persona.pairing"]);
const DECISION_DRAFTS_KEY = "persona.decisionDrafts";
const MAX_DECISION_DRAFTS = 100;

export interface CardDraft {
  /** Why it did not go through. */
  error?: string;
  /** What got in the way, where `error` only says that it did not arrive. */
  details?: string;
  /** The question changed under this answer: it counts again once the owner has chosen on what is asked now. */
  stale?: true;
  /** The question no longer waits. It stands with this answer and the reason until the owner takes it off the list. */
  gone?: true;
  /** Selected preset action id, DECISION_CUSTOM_ACTION ("__custom__"), or "" when nothing is staged. */
  selection: string;
  /** Owner free-form decision text when selection === DECISION_CUSTOM_ACTION. */
  customText: string;
}

export type StoredDecisionDraft = CardDraft & { hash: string };

export const EMPTY_DRAFT: CardDraft = { selection: "", customText: "" };

/** A permission, a pairing or a gate: it takes one of its own answers, and only from the owner. */
function strictChoices(d: ExternalDecision): boolean {
  const category = d.card.category?.trim().toLowerCase() ?? "";
  const source = d.source.trim().toLowerCase();
  return STRICT_ENUM_CATEGORIES.has(category) || STRICT_ENUM_SOURCES.has(source);
}

export function supportsCustom(d: ExternalDecision): boolean {
  if (strictChoices(d)) return false;
  return d.source === "persona.internal" || d.card.actions.some((a) => a.on_pick === "relay_main");
}

/** Whether draft holds a complete decision ready for submission. */
export function draftReady(d: ExternalDecision, draft: CardDraft): boolean {
  if (!draft.selection || draft.stale || draft.gone) return false;
  if (draft.selection === DECISION_CUSTOM_ACTION) return supportsCustom(d) && draft.customText.trim().length > 0;
  return d.card.actions.some((a) => a.id === draft.selection);
}

/** Selected preset action if draft picks a preset, otherwise undefined. */
export function selectedPreset(d: ExternalDecision, draft: CardDraft): DecisionAction | undefined {
  if (!draft.selection || draft.selection === DECISION_CUSTOM_ACTION) return undefined;
  return d.card.actions.find((a) => a.id === draft.selection);
}

/** A selection belongs to the version of the question the owner saw. */
export type DecisionDrafts = ReadonlyMap<string, StoredDecisionDraft>;

/** What is chosen on `item`. An answer refused because the question had changed stays on its new version, with the reason. */
export function draftFor(drafts: DecisionDrafts, item: ExternalDecision): CardDraft {
  const draft = drafts.get(item.id);
  if (!draft || draft.hash === item.state_hash) return draft ?? EMPTY_DRAFT;
  if (!draft.error) return EMPTY_DRAFT;
  const offered = draft.selection === DECISION_CUSTOM_ACTION ? supportsCustom(item) : item.card.actions.some((a) => a.id === draft.selection);
  return { selection: offered ? draft.selection : "", customText: draft.customText, error: draft.error, stale: true };
}

// ── Shared reactive store: a half-made answer is its tab's own (sessionStorage) ──

const draftListeners = new Set<() => void>();
let cachedDraftRaw: string | null | undefined;
let cachedDrafts: Map<string, StoredDecisionDraft> = new Map();

function readStorage(key: string): string | null {
  try {
    return sessionStorage.getItem(key);
  } catch {
    return null;
  }
}

function writeStorage(key: string, value: string | null): string | null | undefined {
  try {
    if (value === null) {
      sessionStorage.removeItem(key);
      return null;
    }
    sessionStorage.setItem(key, value);
    return readStorage(key);
  } catch {
    return undefined;
  }
}

function loadDrafts(): Map<string, StoredDecisionDraft> {
  const raw = readStorage(DECISION_DRAFTS_KEY);
  if (raw === cachedDraftRaw) return cachedDrafts;
  cachedDraftRaw = raw;
  const next = new Map<string, StoredDecisionDraft>();
  if (raw) {
    try {
      const parsed: unknown = JSON.parse(raw);
      if (parsed && typeof parsed === "object" && !Array.isArray(parsed)) {
        for (const [id, entry] of Object.entries(parsed as Record<string, unknown>)) {
          if (!entry || typeof entry !== "object") continue;
          const record = entry as Record<string, unknown>;
          if (typeof record.selection !== "string" || typeof record.customText !== "string" || typeof record.hash !== "string") continue;
          if (!record.selection && !record.customText) continue;
          next.set(id, {
            selection: record.selection,
            customText: record.customText,
            hash: record.hash,
            ...(typeof record.error === "string" && record.error ? { error: record.error } : {}),
          });
        }
      }
    } catch {
      // Ignore malformed payloads.
    }
  }
  cachedDrafts = next;
  return next;
}

function boundMap<T>(map: Map<string, T>) {
  while (map.size > MAX_DECISION_DRAFTS) {
    const oldest = map.keys().next().value;
    if (oldest === undefined) break;
    map.delete(oldest);
  }
}

export function commitDecisionDrafts(next: Map<string, StoredDecisionDraft>) {
  boundMap(next);
  cachedDrafts = next;
  const serialized = next.size
    ? JSON.stringify(Object.fromEntries(
        [...next.entries()].map(([id, entry]) => [id, {
          selection: entry.selection,
          customText: entry.customText,
          hash: entry.hash,
        }]),
      ))
    : null;
  const synced = writeStorage(DECISION_DRAFTS_KEY, serialized);
  if (synced !== undefined) cachedDraftRaw = synced;
  draftListeners.forEach((listener) => listener());
}

export function subscribeDecisionDrafts(listener: () => void): () => void {
  draftListeners.add(listener);
  return () => { draftListeners.delete(listener); };
}

export function getDecisionDraftsSnapshot(): DecisionDrafts {
  return loadDrafts();
}

export function setDecisionDraft(d: ExternalDecision, draft: CardDraft) {
  const next = new Map(loadDrafts());
  if (!draft.selection && !draft.customText) next.delete(d.id);
  else next.set(d.id, { ...draft, hash: d.state_hash });
  commitDecisionDrafts(next);
}

export function clearDecisionDrafts(ids: Iterable<string>) {
  const next = new Map(loadDrafts());
  for (const id of ids) next.delete(id);
  commitDecisionDrafts(next);
}

/** Clear all persisted decision drafts (credential switch and test teardown). */
export function resetDecisionDrafts() {
  commitDecisionDrafts(new Map());
}

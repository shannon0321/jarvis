import type { Interaction, Question } from "./types";

type Selection = [number, number, "forward" | "backward" | "none"];
type AnswerField = { text: string; picked: string[]; selection?: Selection };
export type InteractionDraft = { question?: string; fields: Record<string, AnswerField> };

const empty: InteractionDraft = { fields: {} };
const drafts = new Map<string, InteractionDraft>();
const privateKeys = new Set<string>();
const prefix = "persona.interaction-draft:";
const listeners = new Set<() => void>();
let revision = 0;
const changed = () => {
  revision++;
  for (const listener of listeners) listener();
};

/** Told of every draft that is kept or dropped: a card can stand on the page twice, and both show the one draft. */
export function subscribeInteractionDrafts(listener: () => void): () => void {
  listeners.add(listener);
  return () => void listeners.delete(listener);
}
export const interactionDraftsRevision = () => revision;

export function interactionDraftKey(ix: Interaction): string {
  return prefix + JSON.stringify([ix.manager ?? "", ix.machine_id, ix.session_id, ix.id]);
}

function privateDraft(ix: Interaction): boolean {
  return Boolean(ix.secret || ix.interactive_terminal_id || ix.kind === "elicitation");
}

export function readInteractionDraft(ix: Interaction): InteractionDraft {
  const key = interactionDraftKey(ix);
  const live = drafts.get(key);
  if (live) return live;
  if (!privateDraft(ix)) {
    try {
      const stored = sessionStorage.getItem(key);
      if (stored) {
        const draft = JSON.parse(stored) as InteractionDraft;
        drafts.set(key, draft);
        return draft;
      }
    } catch { /* The draft can still be kept in memory. */ }
  }
  return empty;
}

export function saveInteractionDraft(ix: Interaction, draft: InteractionDraft) {
  const key = interactionDraftKey(ix);
  drafts.set(key, draft);
  if (privateDraft(ix)) {
    privateKeys.add(key);
  } else {
    try { sessionStorage.setItem(key, JSON.stringify(draft)); } catch { /* The in-memory draft still holds the answer. */ }
  }
  changed();
}

/** What is picked on a question of `ix`, of what it still offers. */
export function pickedOn(q: Question, draft: InteractionDraft): string[] {
  return (draft.fields[q.question]?.picked ?? []).filter((label) => q.options?.some((option) => option.label === label));
}

/** The answer to each question of `ix` as it is sent, its written words before what is picked; undefined until every one has
 *  an answer. */
export function answeredFields(ix: Interaction, draft: Pick<InteractionDraft, "fields">): Record<string, string> | undefined {
  const answers = (ix.questions ?? []).map((q) => [q.question, draft.fields[q.question]?.text.trim() || pickedOn(q, draft).join(", ")]);
  return answers.length && answers.every(([, answer]) => answer) ? Object.fromEntries(answers) : undefined;
}

export function clearInteractionDraft(ix: Interaction) {
  removeDraft(interactionDraftKey(ix));
}

function draftKeys(): string[] {
  const keys = new Set(drafts.keys());
  try {
    for (let i = 0; i < sessionStorage.length; i++) {
      const key = sessionStorage.key(i);
      if (key?.startsWith(prefix)) keys.add(key);
    }
  } catch { /* The in-memory drafts still belong to this session. */ }
  return [...keys];
}

export function clearInteractionDrafts() {
  for (const key of draftKeys()) removeDraft(key);
}

function removeDraft(key: string) {
  drafts.delete(key);
  privateKeys.delete(key);
  try { sessionStorage.removeItem(key); } catch { /* Storage is unavailable. */ }
  changed();
}

export function hasInteractionDrafts(): boolean {
  return drafts.size > 0 || draftKeys().length > 0;
}

export function interactionDraftEntries() {
  return draftKeys().map((key) => {
    let draft = drafts.get(key);
    if (!draft) {
      try {
        const stored = sessionStorage.getItem(key);
        if (stored) draft = JSON.parse(stored) as InteractionDraft;
      } catch { /* The in-memory entries remain available. */ }
    }
    const [, machine, session, id] = JSON.parse(key.slice(prefix.length)) as [string, string, string, string];
    return { machine, session, id, draft, private: privateKeys.has(key), dismiss: () => removeDraft(key) };
  });
}

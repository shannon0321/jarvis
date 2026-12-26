import { api, enc } from "./api";
import type { KnowledgePage, KnowledgeRules, KnowledgeStoreStatus } from "./types";

export const readKnowledgeStore = (signal?: AbortSignal) =>
  api<KnowledgeStoreStatus>("/assistant/knowledge/store", { signal });

export const readKnowledgeRules = (signal?: AbortSignal) =>
  api<KnowledgeRules>("/assistant/knowledge/rules", { signal });

export const readKnowledgePage = (ref: string, signal?: AbortSignal) =>
  api<KnowledgePage>(`/assistant/knowledge/page?ref=${enc(ref)}`, { signal });

/** What the owner does to a rule: end, restore, or clear/restore disputes on a page, or undo the change a chat line tells of. */
export const changeKnowledgeRule = (
  change:
    | { op: "end" | "restore" | "clear_dispute"; page: string }
    | { op: "restore_dispute"; page: string; disputed: string[] }
    | { op: "undo"; line: string },
) =>
  api<KnowledgeRules>("/assistant/knowledge/rules", { method: "POST", json: change });

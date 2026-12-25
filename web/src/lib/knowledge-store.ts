import { api } from "./api";
import type { KnowledgeStoreStatus } from "./types";

export const readKnowledgeStore = (signal?: AbortSignal) =>
  api<KnowledgeStoreStatus>("/assistant/knowledge/store", { signal });

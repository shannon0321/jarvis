// The last complete assistant response, restored while the hub reads it again on a full reload.
// It is a display snapshot, never an authority: refreshAssistant applies the fresh response through
// the same request ordering as before. The feed cache's scope partitions it by hub and credential.
import { availableConversation } from "./conversation-deleted";
import { removeStoredValue, storedValue, storeValue } from "./compatibility";
import { feedCacheScope, fingerprint, scopedKey } from "./feed-cache";
import { decodeSessionRows } from "./session-row-decoder";
import type { AssistantInfo, AssistantOwner } from "./types";
import { boolean, record, shape, string } from "./wire-guards";

const VERSION = 1;
const PREFIX = "assistant-view:";

export interface AssistantSnapshot {
  /** The actual manager, including the default whose request used no manager header. */
  manager: string;
  assistant: AssistantInfo;
}

const key = (page: string) => scopedKey(feedCacheScope(), `${PREFIX}${fingerprint(page)}`);
/** The owner the answer carries (lib/owner.ts reads it too). */
export const isOwner = shape<AssistantOwner>({ name: string, hue: string, chosen: boolean }, { team: string, photo: string, assistant_photo: string });
const isAssistantHeader = shape<Omit<AssistantInfo, "conversations">>({ machine_id: string }, {
  manager: string, main_machine_id: string, launcher: string, cwd: string, main: string, timezone: string,
  notes: string, notes_effective: string, main_background_folded: boolean, owner: isOwner,
});

/** page is the explicit manager, or "" for the default whose roster identity may not be known yet. */
export function readAssistantSnapshot(page: string): AssistantSnapshot | null {
  try {
    const storageKey = key(page);
    if (!storageKey) return null;
    const value: unknown = JSON.parse(storedValue(storageKey) ?? "null");
    if (!record(value) || value.version !== VERSION || !string(value.manager)) return null;
    if (page && value.manager !== page) return null;
    const assistant = value.assistant;
    if (!isAssistantHeader(assistant)) return null;
    const conversations = decodeSessionRows(assistant.conversations);
    if (!conversations) return null;
    return {
      manager: value.manager,
      assistant: { ...assistant, conversations: conversations.filter(availableConversation) },
    };
  } catch {
    return null; // unavailable storage, malformed JSON, signed out, or another credential
  }
}

export function writeAssistantSnapshot(page: string, manager: string, assistant: AssistantInfo): void {
  try {
    const storageKey = key(page);
    if (storageKey) storeValue(storageKey, JSON.stringify({ version: VERSION, manager, assistant }));
  } catch {
    // Full or disabled storage only means the next reload waits for the hub, as before.
  }
}

export function clearAssistantSnapshot(page: string): void {
  try {
    const storageKey = key(page);
    if (storageKey) removeStoredValue(storageKey);
  } catch {
    // Storage can be unavailable while a roster change is being applied.
  }
}

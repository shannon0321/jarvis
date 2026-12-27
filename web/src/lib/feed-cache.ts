import { conversationDeleted, onConversationDeleted } from "./conversation-deleted";
// One main conversation's newest page, for rendering before the hub answers. This is never a source of authority.
import { BASE } from "./base";
import { credentialEpoch } from "./credential-epoch";
import type { FeedItem } from "./feed";
import { isFeedItem } from "./feed-wire";
import type { AssistantInfo, Item } from "./types";
import { FIRST_EXCHANGES, tailWindowStart } from "./visible-exchanges";
import { hasPrivateRefusal, publicRefusalItem } from "./refusal-public";

const PREFIX = "persona.feedCache.v1:";
export const FEED_CACHE_MAX_BYTES = 256 * 1024;
export const FEED_CACHE_MAX_ITEMS = 200;
const DATA_IMAGE_URI = /data:image\/[^\s;,]+;base64,[^\s"'<>)]*/gi;
const DATA_IMAGE_TEST = /data:image\/[^\s;,]+;base64,/i;
const DATA_IMAGE_PREFIX = /data:image\//i;
const encoder = new TextEncoder();

export interface FeedCache {
  machineID: string;
  sessionID: string;
  manager?: string;
  items: Item[];
  hasMore: boolean;
  history?: string;
  /** What the hub's feed put between the items (lib/feed.ts): the words drawn from here stand where they will stand. */
  feed?: FeedItem[];
}

// This 64-bit FNV-1a fingerprint avoids copying the token into another storage key; it is not a security
// boundary, since persona.token already stores the credential in the same localStorage. feedCacheScope clears
// all cached feeds when the hub or account identity changes, so cache partitioning needs no cryptographic hash.
export function fingerprint(value: string): string {
  let hash = 0xcbf29ce484222325n;
  for (const byte of encoder.encode(value)) hash = BigInt.asUintN(64, (hash ^ BigInt(byte)) * 0x100000001b3n);
  return hash.toString(16).padStart(16, "0");
}

/** Includes the proxy prefix: two hubs behind the same origin must not share their cached conversation. */
export function feedCacheKey(hub: string, token: string, deviceID = "", epoch = ""): string | null {
  if (!token) return null;
  // A saved device id can be stale after pasting a different jd_ token or pairing against an older hub.
  return `${PREFIX}${fingerprint(hub)}:${fingerprint(JSON.stringify(epoch ? [deviceID, token, epoch] : [deviceID, token]))}`;
}

interface OversizedMemo {
  scope: string;
  machineID: string;
  sessionID: string;
  manager: string | undefined;
  history: string | undefined;
  hasMore: boolean;
  items: Item[];
}

let generation = 0;
let identity = "";
let key: string | null = null;
let oversized: OversizedMemo | null = null;
let hydrated: { scope: string; raw: string; page: FeedCache } | undefined;

/** Capture before starting a read. Its in-memory generation also fences logout followed by the same login. */
export function feedCacheScope(): string | null {
  try {
    const token = localStorage.getItem("persona.token") ?? "";
    const deviceID = localStorage.getItem("persona.tokenId") ?? "";
    const hub = location.origin + BASE;
    const epoch = credentialEpoch();
    const now = JSON.stringify([hub, token, deviceID, epoch]);
    if (identity !== now) {
      if (identity) clearFeedCache();
      oversized = null;
      identity = now;
      key = feedCacheKey(hub, token, deviceID, epoch);
    }
    return key ? `${key}.${generation}` : null;
  } catch {
    return null;
  }
}

/** Sign-out and credential replacement remove every cached feed of this origin, including other proxy prefixes. */
export function clearFeedCache(): void {
  generation++;
  oversized = null;
  hydrated = undefined;
  clearMemoryPages();
  try {
    for (let i = localStorage.length - 1; i >= 0; i--) {
      const stored = localStorage.key(i);
      if (stored?.startsWith(PREFIX)) localStorage.removeItem(stored);
    }
  } catch { /* Storage can be disabled or full; caching must never prevent signing out. */ }
}

const storageKey = (scope: string) => scope.slice(0, scope.lastIndexOf("."));

/** Another cache's key under the same hub and sign-in (lib/extension-slots.ts, lib/extension-view-cache.ts), null once
 *  `scope` is not the current one: it starts with the feed's, so signing out or new credentials remove it too. */
export const scopedKey = (scope: string | null, name: string) => (scope && scope === feedCacheScope() ? `${storageKey(scope)}:${name}` : null);

export function discardFeedCache(scope: string | null): void {
  if (!scope || scope !== feedCacheScope()) return;
  oversized = null;
  hydrated = undefined;
  try { localStorage.removeItem(storageKey(scope)); } catch { /* Best effort. */ }
}

function discardStaleCache(scope: string): void {
  const k = storageKey(scope);
  try {
    if (localStorage.getItem(k) === null) return;
    localStorage.removeItem(k);
  } catch { /* Best effort. */ }
}

function exceedsMaxBytes(raw: string): boolean {
  if (raw.length > FEED_CACHE_MAX_BYTES) return true;
  if (raw.length * 3 <= FEED_CACHE_MAX_BYTES) return false;
  return encoder.encode(raw).length > FEED_CACHE_MAX_BYTES;
}

function exceedsTextFloor(items: Item[]): boolean {
  let minBytes = 0;
  for (const it of items) {
    const text = it.text;
    if (typeof text === "string" && text.length > 0 && !DATA_IMAGE_PREFIX.test(text)) {
      minBytes += text.length;
      if (minBytes > FEED_CACHE_MAX_BYTES) return true;
    }
  }
  return false;
}

function matchesOversized(scope: string, value: FeedCache, hasMore: boolean, rawItems: Item[]): boolean {
  if (!oversized || oversized.scope !== scope || oversized.machineID !== value.machineID || oversized.sessionID !== value.sessionID
    || oversized.manager !== value.manager || oversized.history !== value.history || oversized.hasMore !== hasMore
    || rawItems.length < oversized.items.length) return false;
  for (let i = 0; i < oversized.items.length; i++) if (rawItems[i] !== oversized.items[i]) return false;
  return true;
}

const object = (value: unknown): value is Record<string, unknown> => !!value && typeof value === "object" && !Array.isArray(value);
const strings = (value: Record<string, unknown>, fields: string[]) => fields.every((field) => value[field] === undefined || typeof value[field] === "string");
const numbers = (value: Record<string, unknown>, fields: string[]) => fields.every((field) => value[field] === undefined || (typeof value[field] === "number" && Number.isFinite(value[field])));
function validItem(value: unknown): value is Item {
  if (!object(value) || typeof value.id !== "string" || !value.id || !Number.isSafeInteger(value.seq)) return false;
  if (!["user", "assistant", "system"].includes(String(value.role))) return false;
  if (!["text", "thinking", "tool_use", "tool_result", "notice", "image", "fold", "recap"].includes(String(value.kind))) return false;
  if (!strings(value, ["text", "ts", "tool_use_id", "tool_name", "from", "client_msg_id", "source_fingerprint"]) || !numbers(value, ["full_size"])) return false;
  if (["is_error", "queued", "wake"].some((field) => value[field] !== undefined && typeof value[field] !== "boolean")) return false;
  if (value.image !== undefined && (!object(value.image) || typeof value.image.mime !== "string"
    || !numbers(value.image, ["size", "width", "height"]) || (value.image.lazy !== undefined && typeof value.image.lazy !== "boolean"))) return false;
  if (value.tool_input !== undefined && !object(value.tool_input)) return false;
  if (value.compact !== undefined && (!object(value.compact) || !strings(value.compact, ["trigger"]) || !numbers(value.compact, ["pre_tokens"])
    || (value.compact.notes !== undefined && (!Array.isArray(value.compact.notes) || !value.compact.notes.every((note) => typeof note === "string"))))) return false;
  if (value.source !== undefined && (!object(value.source) || typeof value.source.kind !== "string"
    || !strings(value.source, ["conversation_id", "title", "turn_id"]))) return false;
  if (value.injected !== undefined && (!object(value.injected) || typeof value.injected.kind !== "string" || typeof value.injected.line !== "string"
    || !strings(value.injected, ["state", "title", "machine", "todo_id", "detail"]))) return false;
  if (value.task !== undefined && (!object(value.task) || typeof value.task.kind !== "string" || typeof value.task.status !== "string"
    || !strings(value.task, ["title", "task_id", "tool_use_id", "output_file", "detail"]) || !numbers(value.task, ["exit_code"]))) return false;
  if (value.fold !== undefined) {
    const fold = value.fold;
    if (!object(fold) || ![fold.items, fold.tools, fold.thoughts, fold.through_seq].every(Number.isFinite)) return false;
    if (!strings(fold, ["until", "through_id"])) return false;
    if (fold.images !== undefined && (!Array.isArray(fold.images) || !fold.images.every((image) => object(image)
      && strings(image, ["item_id", "tool_use_id", "tool", "source", "path", "machine", "mime"]) && numbers(image, ["size", "width", "height"])))) return false;
    if (fold.tasks !== undefined && (!Array.isArray(fold.tasks) || !fold.tasks.every((task) => object(task)
      && strings(task, ["replace", "source_item_id", "source_tool_use_id"]) && numbers(task, ["source_seq"])
      && Array.isArray(task.entries) && task.entries.every((entry) => object(entry) && typeof entry.id === "string"
        && strings(entry, ["subject", "description", "status"]))))) return false;
    if (fold.changes != null && (!Array.isArray(fold.changes) || !fold.changes.every((change) => object(change) && typeof change.path === "string"
      && typeof change.add === "number" && typeof change.del === "number" && Number.isFinite(change.add) && Number.isFinite(change.del)
      && typeof change.exact === "boolean"))) return false;
  }
  return true;
}

function validFeed(value: unknown): value is FeedCache {
  return object(value) && typeof value.machineID === "string" && !!value.machineID && typeof value.sessionID === "string" && !!value.sessionID
    && (value.manager === undefined || typeof value.manager === "string") && (value.history === undefined || typeof value.history === "string")
    && typeof value.hasMore === "boolean" && Array.isArray(value.items) && value.items.length <= FEED_CACHE_MAX_ITEMS && value.items.every(validItem)
    && (value.feed === undefined || Array.isArray(value.feed) && value.feed.every(isFeedItem));
}

// Keep lazy image metadata, including dimensions, so the normal image component can load bytes from the hub.
function withoutImageBodies(this: Record<string, unknown>, name: string, value: unknown): unknown {
  if (name === "image" && object(value)) {
    const { data: _data, ...metadata } = value;
    return { ...metadata, lazy: true };
  }
  if (name === "data" && (this.type === "base64" || String(this.mime ?? this.media_type ?? "").startsWith("image/"))) return undefined;
  if (typeof value === "string") return value.length >= 19 && DATA_IMAGE_TEST.test(value) ? value.replace(DATA_IMAGE_URI, "[image omitted]") : value;
  return value;
}

function hasImageBodies(value: unknown): boolean {
  if (typeof value === "string") return DATA_IMAGE_TEST.test(value);
  if (Array.isArray(value)) return value.some(hasImageBodies);
  if (!object(value)) return false;
  if ("data" in value && (value.type === "base64" || String(value.mime ?? value.media_type ?? "").startsWith("image/"))) return true;
  if (object(value.image) && ("data" in value.image || value.image.lazy !== true)) return true;
  return Object.values(value).some(hasImageBodies);
}

export function readFeedCache(scope: string | null = feedCacheScope()): FeedCache | null {
  if (!scope || scope !== feedCacheScope()) return null;
  let raw: string | null;
  try {
    raw = localStorage.getItem(storageKey(scope));
  } catch {
    return null;
  }
  if (raw === null) return null;
  try {
    if (!raw || exceedsMaxBytes(raw)) {
      discardFeedCache(scope);
      return null;
    }
    if (hydrated?.scope === scope && hydrated.raw === raw && !conversationDeleted(hydrated.page.machineID, hydrated.page.sessionID)) return hydrated.page;
    const parsed: unknown = JSON.parse(raw);
    if (!validFeed(parsed) || conversationDeleted(parsed.machineID, parsed.sessionID)) {
      discardFeedCache(scope);
      return null;
    }
    // A record with embedded image bytes was not written by this version. Never hydrate an unsanitized record.
    // Nor one an older version wrote with a refusal record's whole line in it (#2528): it is never shown again.
    if (hasImageBodies(parsed) || containsCredential(raw) || parsed.items.some(hasPrivateRefusal)) {
      discardFeedCache(scope);
      return null;
    }
    const page = newestTurns(parsed);
    hydrated = { scope, raw, page };
    return page;
  } catch {
    discardFeedCache(scope);
    return null;
  }
}

export function containsCredential(raw: string): boolean {
  const token = localStorage.getItem("persona.token") ?? "";
  return !!token && [token, encodeURIComponent(token), JSON.stringify(token).slice(1, -1)].some((value) => raw.includes(value));
}

/** Cache only the newest visible exchanges. Older bodies remain reachable through paging. */
function newestTurns(value: FeedCache): FeedCache {
  const start = tailWindowStart(value.items, FIRST_EXCHANGES);
  const items = value.items.slice(start);
  return {
    machineID: value.machineID, sessionID: value.sessionID, manager: value.manager,
    items: items.map(publicRefusalItem), hasMore: value.hasMore || start > 0, history: value.history, feed: feedAmong(items, value.feed),
  };
}

/** The part of the feed that stands among these items, or after them. */
function feedAmong(items: Item[], feed: FeedItem[] | undefined): FeedItem[] | undefined {
  const from = Date.parse(items.find((item) => item.ts)?.ts ?? "");
  return feed?.filter((entry) => !(Date.parse(entry.at) < from));
}

export function writeFeedCache(scope: string | null, value: FeedCache): boolean {
  if (conversationDeleted(value.machineID, value.sessionID)) return false;
  if (!scope || scope !== feedCacheScope()) return false;
  try {
    const start = tailWindowStart(value.items, FIRST_EXCHANGES);
    const rawItems = start ? value.items.slice(start) : value.items;
    const hasMore = value.hasMore || start > 0;
    if (rawItems.length > FEED_CACHE_MAX_ITEMS) {
      oversized = null;
      discardStaleCache(scope);
      return false;
    }
    if (matchesOversized(scope, value, hasMore, rawItems)) {
      discardStaleCache(scope);
      return false;
    }
    const page: FeedCache = {
      machineID: value.machineID, sessionID: value.sessionID, manager: value.manager,
      items: rawItems.map(publicRefusalItem), hasMore, history: value.history, feed: feedAmong(rawItems, value.feed),
    };
    if (exceedsTextFloor(page.items)) {
      discardStaleCache(scope);
      oversized = { scope, machineID: value.machineID, sessionID: value.sessionID, manager: value.manager, history: value.history, hasMore, items: rawItems };
      return false;
    }
    let raw = JSON.stringify(page, withoutImageBodies);
    // the words come first: a feed that is too long to be kept beside them is not
    if (page.feed && exceedsMaxBytes(raw)) raw = JSON.stringify({ ...page, feed: undefined }, withoutImageBodies);
    if (exceedsMaxBytes(raw)) {
      discardStaleCache(scope);
      oversized = { scope, machineID: value.machineID, sessionID: value.sessionID, manager: value.manager, history: value.history, hasMore, items: rawItems };
      return false;
    }
    oversized = null;
    if (!validFeed(page) || containsCredential(raw)) {
      discardStaleCache(scope);
      return false;
    }
    localStorage.setItem(storageKey(scope), raw);
    return true;
  } catch {
    oversized = null;
    discardStaleCache(scope);
    return false;
  }
}

// Every other chat's newest page, for reopening it at once while the hub refreshes it. Memory only, unlike the main
// conversation's above. The key starts with the scope, so another hub or login never matches an entry.
export const MEMORY_PAGES = 20;
const MEMORY_BYTES = 8 * 1024 * 1024;
const memory = new Map<string, { page: FeedCache; bytes: number }>();
const mounted = new Map<string, number>();

// Charge UTF-16 strings and object slots, including nested tool output. Walk
// iteratively so a deeply nested payload never consumes the call stack.
function pageBytes(page: FeedCache) {
  const stack: unknown[] = [page];
  const seen = new Set<object>();
  let bytes = 0;
  while (stack.length && bytes <= MEMORY_BYTES) {
    const value = stack.pop();
    if (typeof value === "string") bytes += value.length * 2;
    else if (value && typeof value === "object" && !seen.has(value)) {
      seen.add(value);
      bytes += 32;
      for (const key in value) {
        bytes += 16;
        if (bytes > MEMORY_BYTES) return bytes;
        stack.push((value as Record<string, unknown>)[key]);
      }
    }
  }
  return bytes;
}

const memoryKey = (scope: string, mid: string, sid: string) => JSON.stringify([scope, mid, sid]);

// Evict a cold entry before a mounted one. Mounted views own their rows
// independently of this cache, including while a reply is streaming.
export function retainMemoryPage(scope: string | null, mid: string, sid: string) {
  if (!scope) return;
  const key = memoryKey(scope, mid, sid);
  mounted.set(key, (mounted.get(key) ?? 0) + 1);
  return () => {
    const left = mounted.get(key)! - 1;
    if (left) mounted.set(key, left);
    else mounted.delete(key);
  };
}

export function clearMemoryPages(): void {
  memory.clear();
}

export function readMemoryPage(scope: string | null, mid: string, sid: string): FeedCache | null {
  if (conversationDeleted(mid, sid)) return null;
  if (!scope || scope !== feedCacheScope()) return null;
  const key = memoryKey(scope, mid, sid);
  const entry = memory.get(key);
  if (!entry) return null;
  // A Map iterates in insertion order: the first key is always the least recently used.
  memory.delete(key);
  memory.set(key, entry);
  return entry.page;
}

export function discardMemoryPage(scope: string | null, mid: string, sid: string): void {
  if (scope) memory.delete(memoryKey(scope, mid, sid));
}

/** An empty page is not kept: it would stand in for the loading state with nothing to show. */
export function writeMemoryPage(scope: string | null, value: FeedCache): void {
  if (conversationDeleted(value.machineID, value.sessionID)) return;
  if (!scope || scope !== feedCacheScope()) return;
  const key = memoryKey(scope, value.machineID, value.sessionID);
  memory.delete(key);
  if (!value.items.length) return;
  const start = tailWindowStart(value.items, FIRST_EXCHANGES, FEED_CACHE_MAX_ITEMS);
  const page = newestTurns({ ...value, items: value.items.slice(start), hasMore: value.hasMore || start > 0 });
  const bytes = pageBytes(page);
  if (bytes > MEMORY_BYTES) return;
  memory.set(key, { page, bytes });
  let total = 0;
  for (const entry of memory.values()) total += entry.bytes;
  while (memory.size > MEMORY_PAGES || total > MEMORY_BYTES) {
    const oldest = [...memory.keys()].find((k) => !mounted.has(k)) ?? memory.keys().next().value!;
    total -= memory.get(oldest)!.bytes;
    memory.delete(oldest);
  }
}

/** A confirmed main stays on its routing node when the new-chat default changes. */
export function mainConversationMachine(assistant: AssistantInfo | null | undefined): string | undefined {
  if (!assistant?.main) return assistant?.machine_id;
  return assistant.main_machine_id ||
    assistant.conversations.find((c) => c.session_id === assistant.main)?.machine_id ||
    assistant.machine_id;
}

// Do not retain a deleted transcript, including writes from an unmounting chat.
onConversationDeleted((mid, sid) => {
  for (const [key, { page }] of memory) if (page.machineID === mid && page.sessionID === sid) memory.delete(key);
  const scope = feedCacheScope();
  if (!scope) return;
  try {
    const raw = localStorage.getItem(storageKey(scope));
    const page = raw ? JSON.parse(raw) as FeedCache : null;
    if (page?.machineID === mid && page.sessionID === sid) discardFeedCache(scope);
  } catch { /* A missing cache never blocks deletion. */ }
});

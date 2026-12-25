// Channel names and source marks in conversations.
import { useEffect, useState, useSyncExternalStore } from "react";
import { api } from "./api";
import { itemHeaders } from "./manager-choice";
import { useStore } from "./store";

// ── wire types (server/internal/channel) ─────────────────

export type ChannelState = "connected" | "not_connected" | "error" | "disabled" | "not_installed";

export interface ChannelCapabilities {
  images_in?: boolean;
  files_in?: boolean;
  voice_in?: boolean;
  format?: "markdown" | "plain";
  max_text?: number;
  asks?: "none" | "text" | "buttons";
  push?: boolean;
  reply_only?: boolean;
  typing?: boolean;
  progress?: boolean;
  threads?: boolean;
}

export interface ChannelTarget {
  kind: "main" | "new" | "conversation" | "agent";
  machine_id?: string;
  session_id?: string;
  title?: string;
}

export interface ChannelFeature {
  id: string;
  title: string;
  description?: string;
  on: boolean;
}

/** One of GET /api/v1/channels (channel.View). */
export interface Channel {
  id: string;
  name: string;
  kind: "app" | "im" | "mention" | "voice";
  source: "builtin" | "plugin" | "market";
  plugin?: string;
  market?: string;
  installed: boolean;
  enabled: boolean;
  state: ChannelState;
  error?: string;
  account?: { id?: string; name: string };
  description?: string;
  capabilities: ChannelCapabilities;
  target?: ChannelTarget;
  features?: ChannelFeature[];
  bind: "none" | "qr" | "code" | "fields" | "config";
  surfaces?: string[];
  last_event_at?: string;
  read_only?: boolean;
}

/** `manager`: whose channels (another manager's); none: the default's. */
async function listChannels(manager?: string): Promise<Channel[]> {
  const r = await api<{ channels?: Channel[] }>("/channels", { headers: itemHeaders(manager) });
  return r.channels ?? [];
}

// ── where a message came from ────────────────────────────

/** The channel a message came from, by its client_msg_id's prefix (`wechat-…`), when it is one there is. */
export function channelOf(clientMsgId: string | undefined, list: Pick<Channel, "id" | "name" | "kind">[]): Pick<Channel, "id" | "name" | "kind"> | undefined {
  if (!clientMsgId) return undefined;
  const dash = clientMsgId.indexOf("-");
  if (dash <= 0) return undefined;
  const head = clientMsgId.slice(0, dash);
  return list.find((c) => c.id === head && c.kind !== "app");
}

// The list, fetched once per hub, provides the
// source marks in conversations. forgetChannels() starts a new generation: a read already out when it was called is
// not cached, and the hooks already mounted read again. A read is shared by every hook asking under the same
// generation and features key, and cached under the key it started with.
let cached: { key: string; list: Channel[] } | null = null;
let inflight: { gen: number; key: string; promise: Promise<Channel[]> } | null = null;
let generation = 0;
const listeners = new Set<() => void>();

function subscribeGeneration(on: () => void) {
  listeners.add(on);
  return () => void listeners.delete(on);
}

const currentGeneration = () => generation;

/** The shared read for this generation and features key, started when there is none. */
function readChannels(key: string) {
  if (inflight && inflight.gen === generation && inflight.key === key) return inflight;
  const run = { gen: generation, key, promise: listChannels() };
  inflight = run;
  run.promise.then((l) => {
    if (run.gen === generation) cached = { key: run.key, list: l };
  }, () => {}).finally(() => {
    if (inflight === run) inflight = null;
  });
  return run;
}

/** The channels as the conversations need them (names for the source marks); [] on a hub without them. */
export function useChannels(): Channel[] {
  const key = useStore((s) => s.features.join(","));
  // The third argument is the server snapshot: renderToString (used by the bubble tests) needs one.
  const gen = useSyncExternalStore(subscribeGeneration, currentGeneration, currentGeneration);
  const [list, setList] = useState<Channel[]>(() => (cached && cached.key === key ? cached.list : []));
  useEffect(() => {

    if (cached?.key === key) {
      setList(cached.list);
      return;
    }
    let live = true;
    readChannels(key).promise.then((l) => {
      if (live) setList(l);
    }, () => {});
    return () => void (live = false);
  }, [key, gen]);
  return list;
}

/** Drop the read in flight and have mounted hooks read the channel list again. */
export function forgetChannels() {
  cached = null;
  inflight = null;
  generation++;
  for (const on of listeners) on();
}

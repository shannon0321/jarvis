// Live chat-owned state shared from an open Agent ChatView to the right-rail AgentInspector and AgentLiveStrip:
// live transcript items (for foreground running tools, compaction timestamp and loaded changes), slash-command target,
// compaction action, and optional team / side-session panels. Provided while the Agent chat is mounted.
import { useSyncExternalStore } from "react";
import type { SlashTarget } from "./cli-slash-commands";
import type { Item, Session } from "./types";

export interface InspectorChat {
  items: readonly Item[];
  hasEarlier: boolean;
  slashTarget?: SlashTarget;
  onCompact?: () => Promise<unknown>;
  compactDisabled?: boolean;
  team?: { needs: boolean; onToggle: () => void };
  sides?: { count: number; needs: boolean; onToggle: () => void };
  children: readonly Session[];
  openTerminal?: () => void;
}

const chats = new Map<string, InspectorChat[]>();
const keyOf = (mid: string, sid: string) => `${mid}/${sid}`;
const watchers = new Set<() => void>();
const notify = () => watchers.forEach((w) => w());

export function provideInspectorChat(mid: string, sid: string, chat: InspectorChat): () => void {
  const k = keyOf(mid, sid);
  chats.set(k, [...(chats.get(k) ?? []), chat]);
  notify();
  return () => {
    const rest = (chats.get(k) ?? []).filter((c) => c !== chat);
    if (rest.length) chats.set(k, rest);
    else chats.delete(k);
    notify();
  };
}

export function inspectorChat(mid: string, sid: string): InspectorChat | undefined {
  const list = chats.get(keyOf(mid, sid));
  return list?.[list.length - 1];
}

export function useInspectorChat(mid: string | undefined, sid: string | undefined): InspectorChat | undefined {
  const read = () => (mid && sid ? inspectorChat(mid, sid) : undefined);
  return useSyncExternalStore(
    (fn) => {
      watchers.add(fn);
      return () => void watchers.delete(fn);
    },
    read,
    read,
  );
}

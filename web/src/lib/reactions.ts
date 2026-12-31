// An absent set means this manager hasn't offered reactions. A missing row in
// a complete set means this message has none. Reconnect uses normal row replay.
import { useSyncExternalStore } from "react";
import { api, enc, errorText } from "./api";
import { itemHeaders, useLinkManager, useShownManager } from "./manager-choice";
import { onRowsChange, onRowsMode, rawRow, setLoaded } from "./rows/store";
import { toast } from "./toast";
import type { ReactionGroup, RoomRow } from "./types";
import { id, list, shape } from "./wire-guards";

const groups = list(shape<ReactionGroup>({ emoji: id, actors: list(id) }));
const empty: ReactionGroup[] = [];
function subscribe(update: () => void) {
  const rows = onRowsChange("reaction", update);
  const mode = onRowsMode(update);
  return () => { rows(); mode(); };
}

export function useReactions(chat: RoomRow | string | undefined, target?: string) {
  const shown = useShownManager();
  const linked = useLinkManager();
  const room = typeof chat === "object" ? chat : undefined;
  const address = typeof chat === "string" ? chat : chat?.id;
  const manager = room ? shown : linked ?? shown;
  const read = () => {
    if (!target || !address || !setLoaded("reaction", manager)) return;
    const row = rawRow("reaction", manager, address + "\n" + target);
    return row && groups(row.reactions) ? row.reactions : empty;
  };
  const reactions = useSyncExternalStore(subscribe, read, read);
  if (!reactions) return;
  const self = room?.me ?? "me";
  const mine = (emoji: string) => reactions.some((g) => g.emoji === emoji && g.actors.includes(self));
  function toggle(emoji: string) {
    const path = room ? `/rooms/${enc(room.id)}/reactions` : "/assistant/reactions";
    const json = { chat: room ? undefined : chat, target_id: target, emoji, action: mine(emoji) ? "remove" : "add" };
    void api(path, { method: "PUT", json, headers: itemHeaders(manager) }).catch((e) => toast(errorText(e), "error"));
  }
  return { reactions, mine, toggle, room };
}

export type MessageReactions = NonNullable<ReturnType<typeof useReactions>>;

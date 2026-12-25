import { identifier, isRollover } from "./continuity";
import { decodedPage } from "./item-upserts";
import { sessionAddress } from "./socket-frame";
import type { ItemsEvent, ItemsEventWire, LiveAnchor, LiveTextPhase, SessionTextPatch, TurnBoundaryWire } from "./types";
import { boolean, id, positive, record, sequence, shape, string } from "./wire-guards";

// The item reader owns the raw rows. Keep their cardinality until it has decoded them.
const itemBatch = (value: unknown): value is unknown[] | null => value === null || Array.isArray(value);
type ItemBatch = Omit<ItemsEventWire, "items" | "type"> & { items: unknown[] | null };
const isItemBatch = shape<ItemBatch>(
  { machine_id: identifier, session_id: identifier, items: itemBatch },
  {
    history: string, from_seq: sequence, to_seq: sequence, backlog: boolean, has_more: boolean,
    more_after: boolean, partial: boolean, item_cursor: string, item_reset: boolean,
  },
);

function inputPosition(frame: Record<string, unknown>) {
  return {
    clientMessageID: string(frame.client_msg_id) ? frame.client_msg_id : undefined,
    inputSeq: positive(frame.input_seq) ? frame.input_seq : undefined,
  };
}

function liveAnchor(frame: Record<string, unknown>): LiveAnchor | undefined {
  if (!positive(frame.turn) || !sequence(frame.rev)) return;
  return {
    turn: frame.turn,
    rev: frame.rev,
    nativeInputID: string(frame.native_input_id) ? frame.native_input_id : undefined,
    ...inputPosition(frame),
  };
}

function textPhase(frame: Record<string, unknown>): LiveTextPhase | undefined {
  if (frame.phase === "thinking") return "thinking";
}

function isTextPatch(frame: Record<string, unknown>): frame is Record<string, unknown> & Pick<SessionTextPatch, "offset" | "text" | "more"> {
  return sequence(frame.offset) && string(frame.text) && (frame.more === undefined || boolean(frame.more));
}

const isTurnBoundary = shape<Pick<TurnBoundaryWire, "machine_id" | "session_id" | "turn">>({
  machine_id: id, session_id: id, turn: positive,
});

export function decodeSessionStream(frame: Record<string, unknown>) {
  const type = frame.type;
  switch (type) {
    case "session_rollover":
      return isRollover(frame) ? { type, event: frame } as const : undefined;
    case "items": {
      if (!isItemBatch(frame)) return;
      if (frame.from_seq !== undefined && frame.to_seq !== undefined && frame.from_seq > frame.to_seq) return;
      const event: ItemsEvent = decodedPage<ItemBatch>(frame);
      return { type, machineID: frame.machine_id, sessionID: frame.session_id, event } as const;
    }
    case "revs": {
      if (!id(frame.machine_id) || !record(frame.revs)) return;
      const entries = Object.entries(frame.revs).filter((entry): entry is [string, number] => sequence(entry[1]));
      return { type, machineID: frame.machine_id, revs: Object.fromEntries(entries) } as const;
    }
    case "text_patch": {
      if (!sessionAddress(frame)) return;
      const { machine_id: machineID, session_id: sessionID } = frame;
      if (!isTextPatch(frame)) return { type: "cancel_patch", machineID, sessionID } as const;
      return {
        type, machineID, sessionID, offset: frame.offset, text: frame.text, more: frame.more === true,
        anchor: liveAnchor(frame), phase: textPhase(frame),
      } as const;
    }
    case "delta":
      if (!sessionAddress(frame) || !string(frame.text)) return;
      return {
        type, machineID: frame.machine_id, sessionID: frame.session_id,
        text: frame.text, anchor: liveAnchor(frame), phase: textPhase(frame),
      } as const;
    case "watching":
      if (!sessionAddress(frame)) return;
      return { type, machineID: frame.machine_id, sessionID: frame.session_id } as const;
    case "turn.started":
    case "turn.ended":
      if (!isTurnBoundary(frame)) return;
      return {
        type, machineID: frame.machine_id, sessionID: frame.session_id, turn: frame.turn, input: inputPosition(frame),
      } as const;
  }
}

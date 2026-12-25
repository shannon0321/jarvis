import { isItemFragment } from "./item-upserts";
import { id, record, sequence, shape } from "./wire-guards";

export interface HubFrame extends Record<string, unknown> {
  type: string;
  event_seq?: number;
}

export const sessionAddress = shape<{ machine_id: string; session_id: string }>({ machine_id: id, session_id: id });

export function isHubFrame(value: unknown): value is HubFrame {
  return record(value) && id(value.type) && (value.event_seq === undefined || sequence(value.event_seq));
}

export function readSocketFrame(data: string): HubFrame | undefined {
  let value: unknown;
  try {
    value = JSON.parse(data);
  } catch {
    return;
  }
  if (isHubFrame(value)) return value;
}

export function itemFragment(frame: HubFrame) {
  if (sessionAddress(frame) && isItemFragment(frame.item_fragment)) {
    return { machineID: frame.machine_id, sessionID: frame.session_id, part: frame.item_fragment };
  }
}

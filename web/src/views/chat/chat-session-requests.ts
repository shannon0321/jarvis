import { pastHub, sessionPath } from "../../lib/api";
import { apiOp } from "../../lib/ops";

export function forkConversation(mid: string, sid: string, itemId: string) {
  return apiOp<{ session_id: string }>(`${sessionPath(mid, sid)}/fork`, { method: "POST", json: { at_item_id: itemId } });
}

export function interruptConversation(mid: string, sid: string) {
  return apiOp<{ state?: string; settled?: boolean }>(`${sessionPath(mid, sid)}/interrupt`, { method: "POST", timeout: pastHub(90_000) });
}

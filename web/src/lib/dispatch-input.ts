import { api, sessionPath } from "./api";
import type { Item } from "./types";

/** A task starts a fresh session. The deferred start records its first business input with the binding's ID. */
export async function firstDispatchInput(mid: string, sid: string): Promise<string | undefined> {
  try {
    const page = await api<{ items: Item[] }>(`${sessionPath(mid, sid)}/items?from_seq=1&through_seq=32&lazy_images=1`, {
      signal: AbortSignal.timeout(2000),
    });
    const input = page.items.find((item) => item.role === "user" && item.kind === "text" && item.client_msg_id?.startsWith("first-input-"));
    return input ? `input:${input.client_msg_id}` : undefined;
  } catch {
    // A session can predate deferred first input or have history on an offline computer.
    return undefined;
  }
}

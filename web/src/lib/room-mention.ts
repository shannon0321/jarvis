import { isHiddenSystemContext } from "./hidden-context";
import type { ContextRef } from "./links";

const roomURL = (id: string) => "/rooms/" + encodeURIComponent(id);

/** The shared chat is addressed by its public ID, never by its assistant's session. */
export function roomMention(id: string, title: string): ContextRef {
  // A group can share a title with a model-only context such as "Interjection".
  const label = isHiddenSystemContext({ title }) ? "@" + title : title;
  return { id, kind: "context", title: label, url: roomURL(id), text: "", attrs: { room_id: id } };
}

/** Only a matching address and ID make a quote a direct room link. */
export function roomOf(ref: { kind: string; url?: string; attrs?: Record<string, string> }): string | undefined {
  const id = ref.attrs?.room_id;
  return ref.kind === "context" && id?.startsWith("room_") && ref.url === roomURL(id) ? id : undefined;
}

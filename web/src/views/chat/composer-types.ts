import type { EditedImage } from "../../lib/image-edit";

export interface Attachment {
  id: string;
  name: string;
  mime: string;
  data: string; // base64
  url: string; // object URL for the preview
  /** Set once the picture has been through the image editor: its source, edits and history (lib/image-edit.ts), so
   *  its tile opens it where the editor stopped; freed with the picture (releaseAttachments). */
  edited?: EditedImage;
  /** Base64 bytes of an edited picture's unedited blob source, used to mint a fresh source URL on remount. */
  editedSource?: { mime: string; data: string };
}

export interface Outgoing {
  deliveryMode?: "steer";
  text: string;
  images: { mime: string; data: string; name?: string }[];
  /** Files sent with a room message or a new Agent's first input. Ordinary chat files are already in the serialized text. */
  localFiles?: File[];
  /** A real Quote action, not typed Markdown, a comment or an edit's restored quote (#10346): keep an earlier reader's
   *  place; already at the end, the send follows as usual. UI-only, never part of the hub's wire body. */
  quoteReply?: boolean;
  /** An edit of the last message, sent after its rewind (#4605): the old prompt, which Claude may have put back in its
   *  box, cleared exactly before typing. A refusal leaves the edit in the box unsent, not as a failed bubble. */
  edit?: { clearDraft: string };
}

/** The box is editing the last message (#4503; ChatView.editLastMessage). */
export interface EditingLast {
  /** Runs before the edit is sent: the rewind to before the old message. False: it did not happen, the edit stays.
   *  `clearDraft`: the old prompt the send asks the node to clear from Claude's box (#4605). */
  commit: () => Promise<boolean | { clearDraft: string }>;
  /** The edit was cancelled, or the box moved on to other words. */
  cancel: () => void;
}

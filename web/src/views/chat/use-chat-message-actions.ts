import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { sendDraft } from "../../lib/drafts";
import { EDIT_SEND_SETTLE_MS } from "../../lib/edit-last-key";
import { openForward, type ForwardChat, type ForwardPick } from "../../lib/forward";
import { harnessCapabilities } from "../../lib/harness-capabilities";
import type { MessagePick } from "../../lib/message-pick";
import { lastEditablePrompt, lastPrompt, rewindBlock, rewindDone, rewindSession, rewindTarget, type RewindRestore } from "../../lib/rewind";
import { navigate } from "../../lib/router";
import { getSession, getState, refresh } from "../../lib/store";
import { namedPictures } from "../../lib/turn-images";
import type { Item, Session } from "../../lib/types";
import { toast } from "../../ui/atoms";
import { liveValue, type ChatActions } from "./chat-actions";
import { forkConversation } from "./chat-session-requests";
import type { Transcript } from "./useTranscript";

/** "Start a new session": the node copies the conversation up to this reply's turn into a new one, which opens here. */
async function forkAt(mid: string, sid: string, itemId: string) {
  try {
    const r = await forkConversation(mid, sid, itemId);
    await refresh();
    navigate({ name: "session", mid, sid: r.session_id });
    toast(t("chat-chatview.forked"), "ok");
  } catch (e) {
    toast(t("chat-chatview.fork_failed", { error: errorText(e) }), "error");
  }
}

/** "Rewind to here": the node drives Claude's /rewind to before the message; the message then goes back into the composer.
 *  `declared`: the session's node declares rewind (a runtime's session or a Codex thread, #6294), which goes back by itself:
 *  there is no Claude input box on the computer to have kept the message. */
async function rewindTo(mid: string, sid: string, draftKey: string, items: Item[], messageId: string, text: string, restore: RewindRestore, declared: boolean) {
  const target = rewindTarget(items, messageId);
  if (!target) throw new Error(t("rewind.no_text"));
  const res = await rewindSession(mid, sid, target, restore);
  const done = rewindDone(res, restore);
  toast(done.text, done.tone);
  if (res.input_cleared) sendDraft(draftKey, { type: "replace", text });
  else if (!declared) toast(t("rewind.input_kept"), "info");
}
type ActionOptions = {
  mid: string;
  sid: string;
  isMain: boolean;
  session?: Session;
  archived?: Session | null;
  title: string;
  personaName: string;
  canCompose: boolean;
  noRow: boolean;
  working: boolean;
  tr: Pick<Transcript, "items" | "loading" | "error">;
  items: React.RefObject<Item[]>;
};

export function useChatMessageActions({
  mid, sid, isMain, session, archived: archivedHere, title, personaName, canCompose, noRow, working, tr, items,
}: ActionOptions) {
  const draftKey = `${mid}/${sid}`;
  const capabilities = session && harnessCapabilities(session);
  const canFork = !isMain && session?.can_fork === true && capabilities?.supports_fork === true;
  // "Rewind to here": offered on your messages of a session in a terminal; off with a reason while it cannot. Live
  // (chat-actions.ts): it changes with every turn, and in `actions` it would render every message's actions again.
  const rewindOff = rewindBlock(session, working);
  const [rewindLive] = useState(() => liveValue(rewindOff));
  useLayoutEffect(() => rewindLive.set(rewindOff), [rewindLive, rewindOff]);
  const canRewind = canCompose && !isMain;
  // Legacy terminals retain both choices. Native rewind needs explicit file-restoration support.
  const rewindCode = capabilities?.supports_rewind_code === true;
  const rewindDeclared = session?.capabilities?.rewind === true;
  // Edit last message and ↑ in an empty box, Slack's way: ↑, Esc twice or the safeguards card's button put
  // the last prompt in the box with an "Editing" bar, and the conversation-only rewind to before it runs when the edit is
  // sent (commitEdit), so starting or cancelling an edit changes nothing on the computer. One edit, of this conversation:
  // another one shown is not editing. `editingLast`: that rewind is running (the composer read-only).
  const [editingLast, setEditingLast] = useState(false);
  const editLastBusy = useRef(false);
  const latest = useRef(tr.items);
  latest.current = tr.items;
  const [editTarget, setEditTarget] = useState<{ key: string; id: string } | null>(null);
  const editing = editTarget?.key === draftKey ? editTarget : null;
  const editNow = useRef(editing);
  editNow.current = editing;
  const editLastMessage = useCallback(() => {
    if (editLastBusy.current || !canRewind || rewindLive.get() || noRow || tr.loading || tr.error) return;
    const last = lastEditablePrompt(latest.current);
    if (!last) return;
    setEditTarget({ key: draftKey, id: last.id });
    sendDraft(draftKey, { type: "replace", text: last.raw, edit: true });
  }, [canRewind, rewindLive, noRow, tr.loading, tr.error, draftKey]);
  const commitEdit = useCallback(async (): Promise<boolean | { clearDraft: string }> => {
    const target = editNow.current;
    if (!target) return true;
    if (editLastBusy.current) return false;
    // another message came after it: rewinding to before the old one would take that one too
    if (lastPrompt(latest.current)?.id !== target.id) {
      setEditTarget(null);
      toast(t("rewind.edit_ended"), "info");
      return false;
    }
    const block = rewindLive.get();
    if (block) {
      toast(t("rewind.edit_wait", { reason: block }), "error");
      return false;
    }
    const at = rewindTarget(latest.current, target.id);
    if (!at) {
      setEditTarget(null);
      toast(t("rewind.no_text"), "error");
      return false;
    }
    editLastBusy.current = true;
    setEditingLast(true);
    try {
      const res = await rewindSession(mid, sid, at, "conversation");
      setEditTarget((cur) => (cur === target ? null : cur));
      // Claude puts the old prompt back into its box a moment after the rewind answers, even when the node saw it empty
      //: wait for that, then the send clears exactly that prompt before typing (refused otherwise, kept in the box)
      await new Promise((r) => setTimeout(r, EDIT_SEND_SETTLE_MS));
      return { clearDraft: res.prompt || at.prompt };
    } catch (e) {
      toast(errorText(e), "error");
      return false;
    } finally {
      editLastBusy.current = false;
      setEditingLast(false);
    }
  }, [mid, sid, rewindLive]);
  // The last message changed while editing (one from the phone, a rewind from the menu): the words stay as a new message.
  const lastPromptId = useMemo(() => lastPrompt(tr.items)?.id, [tr.items]);
  useEffect(() => {
    if (!editing || editingLast || tr.loading || !tr.items.length || lastPromptId === editing.id) return;
    setEditTarget(null);
    toast(t("rewind.edit_ended"), "info");
  }, [editing, editingLast, tr.loading, tr.items.length, lastPromptId]);
  const editProp = useMemo(() => (editing ? { commit: commitEdit, cancel: () => setEditTarget(null) } : undefined), [editing, commitEdit]);
  const editableLast = useMemo(() => lastEditablePrompt(tr.items), [tr.items]);
  const onEditLastMessage = canRewind && !rewindOff && !noRow && !tr.loading && !tr.error && !editingLast && editableLast ? editLastMessage : undefined;
  // the chat a forward comes from, read when Forward is picked (lib/forward.ts): a push does not draw every message again
  const forwardChat = useRef<{ session?: Session; title: string }>({ title });
  forwardChat.current = { session: session ?? archivedHere ?? undefined, title };
  const forwardFrom = useCallback(
    (): ForwardChat => ({ mid, sid, assistant: isMain, title: forwardChat.current.title, items: items.current, session: getSession(mid, sid) ?? forwardChat.current.session, machine: getState().machines.find((m) => m.id === mid)?.name }),
    [mid, sid, isMain],
  );
  // Forward to's Select messages… hands the chat its picks (lib/message-pick.ts): while it holds them, each
  // message with a Forward has a checkbox and the bar takes the composer's place (Picking.tsx, which comes with Forward
  // to); they are dropped on Cancel or once they went (every host keys a ChatView by its chat: a new chat starts afresh)
  const [picker, setPicker] = useState<MessagePick>();
  const endPick = useCallback(() => setPicker(undefined), []);
  const actions = useMemo<ChatActions>(
    () => ({
      draftKey,
      title,
      canCompose,
      // `now`: the message menu's Select messages, Forward to's chunk starts picking with it, showing nothing
      forward: (p: ForwardPick, now?: boolean) => openForward({ from: { chat: forwardFrom(), picks: [p] }, select: { first: p, start: setPicker }, now }),
      pick: picker,
      speaker: isMain ? personaName : "Agent",
      images: () => namedPictures(items.current),
      fork: canFork ? (itemId: string) => void forkAt(mid, sid, itemId) : undefined,
      assistant: isMain,
      rewind: canRewind ? { block: rewindLive, code: rewindCode, run: (messageId, text, restore) => rewindTo(mid, sid, draftKey, items.current, messageId, text, restore, rewindDeclared) } : undefined,
    }),
    [draftKey, title, canCompose, canFork, canRewind, rewindCode, rewindDeclared, rewindLive, mid, sid, isMain, personaName, forwardFrom, picker],
  );
  // the assistant works on any computer, so its @ menu offers workspaces too
  return { actions, picker, endPick, forwardFrom, editingLast, onEditLastMessage, editProp };
}

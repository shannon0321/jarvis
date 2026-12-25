import { useEffect, useRef, type KeyboardEvent, type RefObject } from "react";
import { escapeCancelsEdit, escapeCountsForEdit, upStartsEdit, type EditLastBox } from "../../lib/edit-last-key";
import { deleteInlineMentionOnKey } from "../../lib/inline-mentions";
import { enterSends, hasFinePointer } from "../../lib/viewport";
import type { ContextRef } from "../../lib/links";

type Key = KeyboardEvent<HTMLTextAreaElement>;

export function useComposerKeys({
  draftKey, disabled, working, loadingDraft, editingPrompt, editingLast, draft, contexts, input,
  busy, editBox, onEditLastMessage, cancelEdit, changeText, setCaret,
  pickerCommand, historyKey, menuKey, menuOpen, pill, fillSuggestion, blocked, nudgeBlocked, submit,
}: {
  draftKey: string;
  disabled?: boolean;
  working?: boolean;
  loadingDraft?: boolean;
  editingPrompt: boolean;
  editingLast: boolean;
  draft: string;
  contexts: ContextRef[];
  input: RefObject<HTMLTextAreaElement | null>;
  busy: (key: KeyboardEvent["nativeEvent"]) => boolean;
  editBox: () => EditLastBox;
  onEditLastMessage?: () => void;
  cancelEdit: () => void;
  changeText: (text: string, caret: number) => void;
  setCaret: (caret: number) => void;
  pickerCommand: (text: string) => boolean;
  historyKey: (e: Key) => boolean;
  menuKey: (e: Key) => boolean;
  menuOpen: boolean;
  pill: string | null;
  fillSuggestion: (text: string) => void;
  blocked: boolean;
  nudgeBlocked: (repeat: boolean) => void;
  submit: () => Promise<void>;
}) {
  const lastEscape = useRef<number | null>(null);
  useEffect(() => { lastEscape.current = null; }, [draftKey, working, disabled, onEditLastMessage]);

  const onKeyDown = (e: Key) => {
    const previousEscape = lastEscape.current;
    lastEscape.current = null;
    if (loadingDraft) {
      e.preventDefault();
      e.stopPropagation();
      return;
    }
    // also the Enter macOS Safari sends right after compositionend, which committed the candidate (lib/ime.ts)
    if (busy(e.nativeEvent)) {
      // the IME's own Escape (cancelling a candidate) must not reach ChatView's interrupt on the window
      if (e.key === "Escape") e.stopPropagation();
      return;
    }
    if ((e.key === "Backspace" || e.key === "Delete") && !e.metaKey && !e.ctrlKey && !e.altKey) {
      const deleted = deleteInlineMentionOnKey(contexts, draft, e.currentTarget.selectionStart, e.currentTarget.selectionEnd, e.key);
      if (deleted) {
        e.preventDefault();
        changeText(deleted.text, deleted.caret);
        setCaret(deleted.caret);
        requestAnimationFrame(() => input.current?.setSelectionRange(deleted.caret, deleted.caret));
        return;
      }
    }
    const send = !editingPrompt && enterSends(e, hasFinePointer());
    // Mod+Enter sends rather than choosing a slash/@ row; Mod+Alt/Shift falls through to the window unchanged.
    // `/model` or `/permissions` alone opens its picker, ahead of the slash palette's Enter, which would pick its row
    if (send && pickerCommand(draft)) {
      e.preventDefault();
      return;
    }
    // ↑ in an empty box edits the last message where Edit last message is on offer (#4503); else the history's
    if (e.key === "ArrowUp" && onEditLastMessage && upStartsEdit(e, editBox())) {
      e.preventDefault();
      onEditLastMessage();
      return;
    }
    if (historyKey(e) || menuKey(e)) return;
    if (escapeCancelsEdit(e, editingLast)) {
      e.preventDefault();
      e.stopPropagation();
      cancelEdit();
      return;
    }
    if (e.key === "Escape" && onEditLastMessage && escapeCountsForEdit(e, editBox())) {
      e.preventDefault();
      e.stopPropagation();
      const now = performance.now();
      if (previousEscape !== null && now - previousEscape <= 500) onEditLastMessage();
      else lastEscape.current = now;
      return;
    }
    if (e.key === "Tab" && pill) {
      e.preventDefault();
      fillSuggestion(pill);
      return;
    }
    // Alt+Enter, which sends on a desktop, never sends the half-typed "/com" or "@file" an open menu is completing:
    // the menu's rows take only a plain Enter, and Mod+Enter stays the explicit send
    if (send && menuOpen && e.altKey && !(e.ctrlKey || e.metaKey)) return;
    // a touch keyboard's return is a new line there; the send button sends (a hardware keyboard with a
    // trackpad, an iPad's, sends on Enter)
    if (send) {
      e.preventDefault();
      // any Enter while blocked says why (also an empty box or attachments only): submit() would do nothing
      if (blocked) nudgeBlocked(e.repeat);
      else void submit();
    }
  };
  return { onKeyDown, resetEscape: () => { lastEscape.current = null; } };
}

import { useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState } from "react";
import { credentialOwner } from "../../lib/api";
import { conversationDeletionScope, conversationKeyDeleted } from "../../lib/conversation-deleted";
import { storeDraft, storedDraft } from "../../lib/drafts";
import { editInlineMentions, inlineMentionAt, isInlineMention, isRoomAddress } from "../../lib/inline-mentions";
import { addContext, getContexts, replaceContexts, useContexts, type ContextRef } from "../../lib/links";
import { composerDraft, composerSelection, splitComposerDraft } from "../../lib/skill-mentions";

export type ComposerPrompt = {
  text: string;
  refs: ContextRef[];
  onChange: (text: string, refs: ContextRef[]) => void;
  label: string;
};

export type ComposerDraftScope = {
  key: string;
  canWrite: () => boolean;
  isOpen: () => boolean;
  showsDraft: () => boolean;
};

export function useComposerDraftScope(key: string, editingPrompt: boolean): ComposerDraftScope {
  const owner = credentialOwner();
  const deletionScope = conversationDeletionScope();
  const active = useRef<{ scope: ComposerDraftScope; editingPrompt: boolean } | null>(null);
  const scope = useMemo<ComposerDraftScope>(() => {
    const canWrite = () => credentialOwner() === owner && conversationDeletionScope() === deletionScope && !conversationKeyDeleted(key);
    const lease = {
      key, canWrite,
      isOpen: () => active.current?.scope === lease,
      // Undo and failed sends can restore to the same draft after the owner returns to it.
      showsDraft: () => active.current?.scope.key === key && !active.current.editingPrompt && canWrite(),
    };
    return lease;
  }, [key, owner, deletionScope, editingPrompt]);
  useLayoutEffect(() => {
    active.current = { scope, editingPrompt };
    return () => { active.current = null; };
  }, [scope, editingPrompt]);
  return scope;
}

export function useComposerDraft({
  scope, editor, carryDraft, hasImages, openImages,
}: {
  scope: ComposerDraftScope;
  editor?: ComposerPrompt;
  carryDraft?: boolean;
  hasImages: () => boolean;
  openImages: (from?: string) => void;
}) {
  const { key } = scope;
  const editingPrompt = Boolean(editor);
  const contexts = useContexts(key);
  const [text, renderText] = useState(() => editingPrompt ? "" : splitComposerDraft(storedDraft(key)).text);
  const current = useRef(text);
  const written = useRef("");
  const pending = useRef<{ scope: ComposerDraftScope; timer: ReturnType<typeof setTimeout> } | null>(null);
  const replaceText = (value: string) => {
    current.current = value;
    renderText(value);
  };
  const flush = useCallback(() => {
    const save = pending.current;
    if (!save) return;
    pending.current = null;
    clearTimeout(save.timer);
    if (!save.scope.canWrite()) return;
    const serialized = composerDraft(getContexts(save.scope.key), current.current);
    if (serialized === written.current) return;
    storeDraft(save.scope.key, serialized);
    written.current = serialized;
  }, []);
  const schedule = () => {
    if (pending.current) clearTimeout(pending.current.timer);
    pending.current = { scope, timer: setTimeout(flush, 250) };
  };
  const setText = (value: string) => {
    replaceText(value);
    schedule();
  };
  const setSerialized = (serialized: string) => {
    const split = splitComposerDraft(serialized);
    replaceContexts(key, composerSelection, split.refs);
    setText(split.text);
  };
  const clear = () => {
    setText("");
    flush();
  };
  const changeText = (value: string, caret?: number, inserted?: ContextRef) => {
    const refs = editInlineMentions(editor?.refs ?? getContexts(key), editor?.text ?? current.current, value, caret);
    const next = inserted ? [...refs.filter((ref) => ref.id !== inserted.id), inserted] : refs;
    if (editor) editor.onChange(value, next);
    else {
      replaceContexts(key, isInlineMention, next.filter(isInlineMention));
      if (inserted && !isInlineMention(inserted)) addContext(key, inserted);
      setText(value);
    }
  };

  const previous = useRef<ComposerDraftScope | null>(null);
  useLayoutEffect(() => {
    const from = previous.current;
    previous.current = editingPrompt ? null : scope;
    if (editingPrompt) return;
    const carry = from && from.key !== key && from.canWrite() && scope.canWrite() &&
      carryDraft && (current.current || hasImages());
    if (carry) {
      written.current = composerDraft(getContexts(from.key), current.current);
      storeDraft(key, written.current);
      replaceContexts(key, composerSelection, splitComposerDraft(written.current).refs);
      replaceContexts(from.key, composerSelection, []);
      storeDraft(from.key, "");
      openImages(from.key);
    } else {
      written.current = storedDraft(key);
      const saved = splitComposerDraft(written.current);
      // Retain local selections when returning to a room draft. Shared draft text is compatible with older tabs.
      const addresses = getContexts(key).filter((ref) => isRoomAddress(ref) && inlineMentionAt(ref, saved.text));
      replaceContexts(key, composerSelection, [...saved.refs, ...addresses]);
      replaceText(saved.text);
      openImages();
    }
    return flush;
  }, [scope, flush]);

  useEffect(() => {
    // The context tray can add or remove a selection without changing the draft's text.
    if (!editingPrompt && composerDraft(getContexts(key), current.current) !== written.current) schedule();
  }, [contexts, scope]);

  // A chat has one draft: what another tab types in it, sends or clears shows here too, unless this box has keys unsaved.
  useEffect(() => {
    if (editingPrompt) return;
    const follow = (e: StorageEvent) => {
      if (e.key !== `draft:${key}` || e.newValue === null || pending.current || !scope.canWrite()) return;
      const next = storedDraft(key);
      if (next === written.current) return;
      written.current = next;
      const saved = splitComposerDraft(next);
      replaceContexts(key, composerSelection, saved.refs);
      replaceText(saved.text);
    };
    addEventListener("storage", follow);
    return () => removeEventListener("storage", follow);
  }, [scope]);

  useEffect(() => {
    const flushOnHidden = () => {
      if (document.visibilityState === "hidden") flush();
    };
    addEventListener("pagehide", flush);
    document.addEventListener("visibilitychange", flushOnHidden);
    return () => {
      removeEventListener("pagehide", flush);
      document.removeEventListener("visibilitychange", flushOnHidden);
    };
  }, [flush]);

  return {
    text: editor?.text ?? text,
    contexts: editor?.refs ?? contexts,
    readText: () => editor?.text ?? current.current,
    setText, setSerialized, changeText, clear,
  };
}

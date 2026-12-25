import { useLayoutEffect, useRef, type RefObject } from "react";
import { restoreFiles, splitFileTags, withFiles } from "../../lib/composer-files";
import { addQuote, getQuotes, onDraftEvent, parseQuotes, replaceNeedsConfirm, setQuotes, splitQuotes, storeDraft, withQuoteBlock, type DraftEvent } from "../../lib/drafts";
import { getContexts, replaceContexts } from "../../lib/links";
import { shiftInlineMentions } from "../../lib/inline-mentions";
import { composerDraft, composerSelection, joinComposerDrafts, splitComposerDraft } from "../../lib/skill-mentions";
import { toast } from "../../ui/atoms";
import { t } from "../../i18n";
import type { EditingLast } from "./composer-types";
import type { ComposerDraftScope } from "./use-composer-draft";

export function useComposerDraftEvents({
  scope, enabled, canTake, editingLast, input, readText, setSerialized, addImage, onReplace,
}: {
  scope: ComposerDraftScope;
  enabled: boolean;
  canTake: boolean;
  editingLast?: EditingLast;
  input: RefObject<HTMLTextAreaElement | null>;
  readText: () => string;
  setSerialized: (text: string) => void;
  addImage: (event: Extract<DraftEvent, { type: "image" }>) => boolean;
  onReplace: (caret: number) => void;
}) {
  const latestEdit = useRef(editingLast);
  const onEvent = (e: DraftEvent) => {
    const { key } = scope;
    if (!scope.canWrite()) return;
    if (e.type === "unsent") {
      setSerialized(joinComposerDrafts(e.text, composerDraft(getContexts(key), readText())));
      return;
    }
    if (!canTake) return;
    if (e.type === "image") {
      if (addImage(e)) input.current?.focus({ preventScroll: true });
      return;
    }
    const focus = (caret?: number) => requestAnimationFrame(() => {
      if (!scope.showsDraft()) return;
      input.current?.focus({ preventScroll: true });
      if (caret !== undefined) input.current?.setSelectionRange(caret, caret);
    });
    if (e.type === "quote") {
      addQuote(key, { text: e.text.trim(), from: e.from, ts: e.ts, task: e.task }, false);
      focus();
      return;
    }
    const previousText = readText();
    const selection = getContexts(key);
    const current = composerDraft(selection, previousText);
    if (e.type === "append") {
      const next = joinComposerDrafts(current, e.text);
      setSerialized(next);
      const caret = splitComposerDraft(next).text.length;
      onReplace(caret);
      focus(caret);
      return;
    }

    if (!e.edit) editingLast?.cancel();
    const sent = splitFileTags(e.text);
    const selected = splitComposerDraft(withFiles(sent.text, restoreFiles(key, sent.files)));
    const quoteBlock = splitQuotes(selected.text);
    const quotes = quoteBlock ? parseQuotes(quoteBlock.quotes) : [];
    const next = quoteBlock?.rest ?? selected.text;
    const previousQuotes = getQuotes(key).list;
    const dropsQuotes = previousQuotes.length > 0 && withQuoteBlock(previousQuotes, "") !== withQuoteBlock(quotes, "");
    if (replaceNeedsConfirm(previousText, next) || dropsQuotes || selection.some(composerSelection)) {
      const caret = input.current?.selectionStart ?? previousText.length;
      toast(t("chat-composer.replaced"), "ok", {
        label: t("chat-composer.undo"),
        run: () => {
          if (!scope.canWrite()) return;
          setQuotes(key, previousQuotes);
          if (!scope.showsDraft()) {
            replaceContexts(key, composerSelection, splitComposerDraft(current).refs);
            storeDraft(key, current);
            return;
          }
          if (e.edit) latestEdit.current?.cancel();
          setSerialized(current);
          onReplace(caret);
          focus(caret);
        },
      });
    }
    setQuotes(key, quotes);
    const offset = quoteBlock ? selected.text.lastIndexOf(next) : 0;
    setSerialized(composerDraft(shiftInlineMentions(selected.refs, -offset), next));
    onReplace(next.length);
    focus(next.length);
  };
  const listener = useRef(onEvent);
  useLayoutEffect(() => {
    latestEdit.current = editingLast;
    listener.current = onEvent;
  });
  useLayoutEffect(() => {
    if (enabled) return onDraftEvent(scope.key, (event) => listener.current(event));
  }, [scope, enabled]);
}

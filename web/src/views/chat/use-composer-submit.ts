import { useEffect, useMemo, useRef, useState, type RefObject } from "react";
import { releaseAttachments } from "../../lib/attachments";
import { addFiles, filesBusy, getComposerFiles, restoreFiles, takeLocalFiles, takeReadyFiles, withFiles } from "../../lib/composer-files";
import { getQuotes, sendDraft, setQuotes, withQuoteBlock } from "../../lib/drafts";
import { messageMentionRefs, shiftInlineMentions } from "../../lib/inline-mentions";
import { addContext, getContexts, removeContext, withContexts } from "../../lib/links";
import { composerDraft, composerSelection } from "../../lib/skill-mentions";
import { hasFinePointer } from "../../lib/viewport";
import { toast } from "../../ui/atoms";
import { t } from "../../i18n";
import type { Attachment, EditingLast, Outgoing } from "./composer-types";
import type { ComposerDraftScope } from "./use-composer-draft";

export function useComposerSubmit({
  scope, disabled, blocked, editingLast, suggestion, working, deferred, machineId, steerWhileBusy,
  readText, clearText, pickerCommand, hasImages, reading, takeImages, restoreImages, input, box, onSend, record,
}: {
  scope: ComposerDraftScope;
  disabled: boolean;
  blocked: boolean;
  editingLast?: EditingLast;
  suggestion?: string;
  working?: boolean;
  deferred: boolean;
  machineId?: string;
  steerWhileBusy?: boolean;
  readText: () => string;
  clearText: () => void;
  pickerCommand: (text: string) => boolean;
  hasImages: () => boolean;
  reading: () => boolean;
  takeImages: () => Attachment[];
  restoreImages: (images: Attachment[]) => void;
  input: RefObject<HTMLTextAreaElement | null>;
  box: RefObject<HTMLDivElement | null>;
  onSend: (out: Outgoing) => Promise<boolean>;
  record: (text: string) => void;
}) {
  const rewind = useMemo(() => ({ pending: false }), [scope]);
  const [spent, setSpent] = useState<string | null>(null);
  const spentNow = useRef<string | null>(null);
  const spend = (value: string | null) => {
    spentNow.current = value;
    setSpent(value);
  };
  useEffect(() => { spend(null); }, [scope]);
  useEffect(() => { if (working) spend(null); }, [working]);

  const submit = async (suggested?: string) => {
    const { key } = scope;
    if (!scope.isOpen() || !scope.canWrite() || disabled || blocked || rewind.pending) return;
    const text = suggested ?? readText();
    if (pickerCommand(text)) return;
    if (filesBusy(key) || reading()) {
      toast(t("chat-composer.files_uploading"));
      return;
    }
    const selected = getContexts(key);
    const refs = messageMentionRefs(selected, text);
    const quotes = getQuotes(key).list;
    const hasFiles = getComposerFiles(key).some((f) => f.file || f.state === "local");
    if (!text.trim() && !hasImages() && !hasFiles && !refs.length && !quotes.length) return;
    if (suggested !== undefined && suggested === spentNow.current) return;
    if (suggestion) spend(suggestion);

    let committed: Outgoing["edit"];
    if (editingLast) {
      // Each edit can request one rewind while that rewind is pending.
      rewind.pending = true;
      try {
        const done = await editingLast.commit();
        if (!done || !scope.canWrite() || !scope.isOpen()) return;
        if (typeof done === "object") committed = done;
      } finally {
        rewind.pending = false;
      }
    }

    // An accepted draft is cleared immediately so the next draft can be typed while the outbox works.
    const images = takeImages();
    const files = takeReadyFiles(key);
    const localFiles = deferred ? takeLocalFiles(key) : [];
    selected.forEach((ref) => removeContext(key, ref.id));
    setQuotes(key, []);
    clearText();
    const focused = document.activeElement;
    if (hasFinePointer() && (!focused || focused === document.body || box.current?.contains(focused))) {
      input.current?.focus({ preventScroll: true });
    }

    const said = !text.trim() && !images.length && (files.length || localFiles.length) ? t("chat-composer.see_files") : text;
    const quoted = withQuoteBlock(quotes, said);
    const body = withFiles(quoted, files);
    const wireRefs = shiftInlineMentions(refs, quoted.trimStart().length - said.length);
    const quoteReply = !editingLast && quotes.some((quote) => !quote.comment);
    const outgoing: Outgoing = {
      text: withContexts(wireRefs, body, images.length > 0),
      ...(steerWhileBusy && !committed && !said.startsWith("/") ? { deliveryMode: "steer" } : {}),
      images: images.map(({ mime, data, name }) => ({ mime, data, ...(deferred ? { name } : {}) })),
      ...(localFiles.length ? { localFiles } : {}),
      ...(quoteReply ? { quoteReply: true } : {}),
      ...(committed ? { edit: committed } : {}),
    };
    // Only an explicit false from onSend says that the message can be restored and submitted again.
    let restore = false;
    try {
      const sent = await onSend(outgoing);
      if (!scope.canWrite()) return;
      const serialized = composerDraft(refs, text);
      if (sent) {
        record(serialized);
        return;
      }
      restore = true;
      restoreImages(images);
      if (serialized) sendDraft(key, { type: "unsent", text: serialized });
      refs.filter((r) => !composerSelection(r)).forEach((r) => addContext(key, r));
      const overflow = restoreFiles(key, files);
      if (localFiles.length && machineId) addFiles(key, machineId, localFiles, true);
      if (overflow.length) sendDraft(key, { type: "unsent", text: withFiles("", overflow) });
      if (quotes.length && !getQuotes(key).list.length) setQuotes(key, quotes);
    } finally {
      if (!restore) releaseAttachments(images);
    }
  };
  return { submit, spent };
}

import { useEffect, useEffectEvent, useLayoutEffect, useRef, useState } from "react";
import { errorText } from "../../lib/api";
import { base64File, pickAttachment, releaseAttachments, type LocalAttachment } from "../../lib/attachments";
import { storedValue, storeValue } from "../../lib/compatibility";
import { withContexts } from "../../lib/context-xml";
import { safeDraftRemove, safeDraftWrite, type DraftImage } from "../../lib/drafts";
import { MAX_PICTURE_SOURCE } from "../../lib/image-limits";
import type { ContextRef } from "../../lib/links";
import { presetPrompt, type NewAgentPreset } from "../../lib/new-agent";
import { toast } from "../../ui/atoms";
import { projectDocumentText, type ProjectDocumentSnapshot } from "../NewAgentProjectDocument";

const DRAFT_KEY = "draft:new-agent";

function pickFiles(files: Iterable<File | DraftImage>, maxBytes?: number) {
  const picked: LocalAttachment[] = [];
  for (const source of files) {
    try {
      const file = "data" in source ? base64File(source.name, source.mime, source.data) : source;
      picked.push(pickAttachment(file, maxBytes));
    }
    catch (error) { toast(errorText(error), "error"); }
  }
  return picked;
}

type AttachedDocument = { snapshot: ProjectDocumentSnapshot; owner: string; manager: string };

export function useNewAgentDraft(open: boolean, preset?: NewAgentPreset | null) {
  const [prompt, setPrompt] = useState(() => storedValue(DRAFT_KEY) ?? "");
  const [forwards, setForwards] = useState<ContextRef[]>([]);
  const [projectDocument, setProjectDocument] = useState<AttachedDocument | null>(null);
  const [attachments, setAttachments] = useState<LocalAttachment[]>([]);
  const attachmentsRef = useRef(attachments);
  attachmentsRef.current = attachments;

  const appendFiles = (picked: LocalAttachment[]) => setAttachments((current) => [...current, ...picked]);
  const applyPreset = useEffectEvent((initial: NewAgentPreset) => {
    if (initial.prompt) setPrompt((draft) => presetPrompt(initial.prompt, draft));
    if (initial.forwards?.length) setForwards(initial.forwards);
    if (initial.images?.length) appendFiles(pickFiles(initial.images));
  });

  useEffect(() => {
    if (open && preset) applyPreset(preset);
    if (!open) setForwards([]);
  }, [open, preset]);

  useLayoutEffect(() => {
    if (!open) setProjectDocument(null);
  }, [open]);

  useEffect(() => {
    if (prompt) safeDraftWrite(DRAFT_KEY, () => storeValue(DRAFT_KEY, prompt));
    else safeDraftRemove(DRAFT_KEY);
  }, [prompt]);
  useEffect(() => () => releaseAttachments(attachmentsRef.current), []);

  const clear = () => {
    releaseAttachments(attachmentsRef.current);
    attachmentsRef.current = [];
    setAttachments([]);
    setPrompt("");
    setForwards([]);
  };

  return {
    prompt, setPrompt, forwards, attachments, projectDocument, clear,
    addFiles: (files: FileList) => appendFiles(pickFiles(Array.from(files), MAX_PICTURE_SOURCE)),
    removeAttachment: (id: string) => {
      releaseAttachments(attachments.filter((attachment) => attachment.id === id));
      setAttachments((current) => current.filter((attachment) => attachment.id !== id));
    },
    removeForwards: () => setForwards([]),
    attachDocument: (document: AttachedDocument) => setProjectDocument((current) => current ?? document),
    removeDocument: () => setProjectDocument(null),
  };
}

export function launchDraft({ forwards, prompt, attachments, projectDocument }: Pick<ReturnType<typeof useNewAgentDraft>,
  "forwards" | "prompt" | "attachments" | "projectDocument">) {
  const text = forwards.length ? withContexts(forwards, prompt, attachments.some((file) => file.mime.startsWith("image/"))) : prompt.trim();
  const document = projectDocument?.snapshot;
  // The launch owns its preview URLs, independently of the editable draft's lifetime.
  const previews = attachments.map((file) => ({ ...file, url: file.url ? URL.createObjectURL(file.file) : undefined }));
  return {
    text: document ? [text, projectDocumentText(document)].filter(Boolean).join("\n\n") : text,
    nameHint: document ? `${document.project}/${document.document} r${document.revision}` : undefined,
    attachments: previews,
  };
}

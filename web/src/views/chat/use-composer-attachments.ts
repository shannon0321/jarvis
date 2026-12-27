import { useLayoutEffect, useMemo, useRef, useState } from "react";
import { fileTooLarge } from "../../lib/attachment-limits";
import { base64File, releaseAttachments } from "../../lib/attachments";
import { addFiles as addComposerFiles, MAX_FILES, useComposerFiles } from "../../lib/composer-files";
import { storeDraftImages, storedDraftImages, type DraftEvent, type DraftImage, type StoredDraftImage } from "../../lib/drafts";
import { uuid } from "../../lib/format";
import type { EditedImage } from "../../lib/image-edit";
import { imageLimitsFor, pictureRoom } from "../../lib/image-limits";
import { toast } from "../../ui/atoms";
import { t } from "../../i18n";
import type { Attachment } from "./composer-types";
import type { ComposerDraftScope } from "./use-composer-draft";

function imageURL(img: DraftImage | NonNullable<Attachment["editedSource"]>) {
  return URL.createObjectURL(base64File("", img.mime, img.data));
}

function restoreImage({ id = uuid(), name, mime, data, edited, editedSource }: StoredDraftImage): Attachment {
  const source = edited?.source.startsWith("blob:") && editedSource ? imageURL(editedSource) : edited?.source;
  return {
    id, name, mime, data, url: imageURL({ mime, data }),
    ...(edited && source ? { edited: { ...edited, source } } : {}),
    ...(editedSource ? { editedSource } : {}),
  };
}

export function useComposerAttachments({
  scope, agent, machineId, deferred, disabled,
}: {
  scope: ComposerDraftScope;
  agent?: string;
  machineId?: string;
  deferred?: { images: DraftImage[] };
  disabled: boolean;
}) {
  const { key } = scope;
  const [images, renderImages] = useState<Attachment[]>([]);
  const current = useRef(images);
  const [editingId, setEditing] = useState<string | null>(null);
  const files = useComposerFiles(key);
  const uploading = files.some((f) => f.state === "waiting" || f.state === "uploading");
  const filesReady = files.some((f) => f.file || f.state === "local");
  const intake = useMemo(() => ({ reading: 0, adding: 0, spill: null as { count: File[]; bytes: File[] } | null }), [scope]);

  const show = (list: Attachment[]) => {
    current.current = list;
    renderImages(list);
  };
  const persist = (list: Attachment[]) => {
    if (deferred) deferred.images = list.map(({ name, mime, data }) => ({ name, mime, data }));
    storeDraftImages(key, list.map(({ url: _url, ...saved }) => saved));
  };
  const put = (list: Attachment[]) => {
    show(list);
    if (scope.canWrite()) persist(list);
  };
  const open = (from?: string) => {
    setEditing(null);
    if (from) {
      if (current.current.length) {
        persist(current.current);
        storeDraftImages(from, []);
      }
      return;
    }
    releaseAttachments(current.current);
    const saved = storedDraftImages(key);
    const restored = (saved.length ? saved : deferred?.images ?? []).map(restoreImage);
    show(restored);
    if (restored.length && !saved.length && scope.canWrite()) persist(restored);
  };
  useLayoutEffect(() => () => {
    releaseAttachments(current.current);
    current.current = [];
  }, []);

  const limits = () => imageLimitsFor(agent);
  // The draft can be off the screen by the time a picture is read or a send is refused.
  const held = () => scope.showsDraft() ? current.current : storedDraftImages(key);
  const add = (added: Attachment[], front = false) => {
    if (scope.showsDraft()) return put(front ? [...added, ...current.current] : [...current.current, ...added]);
    const saved = added.map(({ url: _url, ...image }) => image);
    if (scope.canWrite()) storeDraftImages(key, front ? [...saved, ...held()] : [...held(), ...saved]);
    releaseAttachments(added);
  };
  const roomForImage = (size: number) => pictureRoom([
    ...held().map((a) => a.data.length),
    ...Array<number>(intake.reading).fill(0),
  ], size, limits());

  const addDocuments = (mid: string, files: File[]) => {
    const r = addComposerFiles(key, mid, files, Boolean(deferred));
    if (r.tooMany) toast(t("chat-composer.too_many_files", { max: MAX_FILES }), "error");
    if (r.tooBig.length) toast(fileTooLarge(), "error");
    return files.length - r.tooMany - r.tooBig.length;
  };

  // Pictures beyond a message's limits can go to the session's computer as files.
  const spillImages = (files: File[], why: "count" | "bytes") => {
    if (!files.length || !scope.canWrite()) return;
    if (!machineId) {
      toast(why === "count" ? t("chat-composer.too_many_images", { max: limits().per_message }) : t("chat-composer.images_too_large"), "error");
      return;
    }
    const went = addDocuments(machineId, files);
    if (went > 0) toast(why === "count" ? t("chat-composer.images_as_files", { max: limits().per_message, count: went }) : t("chat-composer.images_bytes_as_files", { count: went }));
  };
  const addImage = ({ image, edited }: Extract<DraftEvent, { type: "image" }>) => {
    const room = roomForImage(image.data.length);
    if (room === "ok") {
      add([{ ...image, id: uuid(), url: imageURL(image), ...(edited ? { edited } : {}) }]);
      return true;
    }
    // Coalesce forwarded images that arrive together into one notice per limit.
    if (!intake.spill) {
      const batch = { count: [] as File[], bytes: [] as File[] };
      intake.spill = batch;
      queueMicrotask(() => {
        intake.spill = null;
        spillImages(batch.count, "count");
        spillImages(batch.bytes, "bytes");
      });
    }
    intake.spill[room].push(base64File(image.name, image.mime, image.data));
    return false;
  };

  const readFiles = async (files: File[], pasted: boolean) => {
    if (pasted && files.length > 1) {
      const scale = await import("../../lib/image-scale").catch(() => undefined);
      if (scale) files = await scale.uniquePastePictures(files);
      if (!scope.canWrite()) return;
    }
    const spill = { count: [] as File[], bytes: [] as File[] };
    const others: File[] = [];
    for (const f of files) {
      if (!f.type.startsWith("image/")) {
        if (machineId) others.push(f);
        else toast(t("chat-composer.images_only"), "error");
        continue;
      }
      if (roomForImage(0) === "count") {
        spill.count.push(f);
        continue;
      }
      intake.reading++;
      let a: Attachment | null = null;
      try {
        const { pictureAttachment } = await import("../../lib/image-scale");
        a = await pictureAttachment(f, limits());
      } catch {
        // the code that reads it did not load: it goes as one the browser cannot read, below
      } finally {
        intake.reading--;
      }
      if (!scope.canWrite()) {
        if (a) releaseAttachments([a]);
        return;
      }
      if (!a) {
        if (machineId) others.push(f);
        else toast(t("chat-composer.image_unreadable", { name: f.name }), "error");
        continue;
      }
      const room = roomForImage(a.data.length);
      if (room === "ok") add([a]);
      else {
        releaseAttachments([a]);
        spill[room].push(f);
      }
    }
    spillImages(spill.count, "count");
    spillImages(spill.bytes, "bytes");
    if (machineId && others.length && scope.canWrite()) addDocuments(machineId, others);
  };

  const addFiles = async (picked: FileList | File[], pasted = false) => {
    if (disabled || !scope.canWrite()) return;
    intake.adding++;
    try {
      await readFiles(Array.from(picked), pasted);
    } finally {
      intake.adding--;
    }
  };

  const removeImage = (id: string) => {
    const removed = current.current.find((a) => a.id === id);
    if (!removed) return;
    releaseAttachments([removed]);
    put(current.current.filter((a) => a.id !== id));
  };
  const editing = images.find((a) => a.id === editingId);
  const finishEdit = (img: DraftImage, state: Omit<EditedImage, "source">) => {
    setEditing(null);
    if (!editing || !scope.isOpen() || !scope.canWrite() || !current.current.includes(editing)) return;
    const source = editing.edited?.source ?? editing.url;
    const editedSource = editing.editedSource ??
      (source.startsWith("blob:") ? { mime: editing.mime, data: editing.data } : undefined);
    const updated: Attachment = {
      ...img, id: editing.id, url: imageURL(img),
      edited: { source, ...state }, editedSource,
    };
    put(current.current.map((a) => a === editing ? updated : a));
    if (editing.url !== source) URL.revokeObjectURL(editing.url);
  };
  const takeImages = () => {
    const held = current.current;
    setEditing(null);
    put([]);
    return held;
  };
  return {
    images, files, uploading, filesReady, editing, setEditing, finishEdit, open, addImage, addFiles, removeImage,
    hasImages: () => current.current.length > 0,
    reading: () => intake.adding > 0,
    takeImages, restoreImages: (images: Attachment[]) => add(images, true),
  };
}

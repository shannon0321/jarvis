import { t } from "../i18n";
import { bytes } from "./format";
import type { AttachmentUpload } from "./types";

// Before attachment_upload, hubs took a single POST of up to 200 MiB.
let published: AttachmentUpload | undefined;

export function setAttachmentUpload(value: unknown) {
  const { max_bytes, chunk_bytes } = (value ?? {}) as Partial<AttachmentUpload>;
  published = typeof max_bytes === "number" && Number.isSafeInteger(max_bytes)
    && typeof chunk_bytes === "number" && Number.isSafeInteger(chunk_bytes) && chunk_bytes > 0 && chunk_bytes <= max_bytes
    ? { max_bytes, chunk_bytes } : undefined;
}

export const attachmentLimit = () => published?.max_bytes ?? 200 * 1024 * 1024;
export const attachmentChunk = () => published?.chunk_bytes;
export const fileTooLarge = (limit = attachmentLimit()) => t("chat-composer.file_too_large", { max: bytes(limit) });

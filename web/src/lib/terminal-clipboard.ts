// The web terminal's clipboard, the pure parts. Pasting or dropping a file: which files a
// clipboard / drop carries, the name they are uploaded under, whether the pane they were meant for is still the one
// that is driven when the upload ends, and the line of escaped paths that is then typed into the pane. Copying: what
// to say after a copy and what a program's OSC 52 write may put on the clipboard. The browser's side (the upload
// request, reading and writing the clipboard) is in views/session/terminal/clipboard.ts.
import { t } from "../i18n";
export { transferFiles } from "./attachments";

/** The hub's limit for a terminal upload (`proto.MaxTerminalUploadBytes`). */
export const MAX_TERMINAL_UPLOAD = 50 * 1024 * 1024;

/** A path as a shell word: everything but letters, digits and `@%+=:,./-` (and non-ASCII) gets a backslash. */
export function escapePastePath(path: string): string {
  return path.replace(/[^\w@%+=:,./\-\u{80}-\u{10FFFF}]/gu, (m) => "\\" + m);
}

/** What goes into the terminal for uploaded files: escaped paths, space-separated, and a space after the last. */
export function pastedPaths(paths: string[]): string {
  return paths.map(escapePastePath).join(" ") + " ";
}

/** Whether a drag has files in it (decided while dragging, when the files themselves are not readable yet). */
export function dragHasFiles(data: Pick<DataTransfer, "types"> | null | undefined): boolean {
  return Boolean(data && Array.from(data.types ?? []).includes("Files"));
}

const MIME_EXT: Record<string, string> = {
  "image/png": ".png",
  "image/jpeg": ".jpg",
  "image/gif": ".gif",
  "image/webp": ".webp",
  "image/heic": ".heic",
  "image/heif": ".heif",
  "image/bmp": ".bmp",
  "image/tiff": ".tiff",
  "image/svg+xml": ".svg",
  "application/pdf": ".pdf",
};

/**
 * The name a file is uploaded under: its own, and for a clipboard image that has none (or none with an extension) a
 * name from its type, so the agent that opens the path knows what it is. The machine cleans the name again.
 */
export function uploadName(file: Pick<File, "name" | "type">): string {
  const name = file.name.trim();
  const ext = MIME_EXT[file.type.toLowerCase()];
  if (!name) return `image${ext ?? ""}`;
  if (ext && !/\.[A-Za-z0-9]{1,8}$/.test(name)) return name + ext;
  return name;
}

/** Why a file is not uploaded, in words for the toast; null when it may go. */
export function refuseUpload(file: Pick<File, "name" | "size">): string | null {
  if (file.size <= 0) return t("lib-terminal-clipboard.empty_file", { name: file.name || t("lib-terminal-clipboard.file") });
  if (file.size > MAX_TERMINAL_UPLOAD) return t("lib-terminal-clipboard.too_large", { name: file.name || t("lib-terminal-clipboard.file"), mb: MAX_TERMINAL_UPLOAD >> 20 });
  return null;
}

/** How long an upload may take: a minute and 10 ms per kilobyte (a slow link carries 100 KB/s). */
export function uploadTimeoutMs(size: number): number {
  return 60_000 + Math.ceil(size / 100);
}

/** "Uploading shot.png" / "Uploading shot.png and 3 more files". */
export function uploadingText(names: string[]): string {
  if (names.length <= 1) return t("lib-terminal-clipboard.uploading_single", { name: names[0] ?? t("lib-terminal-clipboard.file") });
  return t("lib-terminal-clipboard.uploading_many", { name: names[0], count: names.length });
}

// ── copying ──

/** wrote: the async clipboard took it. legacy: only the old execCommand way worked. failed: neither did. */
export type CopyOutcome = "wrote" | "legacy" | "failed";

export interface ClipboardEnv {
  /** navigator.clipboard.writeText, where the page may use it (HTTPS, localhost); undefined where it may not. */
  writeText?: (text: string) => Promise<void>;
  /** The textarea + execCommand("copy") way; whether it worked. */
  legacyCopy: (text: string) => boolean;
}

/** Puts text on the clipboard: the async API first, then the old way (a refused write, a page without HTTPS). */
export async function copyWith(text: string, env: ClipboardEnv): Promise<CopyOutcome> {
  if (env.writeText) {
    try {
      await env.writeText(text);
      return "wrote";
    } catch {
      // no permission or focus: the old way may still work inside the same key press
    }
  }
  try {
    return env.legacyCopy(text) ? "legacy" : "failed";
  } catch {
    return "failed";
  }
}

/** What to tell the user after a copy; a page without HTTPS says so, since that is why the browser holds back. */
export function copyNotice(outcome: CopyOutcome, secure: boolean): { text: string; tone: "ok" | "error" } {
  if (outcome === "wrote") return { text: t("lib-terminal-clipboard.copied"), tone: "ok" };
  if (outcome === "legacy")
    return { text: secure ? t("lib-terminal-clipboard.copied") : t("lib-terminal-clipboard.copied_legacy"), tone: "ok" };
  return { text: secure ? t("lib-terminal-clipboard.copy_denied") : t("lib-terminal-clipboard.copy_insecure"), tone: "error" };
}

/** The most text a program may put on the clipboard with OSC 52. */
export const OSC52_MAX_CHARS = 1 << 20;

/** The text of an OSC 52 write to copy; null for nothing (an empty or undecodable payload must not clear the clipboard) or too much. */
export function osc52Text(text: string): string | null {
  return text.length > 0 && text.length <= OSC52_MAX_CHARS ? text : null;
}

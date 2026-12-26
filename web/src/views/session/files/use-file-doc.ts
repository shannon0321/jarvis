// File reading hook, URL/source builders, download helpers, and synchronous preview parsers for FileView.
import { useCallback, useEffect, useMemo, useReducer, useState } from "react";
import { api, enc, errorText, fileDownloadURL, isAbort } from "../../../lib/api";
import { fileName } from "../../../lib/files";
import { base64Bytes, prettyJSON, type FileContent, type ViewKind } from "../../../lib/file-reader";
import { bytes } from "../../../lib/format";
import { parseNotebook, type Notebook } from "../../../lib/notebook";
import { t } from "../../../i18n";

export const MAX_JSON = 24 << 20; // JSON is read whole up to this, then indented
export const PRETTY_BYTES = 8 << 20; // bigger JSON shows as read, not re-indented
export const MAX_NOTEBOOK = 64 << 20; // a notebook is read whole up to this (its outputs' pictures are inside)
export const MAX_HTML = 16 << 20; // an HTML page is read whole up to this to preview

// stream=1: a binary file comes described, its bytes from file/download by Range (AGENTS/protocol/protocol.md "File preview"); an
// older hub ignores it and sends base64 as before.
export function fileURL(mid: string, path: string, cwd?: string, offset = 0) {
  return `/machines/${enc(mid)}/file?path=${enc(path)}&cwd=${enc(cwd ?? "")}${offset > 0 ? `&offset=${offset}` : ""}&stream=1`;
}

/** Where the browser can show a binary file itself (an image, a PDF): file/download inline, or the old base64. */
export function inlineSrc(mid: string, f: FileContent, cwd?: string): string {
  if (typeof f.text === "string") return `data:image/svg+xml;charset=utf-8,${encodeURIComponent(f.text)}`; // an SVG, read as text
  return f.stream ? fileDownloadURL(mid, f.path, cwd, { inline: true }) : `data:${f.mime};base64,${f.data ?? ""}`;
}

export interface FileDoc {
  file: FileContent | null;
  error: string;
  /** A later page proved that the file changed. Only reload can resume this read. */
  changed: boolean;
  /** A retryable continuation failure; already accepted pages remain available. */
  pageError: string;
  text: string;
  /** Where the next page starts; 0: no further page is available. */
  next: number;
  loadingMore: boolean;
  more: () => Promise<boolean>;
  /** A bounded preview: a cap may return a prefix explicitly marked incomplete. Other failures reject. */
  read: (cap: number) => Promise<{ text: string; complete: boolean }>;
  /** Returns complete text, or rejects on change, failure, retirement or a read cap. */
  all: (cap?: number) => Promise<string>;
  reload: () => void;
}

export function useFileDoc(mid: string, path: string, cwd?: string): FileDoc {
  const [, bump] = useReducer((x: number) => x + 1, 0);
  const [reloads, setReloads] = useState(0);
  // Each identity/reload owns its pages and callbacks. An old all()/more() must never borrow a new document.
  const s = useMemo(() => ({
    mid, path, cwd, reloads,
    gen: 0, active: true, file: null as FileContent | null, pages: [] as string[], next: 0,
    pending: null as Promise<boolean> | null, complete: false, revision: "", changed: false, error: "", pageError: "",
  }), [mid, path, cwd, reloads]);

  useEffect(() => {
    const gen = ++s.gen;
    s.active = true;
    const ac = new AbortController();
    api<FileContent>(fileURL(s.mid, s.path, s.cwd), { signal: ac.signal })
      .then((f) => {
        if (!s.active || gen !== s.gen) return;
        // Go omits an empty Text field. Only complete zero-byte text metadata can stand in for that missing field.
        const emptyText = f.text === undefined && f.size === 0 && !f.offset && !f.next && !f.truncated && !f.is_dir && !f.stream && f.data === undefined
          && (f.mime?.startsWith("text/") || /^application\/(?:[\w.-]+\+)?json(?:;|$)/.test(f.mime ?? ""));
        const file = emptyText ? { ...f, text: "" } : f;
        Object.assign(s, {
          file, pages: typeof file.text === "string" ? [file.text] : [], next: f.next ?? 0,
          revision: f.revision || "", complete: !f.next && !f.truncated,
        });
        bump();
      })
      .catch((e) => {
        if (!isAbort(e) && s.active && gen === s.gen) {
          s.error = errorText(e);
          bump();
        }
      });
    return () => { s.active = false; ++s.gen; ac.abort(); };
  }, [s]);

  const more = useCallback(async () => {
    if (!s.active || !s.file || s.changed || s.next <= 0 || s.pending) return false;
    const gen = s.gen;
    const offset = s.next;
    s.pageError = "";
    s.pending = (async () => {
      try {
        const f = await api<FileContent>(fileURL(s.mid, s.path, s.cwd, offset));
        if (!s.active || gen !== s.gen) return false;
        // Compare every known revision, including across legacy pages without one. Missing metadata is not proof
        // of equality: accept it for compatibility, but do not label the combined text with a verified revision.
        if (s.revision && f.revision && s.revision !== f.revision) {
          s.changed = true;
          return false;
        }
        const next = f.next ?? 0;
        if (typeof f.text !== "string" || (next > 0 && next <= offset) || (!next && f.truncated)) {
          throw new Error(t("session-files-fileview.read_incomplete"));
        }
        s.revision ||= f.revision || "";
        if (!f.revision && s.file?.revision) s.file = { ...s.file, revision: undefined };
        s.pages = [...s.pages, f.text];
        s.next = next;
        s.complete = next <= 0;
        return true;
      } catch (e) {
        if (s.active && gen === s.gen) s.pageError = errorText(e);
        return false;
      } finally {
        if (s.active && gen === s.gen) {
          s.pending = null;
          bump();
        }
      }
    })();
    bump();
    return s.pending;
  }, [s]);

  const read = useCallback(async (cap: number) => {
    const gen = s.gen;
    const check = () => {
      if (!s.active || gen !== s.gen) throw new DOMException("aborted", "AbortError");
      if (s.changed) throw new Error(t("session-files-fileview.file_changed_detail"));
    };
    check();
    if (typeof s.file?.text !== "string") throw new Error(t("session-files-fileview.read_incomplete"));
    while (s.next > 0 && s.next < cap) {
      const accepted = await (s.pending ?? more()); // share the admitted page, including its failure
      check();
      if (!accepted) throw new Error(s.pageError || t("session-files-fileview.read_incomplete"));
    }
    check();
    if (!s.complete && s.next <= 0) throw new Error(t("session-files-fileview.read_incomplete"));
    return { text: s.pages.join(""), complete: s.complete };
  }, [more, s]);

  const all = useCallback(async (cap = 64 << 20) => {
    const gen = s.gen;
    const result = await read(cap);
    if (!s.active || gen !== s.gen) throw new DOMException("aborted", "AbortError");
    if (!result.complete) throw new Error(t("session-files-fileview.read_incomplete"));
    return result.text;
  }, [read, s]);

  const reload = useCallback(() => {
    s.active = false; // retire even a response delivered before React commits the reload
    ++s.gen;
    setReloads((n) => n + 1);
  }, [s]);
  const text = useMemo(() => s.pages.join(""), [s.pages]);
  return { file: s.file, error: s.error, changed: s.changed, pageError: s.pageError, text, next: s.next, loadingMore: !!s.pending, more, read, all, reload };
}

/** Whether the hub's Range download endpoint should serve the file directly instead of building a client Blob. */
export function usesStreamDownload(f: FileContent, next: number): boolean {
  // A paged text file goes through file/download too: the pages read here may stop at a cap or a failed page, which
  // would save a truncated copy. Only a node that sends `revision` with stream=1 is known to serve file.chunk (both
  // are newer than paging); an older one would answer 409 node_outdated, so it keeps the Blob of the pages read.
  return Boolean(f.stream) || (typeof f.data !== "string" && next > 0 && !!f.revision);
}

export function triggerDownloadLink(href: string, name: string) {
  const a = document.createElement("a");
  a.href = href;
  a.download = name;
  document.body.appendChild(a);
  a.click();
  a.remove();
}

export async function downloadFileBlob(f: FileContent, path: string, all: () => Promise<string>) {
  const blob =
    typeof f.data === "string"
      ? new Blob([base64Bytes(f.data)], { type: f.mime || "application/octet-stream" })
      : new Blob([await all()], { type: `${f.mime || "text/plain"};charset=utf-8` });
  const url = URL.createObjectURL(blob);
  triggerDownloadLink(url, f.name || fileName(path));
  setTimeout(() => URL.revokeObjectURL(url), 30_000);
}

export interface JsonPreview {
  pretty: string | null;
  error: string;
  big?: boolean;
}

export interface NotebookPreview {
  nb: Notebook | null;
  error: string;
}

export function parseJsonPreview(text: string): JsonPreview {
  if (text.length > PRETTY_BYTES) return { pretty: null, error: "", big: true };
  const pretty = prettyJSON(text);
  if (pretty !== null) return { pretty, error: "" };
  try {
    JSON.parse(text);
    return { pretty: null, error: "" };
  } catch (e) {
    return { pretty: null, error: e instanceof Error ? e.message : String(e) };
  }
}

export function parseNotebookPreview(text: string): NotebookPreview {
  try {
    return { nb: parseNotebook(text), error: "" };
  } catch (e) {
    return { nb: null, error: e instanceof Error ? e.message : String(e) };
  }
}

export type ViewMode = "rendered" | "source";

export function viewModeOptions(
  kind: ViewKind | null,
  f: FileContent | null,
  json: JsonPreview | null,
  notebook: NotebookPreview | null,
): [ViewMode, string][] | null {
  if (kind === "markdown" || kind === "html") return [["rendered", t("session-files-fileview.mode_preview")], ["source", t("session-files-fileview.mode_source")]];
  if (kind === "json" && json?.pretty != null) return [["rendered", t("session-files-fileview.mode_formatted")], ["source", t("session-files-fileview.mode_raw")]];
  if (kind === "image" && typeof f?.text === "string") return [["rendered", t("session-files-fileview.mode_image")], ["source", t("session-files-fileview.mode_source")]];
  if (kind === "notebook" && notebook?.nb) return [["rendered", t("session-files-fileview.mode_notebook")], ["source", t("session-files-fileview.mode_source_file")]];
  if (kind === "sheet" && typeof f?.text === "string") return [["rendered", t("session-files-fileview.mode_sheet")], ["source", t("session-files-fileview.mode_source_file")]];
  return null;
}

export function codeNote(
  kind: ViewKind,
  f: FileContent,
  next: number,
  wantAll: boolean,
  notebook: NotebookPreview | null,
  json: JsonPreview | null,
): string {
  if (kind === "html" && next > 0 && !wantAll) return t("session-files-fileview.page_too_big");
  if (kind === "notebook" && notebook?.error) return t("session-files-fileview.notebook_error", { error: notebook.error });
  if (kind === "notebook" && next > 0 && !wantAll) return t("session-files-fileview.notebook_too_big");
  if (kind === "json" && wantAll) return t("session-files-fileview.reading_whole", { read: bytes(next), size: bytes(f.size) });
  if (kind === "json" && next > 0) return t("session-files-fileview.too_big_text");
  if (json?.big) return t("session-files-fileview.too_big_unformatted");
  if (json?.error) return t("session-files-fileview.invalid_json", { error: json.error });
  return "";
}

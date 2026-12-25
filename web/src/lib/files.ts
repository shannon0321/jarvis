// Pure logic of a session's files / Git panels and the file viewer (the session page's
// "Files" / Git; iOS: FilesPane, GitPane, FileViewer, Persona/Code). No DOM here: tested in files.test.ts.

import { BASE, isPagePath } from "./base";
import { decodeURIComponentSafe } from "./uri";

// ── wire types (AGENTS/protocol/protocol.md: /machines/{mid}/fs, /file, /git/*) ─────────

export interface FsEntry {
  name: string;
  dir: boolean;
  symlink?: boolean;
  size: number;
  mtime?: string;
  /** Git ignores it (the tree dims it); only set inside a repository. */
  ignored?: boolean;
  /** A symlink's text and whether it leads nowhere (hub feature `file_info`, AGENTS/protocol/protocol.md "File details and links"). */
  link_target?: string;
  link_broken?: boolean;
}

/** One path's details (`/stat?detail=1`, the Info dialog); an older node sends only path, kind and size. */
export interface FileInfo {
  path: string;
  /** file, dir, link (a broken symlink), denied, missing */
  kind: string;
  size?: number;
  /** Permission bits as chmod takes them. */
  mode?: number;
  owner?: string;
  group?: string;
  mtime?: string;
  ctime?: string;
  birthtime?: string;
  items?: number;
  items_more?: boolean;
  symlink?: boolean;
  link_target?: string;
  link_real?: string;
  link_broken?: boolean;
}

export interface FsListing {
  path: string;
  entries: FsEntry[];
  truncated: boolean;
}

export interface GitFile {
  path: string;
  orig_path?: string;
  /** The staged change ("." none, "?" untracked); in a commit, the change kind. */
  index: string;
  worktree: string;
  added: number;
  deleted: number;
  binary?: boolean;
}

export interface GitCommit {
  hash: string;
  short: string;
  subject: string;
  body?: string;
  author: string;
  date?: string;
  refs?: string;
}

export interface GitDiff {
  path: string;
  diff: string;
  truncated: boolean;
}

export interface GitShow {
  commit: GitCommit;
  files: GitFile[];
  diff: string;
  truncated: boolean;
}

// ── paths ─────────────────────────────────────────────────

export function joinPath(dir: string, name: string): string {
  if (!dir) return name;
  return dir.replace(/\/+$/, "") + "/" + name.replace(/^\/+/, "");
}

// A path from a Windows computer: a drive letter or a UNC share, the same test as baseName's in lib/format.ts. Only
// there is a backslash a separator (the node answers such paths with backslashes); in any other path it is a character
// of a name.
const WINDOWS_PATH = /^[A-Za-z]:[\\/]|^\\\\/;

/** `p` without separators at its end, and where its last separator is now (-1: none). */
function lastPart(p: string): { t: string; at: number } {
  if (!WINDOWS_PATH.test(p)) {
    const t = p.replace(/\/+$/, "");
    return { t, at: t.lastIndexOf("/") };
  }
  const t = p.replace(/[\\/]+$/, "");
  return { t, at: Math.max(t.lastIndexOf("/"), t.lastIndexOf("\\")) };
}

/** The folder `p` is in: "/" for a file at the root, a Windows drive's root with its separator (`C:\`), "" for a bare name. */
export function dirName(p: string): string {
  const { t, at } = lastPart(p);
  if (at < 0) return "";
  if (at === 0) return "/";
  const dir = t.slice(0, at);
  return /^[A-Za-z]:$/.test(dir) ? t.slice(0, at + 1) : dir;
}

export function fileName(p: string): string {
  const { t, at } = lastPart(p);
  return t.slice(at + 1) || p;
}

/** The folders of `path` below `root` (["a", "b"] for root/a/b), [] for root itself, null when it is not inside. */
export function below(root: string, path: string): string[] | null {
  const r = root.replace(/\/+$/, ""),
    p = path.replace(/\/+$/, "");
  if (p === r) return [];
  if (!p.startsWith(r + "/")) return null;
  return p.slice(r.length + 1).split("/").filter(Boolean);
}

/** Whether `ref` starts with a Windows drive letter and separator (`C:\…` or `C:/…`). */
export function isWindowsDrivePath(ref: string): boolean {
  return /^[A-Za-z]:[\\/]/.test(ref.trim());
}

/** Whether `ref` is an internal hub API route (`/api/v1/…` or `${BASE}/api/v1/…`) or a page of the hub, not a local file path. */
function isHubRoutePath(ref: string): boolean {
  if (isPagePath(ref)) return true;
  const lower = ref.toLowerCase();
  if (lower.startsWith("/api/v1/")) return true;
  if (BASE) {
    const prefix = `${BASE.toLowerCase()}/api/v1/`;
    if (lower.startsWith(prefix)) return true;
  }
  return false;
}

/** An explicit conversation link can name a line and column, or a line range via its fragment. */
export function resolveFileLink(baseDir: string, ref: string): { path: string; line?: number; to?: number } | undefined {
  const trimmed = ref.trim();
  // Only local file URIs name a path on the conversation's machine. Keep escapes intact until after parsing locations.
  const uriPath = /^file:\/\/(?:localhost)?(\/(?!\/).*)$/i.exec(trimmed)?.[1];
  const src = uriPath === undefined ? trimmed : uriPath.replace(/^\/([a-z]:\/)/i, "$1");
  const pathRef = src.split(/[?#]/)[0];
  const suffix = /:(\d{1,7})(?::\d{1,5})?$/.exec(pathRef);
  const bare = suffix ? pathRef.slice(0, suffix.index) : pathRef;
  // A bare dotted filename followed by a line looks like a URL scheme to the Markdown parser.
  const hasLine = suffix && Number(suffix[1]) > 0 && (/[/\\]/.test(bare) || /\.[^.:]+$/.test(bare));
  const fragment = /#L(\d{1,7})(?:-L?(\d{1,7}))?$/i.exec(src);
  const path = resolveRef(baseDir, hasLine ? bare : pathRef);
  if (!path) return undefined;
  const line = Number(fragment?.[1] ?? (hasLine ? suffix[1] : 0)) || undefined;
  const end = Number(fragment?.[2]);
  return { path, line, to: line && end > line ? end : undefined };
}

/** A path a Markdown file refers to (an image, a link), resolved against the file's folder; "" for a web URL / anchor. */
export function resolveRef(baseDir: string, ref: string): string {
  const trimmed = ref.trim().replace(/^<|>$/g, "");
  const src = trimmed.split(/[?#]/)[0];
  if (!src || !isMachineRef(trimmed)) return "";
  const path = decodeURIComponentSafe(src);
  if (WINDOWS_PATH.test(path)) return windowsResolve(path.startsWith("\\\\") ? "\\\\" + path.slice(2).split(/[\\/]+/).slice(0, 2).join("\\") : path.slice(0, 2) + "\\", path.startsWith("\\\\") ? path.slice(2).split(/[\\/]+/).slice(2).join("\\") : path.slice(3));
  if (path.startsWith("~") || path.startsWith("/")) return normalizePath(path);
  if (WINDOWS_PATH.test(baseDir)) return windowsResolve(baseDir, path);
  return normalizePath(joinPath(baseDir, path));
}

/** `rel` inside a Windows computer's folder `dir`, either separator, in backslashes; ".." never goes above the drive or
 *  the UNC share. */
function windowsResolve(dir: string, rel: string): string {
  const unc = dir.startsWith("\\\\");
  const out = dir.split(/[\\/]+/).filter(Boolean);
  const root = unc ? 2 : 1; // the drive, or the server and its share
  for (const part of rel.split(/[\\/]+/)) {
    if (!part || part === ".") continue;
    if (part !== "..") out.push(part);
    else if (out.length > root) out.pop();
  }
  return (unc ? "\\\\" : "") + out.join("\\") + (out.length === root && !unc ? "\\" : "");
}

/** A reference that points into the machine (relative, absolute, ~/ or Windows drive), not a URL, hub route or in-page anchor. */
export function isMachineRef(ref: string): boolean {
  const r = ref.trim().replace(/^<|>$/g, "");
  if (!r || r.startsWith("#") || r.startsWith("//") || isHubRoutePath(r)) return false;
  if (isWindowsDrivePath(r)) return true;
  return !/^[a-z][a-z0-9+.-]*:/i.test(r);
}

/** A path without "." parts, doubled slashes or ".." where it can go up (a file named two ways is one path). */
export function normalizePath(p: string): string {
  const abs = p.startsWith("/");
  const out: string[] = [];
  for (const part of p.split("/")) {
    if (!part || part === ".") continue;
    if (part === ".." && out.length && out[out.length - 1] !== ".." && out[out.length - 1] !== "~") out.pop();
    else if (part !== ".." || !abs) out.push(part);
  }
  return (abs ? "/" : "") + out.join("/");
}

export type GitTone = "add" | "del" | "moved" | "changed";

/** How a letter is colored, like editors do: added green, deleted / conflicted red, renamed quiet, the rest changed. */
export function gitTone(letter: string): GitTone {
  if (letter === "A" || letter === "U") return "add";
  if (letter === "D" || letter === "!") return "del";
  if (letter === "R" || letter === "C") return "moved";
  return "changed";
}

type DiffKind = "add" | "del" | "context" | "hunk" | "info";

export interface DiffLine {
  kind: DiffKind;
  text: string;
  old?: number;
  new?: number;
}

/** A unified diff as lines with old / new line numbers; the file headers (diff --git, index, ---, +++) are dropped. */
export function parseDiff(diff: string): DiffLine[] {
  const out: DiffLine[] = [];
  let old = 0,
    nw = 0;
  let inHunk = false;
  for (const raw of diff.split("\n")) {
    if (raw.startsWith("diff --git")) {
      inHunk = false;
      continue;
    }
    if (!inHunk && (raw.startsWith("index ") || raw.startsWith("--- ") || raw.startsWith("+++ "))) continue;
    if (raw.startsWith("@@")) {
      // @@ -12,7 +12,9 @@ context
      const m = /^@@+ -(\d+)(?:,\d+)? \+(\d+)(?:,\d+)? @@/.exec(raw);
      if (m) {
        old = Number(m[1]);
        nw = Number(m[2]);
      }
      inHunk = true;
      out.push({ kind: "hunk", text: raw });
    } else if (inHunk && raw.startsWith("+")) {
      out.push({ kind: "add", text: raw.slice(1), new: nw++ });
    } else if (inHunk && raw.startsWith("-")) {
      out.push({ kind: "del", text: raw.slice(1), old: old++ });
    } else if (inHunk && raw.startsWith(" ")) {
      out.push({ kind: "context", text: raw.slice(1), old: old++, new: nw++ });
    } else if (/^(\\|Binary|new file|deleted file|similarity|rename |old mode|new mode)/.test(raw)) {
      out.push({ kind: "info", text: raw });
    }
  }
  return out;
}

/** Office documents drawn in the browser (docx-preview, lib/pptx.ts); the rest go through the machine's LibreOffice. */
export const OFFICE_RENDERED = ["docx", "docm", "dotx", "pptx", "pptm", "ppsx", "potx"];
export const OFFICE_CONVERTED = ["doc", "dot", "ppt", "pps", "rtf", "odt", "odp", "pages", "key", "wps", "wpd"];

/** Tables: delimited text, and workbooks SheetJS reads (lib/sheets.ts). */
export const DELIMITED_EXTS = ["csv", "tsv", "tab"];
export const WORKBOOK_EXTS = ["xlsx", "xlsm", "xlsb", "xls", "ods", "numbers"];

export function extOf(name: string): string {
  const n = fileName(name).toLowerCase();
  const i = n.lastIndexOf(".");
  return i > 0 ? n.slice(i + 1) : "";
}

/** The icon family of a name in a listing. */
export function glyphOf(name: string): "image" | "doc" | "data" | "sheet" | "pdf" | "code" | "file" {
  const ext = extOf(name);
  if (["png", "jpg", "jpeg", "gif", "webp", "heic", "bmp", "ico", "svg", "avif", "tiff"].includes(ext)) return "image";
  if (["md", "markdown", "txt", "rst", "log", "rtf"].includes(ext)) return "doc";
  if (["json", "jsonl", "yml", "yaml", "toml", "plist", "xml", "ini", "env", "lock"].includes(ext)) return "data";
  if ([...DELIMITED_EXTS, ...WORKBOOK_EXTS].includes(ext)) return "sheet";
  if ([...OFFICE_RENDERED, ...OFFICE_CONVERTED].includes(ext)) return "doc";
  if (ext === "pdf") return "pdf";
  if (!ext || NOT_CODE_EXTS.includes(ext)) return "file";
  return "code";
}

/** Archives, installers, binaries, media and fonts: a plain file, not code (#4883: a .zip drew the <> glyph). */
const NOT_CODE_EXTS = [
  ...["zip", "gz", "tgz", "tar", "bz2", "xz", "zst", "7z", "rar", "dmg", "pkg", "iso", "deb", "rpm", "apk", "ipa", "jar", "whl"],
  ...["exe", "bin", "dll", "so", "dylib", "a", "o", "class", "wasm", "dat", "sqlite", "db"],
  ...["mp3", "wav", "flac", "m4a", "aac", "ogg", "opus", "mp4", "mov", "m4v", "webm", "mkv", "avi"],
  ...["woff", "woff2", "ttf", "otf"],
];

// ── tool steps ────────────────────────────────────────────

/** The file a Read / Edit / Write / MultiEdit / NotebookEdit step works on (Codex's file changes come as Edit), and the line Read starts at. */
export function toolFile(name: string | undefined, input: unknown): { path: string; line?: number } | null {
  if (!name || !/^(Read|Edit|Write|MultiEdit|NotebookEdit)$/.test(name)) return null;
  const inp = (input ?? {}) as Record<string, unknown>;
  const p = [inp.file_path, inp.notebook_path, inp.path].find((v) => typeof v === "string" && v.trim()) as string | undefined;
  if (!p) return null;
  const off = Number(inp.offset);
  return { path: p.trim(), ...(name === "Read" && Number.isFinite(off) && off > 1 ? { line: Math.floor(off) } : {}) };
}

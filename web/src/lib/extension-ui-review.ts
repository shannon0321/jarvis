// UI versions 4 and 5 carry code, diff and review controls in a snapshot.
import { isHttps, isObject, readAction } from "./extension-ui-read";
import { array, bool, finite, readAvatar, readBadge, readButtons, readFact, readList, text } from "./extension-ui-fields";
import type { Comment, Hunk, Thread, TreeEntry } from "./code-view";
import type { UIItem, UIView } from "./extension-ui-model";

function readTreeEntry(raw: unknown): TreeEntry | undefined {
  if (!isObject(raw) || typeof raw.path !== "string") return undefined;
  const out: TreeEntry = { path: raw.path };
  for (const field of ["kind", "status"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  for (const field of ["additions", "deletions", "comments"] as const) {
    const value = finite(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  for (const field of ["viewed", "generated"] as const) {
    const value = bool(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  const badge = readBadge(raw.badge);
  if (badge) out.badge = badge;
  return out;
}

function readComment(raw: unknown): Comment | undefined {
  if (!isObject(raw) || typeof raw.author !== "string") return undefined;
  const out: Comment = { author: raw.author };
  for (const field of ["id", "at", "body"] as const) {
    const value = text(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  const avatar = readAvatar(raw.avatar);
  if (avatar) out.avatar = avatar;
  const badge = readBadge(raw.badge);
  if (badge) out.badge = badge;
  if (typeof raw.event === "boolean") out.event = raw.event;
  return out;
}

function readHunk(raw: unknown): Hunk | undefined {
  if (!isObject(raw)) return undefined;
  const lines = readList(raw.lines, text);
  if (!lines) return undefined;
  return {
    old_start: finite(raw.old_start) ?? 0,
    new_start: finite(raw.new_start) ?? 0,
    lines,
    ...(typeof raw.header === "string" ? { header: raw.header } : {}),
  };
}

function readThread(raw: unknown): Thread | undefined {
  if (!isObject(raw) || typeof raw.line !== "number" || !array(raw.comments)) return undefined;
  const out: Thread = {
    line: raw.line,
    side: text(raw.side) ?? "new",
    comments: raw.comments.map(readComment).filter((comment) => comment !== undefined),
    reply: readAction(raw.reply),
    resolve: readAction(raw.resolve),
  };
  if (typeof raw.id === "string") out.id = raw.id;
  if (typeof raw.start_line === "number") out.start_line = raw.start_line;
  for (const field of ["resolved", "outdated", "pending"] as const) {
    const value = bool(raw[field]);
    if (value !== undefined) out[field] = value;
  }
  const remove = readAction(raw.remove);
  if (remove) out.remove = remove;
  return out;
}

function readCrumb(raw: unknown) {
  if (!isObject(raw) || typeof raw.title !== "string") return undefined;
  const action = readAction(raw.action);
  return { title: raw.title, ...(action ? { action } : {}) };
}

export function readReviewItem(out: UIItem, raw: Record<string, unknown>): boolean {
  switch (out.type) {
    case "header": {
      if (!out.title) return false;
      if (array(raw.badges)) out.badges = raw.badges.map(readBadge).filter((badge) => badge !== undefined);
      if (array(raw.facts)) out.facts = raw.facts.map(readFact).filter((fact) => fact !== undefined);
      break;
    }
    case "breadcrumb":
      out.crumbs = readList(raw.crumbs, readCrumb);
      if (!out.crumbs?.length) return false;
      break;
    case "file_tree":
      out.entries = readList(raw.entries, readTreeEntry);
      if (!out.entries) return false;
      break;
    case "code":
      if (out.text === undefined) return false;
      if (isObject(raw.highlight) && typeof raw.highlight.start === "number" && typeof raw.highlight.end === "number") {
        out.highlight = { start: raw.highlight.start, end: raw.highlight.end };
      }
      if (typeof raw.line_url === "string" && isHttps(raw.line_url.replaceAll("{start}", "1").replaceAll("{end}", "1"))) {
        out.line_url = raw.line_url;
      }
      break;
    case "diff":
      if (out.path === undefined) return false;
      if (raw.hunks !== undefined) {
        out.hunks = readList(raw.hunks, readHunk);
        if (!out.hunks) return false;
      }
      if (array(raw.threads)) out.threads = raw.threads.map(readThread).filter((thread) => thread !== undefined);
      break;
    case "comment_thread":
      out.comments = readList(raw.comments, readComment);
      if (!out.comments) return false;
      break;
    case "composer":
      out.buttons = readButtons(raw.buttons);
      // Eligibility has always depended on having an action, even when its title cannot be drawn.
      if (!out.name || !array(raw.buttons) || !(out.buttons?.length || raw.buttons.some((b) => isObject(b) && readAction(b.action)))) return false;
      break;
  }
  for (const field of ["expand", "load", "comment", "reply", "context", "mark_viewed", "draft"] as const) {
    if (field in raw) out[field] = readAction(raw[field]);
  }
  return true;
}

export function readReview(raw: unknown): UIView["review"] {
  if (!isObject(raw) || typeof raw.name !== "string" || !raw.name) return undefined;
  const buttons = readButtons(raw.buttons);
  if (!buttons?.length) return undefined;
  const discard = readAction(raw.discard);
  return {
    count: typeof raw.count === "number" && raw.count > 0 ? Math.floor(raw.count) : 0,
    name: raw.name,
    buttons,
    ...(typeof raw.placeholder === "string" ? { placeholder: raw.placeholder } : {}),
    ...(discard ? { discard } : {}),
  };
}

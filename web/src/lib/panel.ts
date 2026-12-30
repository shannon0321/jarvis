// The right column: the list of all tasks, or one of them, and what can stand on that: a session's files or Git, a link. (A
// session's terminal is the page's own view, lib/session-view.ts.) What it shows is said by the history's entry (lib/entry.ts):
// a step in it is a new one, and Back or its "‹" leads out of it again. One file, diff or link gives its place to the next.
import { useSyncExternalStore } from "react";
import { goBack, onOverlayEntry, overlayDepth } from "./back-close";
import { column, sayColumn, stepColumn, useColumn, type ChatStep, type Column, type SessionStep, type TaskStep } from "./entry";
import type { DiffScope } from "./comments";

/** A diff opened straight at a line (a comment's card, lib/comments.ts): which diff, which file, which line. */
export interface GitSpot {
  /** The repository-relative path git reports. */
  path: string;
  diff: DiffScope;
  line: number;
  /** The last line of the range, when it is one. */
  to?: number;
  /** The line number is the old file's. */
  old?: boolean;
}

/** Where a review opens (Panel "review" `at`). */
export interface ReviewSpot {
  path: string;
  line?: number;
  /** The line number is the old file's. */
  old?: boolean;
  /** A changed-files card's file: when the review does not list it (or cannot be read), the file itself opens in the
   *  side panel instead of a review with nothing to show for it. */
  file?: boolean;
}

export type Panel =
  /** `path`: the folder to open at; `file`: a file open in it (where it was, `sayPlace`); `highlight`: a name
   *  in the folder to mark (the viewer's Show in Files, #5827). */
  | { kind: "files"; mid: string; sid: string; cwd: string; path?: string; file?: string; highlight?: string }
  | { kind: "git"; mid: string; sid: string; cwd: string; at?: GitSpot }
  /** Reviewing the session's changes (#151): `scope` to open at, `at` a comment's file and line to go to, or a changed
   *  file to scroll to (`path` from the repository's root, or a full path inside it; no `line`). `from`: Git, which it goes
   *  back to. */
  | { kind: "review"; mid: string; sid: string; cwd: string; scope?: "uncommitted" | "branch" | "commit"; at?: ReviewSpot; from?: "git" }
  /** The transcript's own edits, by exchange or session: `turn` scopes the exchange and `at` selects a file / call. */
  | { kind: "changes"; mid: string; sid: string; scope?: "session"; turn?: string; at?: { path: string; call?: string } }
  /** `sid`: the session whose message box takes the comments made in it (else the one last used). */
  | { kind: "file"; mid: string; path: string; cwd?: string; line?: number; to?: number; sid?: string }
  /** `manager`: the chat's it was opened from, which reads it (none: the default's). */
  | { kind: "link"; url: string; title?: string; manager?: string }
  /** A lead's Team (#5180, lib/team.ts): its workers' strip and the conversation of `worker` (else the one lib/team.ts
   *  shownWorker picks). `sid` is the lead's: the panel stays while the page shows the lead. */
  | { kind: "team"; mid: string; sid: string; worker?: string; at?: string }
  /** A session's side sessions (#7944, lib/side-panel.ts): the Team panel's strip of them and the conversation of `side`
   *  (else the one lib/side-panel.ts shownSide picks), landed at `at` (a search hit's message). `sid` is the parent's: the
   *  panel stays while the page shows the parent. */
  | { kind: "sides"; mid: string; sid: string; side?: string; at?: string }
  /** An Agent's background work (#5421, cindy's Background tasks tab; lib/background-panel.ts): its /loop, background tasks
   *  and workflow runs. `run`: a workflow run's task_id; `task`: a background command's id; `from`: Session overview when
   *  that view opened the detail. */
  | { kind: "background"; mid: string; sid: string; run?: string; task?: string; from?: "overview" }
  /** The session's dev server in a headless browser on its computer; `port` / `path`: the one to
   *  show (a localhost link of a reply), else the one shown last or the first running one. */
  | { kind: "preview"; mid: string; sid: string; cwd: string; port?: number; path?: string }
  /** A knowledge page opened from a main-chat memory receipt by its path-free logical ref. */
  | { kind: "knowledge"; ref: string; title?: string; category?: string };

/** Files and Git state belongs to a directory even when that workspace has no Agent/session ID. */
export function directoryPanelKey(panel: { mid: string; sid: string; cwd: string }): string {
  return JSON.stringify([panel.mid, panel.sid, panel.cwd]);
}

let opener: Element | null = null;
const listeners = new Set<() => void>();

let ask: ((go: () => void) => void) | null = null;
const hold = (question: typeof ask) => {
  ask = question;
  listeners.forEach((l) => l());
};

/** A file edited in the panel and not saved: whatever would take the panel away is handed to `question`, which goes on
 *  with it once the edit may go. Returns the release. */
export function holdPanel(question: (go: () => void) => void) {
  hold(question);
  return () => {
    if (ask === question) hold(null);
  };
}

/** Whether an unsaved edit stopped `go` (holdPanel). */
export function panelHeld(go: () => void): boolean {
  ask?.(() => {
    hold(null);
    go();
  });
  return ask !== null;
}

/** Opens a panel, or with none closes the one that is open. `itself`: the page does, not its owner: there is nothing to go back
 *  over then. */
export function openPanel(p: Panel | null, itself = false) {
  if (panelHeld(() => openPanel(p, itself))) return;
  const { task, inspector, chat, panel } = column();
  const base = { task, ...(inspector && { inspector }), ...(chat && { chat }) };
  if (!p) return void (panel && (itself ? sayColumn(base) : backTo(base)));
  // what had the focus when the panel opened (its header button): closing gives the focus back to it (#5155). Called
  // from the click, before the panel renders, so it is never something inside the panel; a panel replacing another keeps
  // the first one's, except an overview detail, which returns to the overview row that opened it.
  if (!panel || (p.kind === "background" && p.from === "overview"))
    opener = typeof document === "undefined" ? null : document.activeElement;
  // over an open menu's entry nothing can be said that lasts: that one goes with the menu
  ((itself || panel) && !onOverlayEntry() ? sayColumn : stepColumn)({ ...base, panel: p });
}

export function closePanel() {
  openPanel(null);
}

/** The Files panel says where it is, its folder and the file open in it, so that its entry opens it there again (#5150). */
export function sayPlace(files: { mid: string; sid: string; cwd: string }, path: string | undefined, file: string | undefined) {
  const { task, inspector, chat, panel } = column();
  if (panel?.kind !== "files" || directoryPanelKey(panel) !== directoryPanelKey(files) || panel.path === path && panel.file === file) return;
  sayColumn({ task, ...(inspector && { inspector }), ...(chat && { chat }), panel: { ...panel, path, file } });
}

/** Turns the column to a task, or to the list of all. */
export function turnColumn(task: TaskStep | null) {
  if (!panelHeld(() => turnColumn(task))) stepColumn({ task });
}

/** Shows a shared chat beside the page: a quick look into it, or (`tasks`) the tasks that came of it and who reads it. One step
 *  in the column, like any other. */
export function openChatBeside(id: string, view: ChatStep["view"] = "peek", goal?: string) {
  if (panelHeld(() => openChatBeside(id, view, goal))) return;
  stepColumn({ task: column().task ?? null, chat: { id, view, goal } });
}

/** The shared chat the column shows: the one asked for, or, beside a chat that has the middle (`middle`), its tasks while
 *  nobody has said otherwise. */
export function chatBeside({ panel, chat, inspector, task }: Column, middle?: string): ChatStep | undefined {
  if (panel) return;
  return chat ?? (middle && task === undefined && !inspector ? { id: middle, view: "tasks" } : undefined);
}

/** From a chat's tasks to all of them: a chat's page shows its own while nobody has said, so the list of all is said. */
export function showAllTasks() {
  if (panelHeld(showAllTasks)) return;
  const { was } = column();
  if (was && was.task === null && !was.chat) goBack(1 + overlayDepth());
  else sayColumn({ task: null }, "back");
}

/** An explicit choice also works in Main and in chats inside a side panel. */
export function openInspector(session: SessionStep) {
  if (panelHeld(() => openInspector(session))) return;
  stepColumn({ task: column().task ?? null, inspector: session });
}

/** A direct Agent visit starts on its inspector. Main starts on tasks. */
export function inspectedSession({ panel, chat, inspector, task }: Column, agent?: SessionStep) {
  if (panel || chat) return;
  if (typeof inspector === "object") return inspector;
  return inspector || task === undefined ? agent : undefined;
}

const shows = ({ task, inspector, chat, panel }: Pick<Column, "task" | "inspector" | "chat" | "panel">) =>
  panel ? JSON.stringify(panel) : chat ? JSON.stringify([chat, task?.id]) : inspector ? JSON.stringify([inspector, task?.id]) : task?.id ?? "";
/** Has the column show `to`, which lies under what it shows: the entry that shows it is gone back to, else this one does. */
export function backTo(to: Pick<Column, "task" | "inspector" | "chat" | "panel">) {
  if (panelHeld(() => backTo(to))) return;
  const { was } = column();
  if (was && shows(was) === shows(to)) goBack(1 + overlayDepth());
  else sayColumn(to, "back");
}

/** Where the column lies over the page it goes, with every step taken in it. */
export function leaveColumn() {
  const { over } = column();
  if (over && !panelHeld(leaveColumn)) goBack(over + overlayDepth());
}

export const getPanel = (): Panel | null => column().panel ?? null;

/** What had the focus when the open panel was opened (see openPanel). */
export function panelOpener(): Element | null {
  return opener;
}

/** Toggle a session panel from a header button: the same kind for the same session closes it. */
export function togglePanel(p: Panel) {
  const c = getPanel();
  const same = c && c.kind === p.kind && "mid" in c && "mid" in p && c.mid === p.mid && ("sid" in c && "sid" in p ? c.sid === p.sid : true);
  openPanel(same ? null : p);
}

export const usePanel = (): Panel | null => useColumn().panel ?? null;

/** Whether an unsaved edit holds the panel. */
export const usePanelHeld = () => useSyncExternalStore((l) => {
  listeners.add(l);
  return () => void listeners.delete(l);
}, () => ask !== null);

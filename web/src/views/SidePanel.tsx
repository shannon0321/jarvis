// A file, Git, a link: what can stand on the right column's tasks, one at a time (lib/panel.ts). (A session's terminal is not one:
// it is the agent page's own view, lib/session-view.ts.) Beside the page it is a column of its own width, resizable, that pushes
// the page; with less room the same body floats over it, or is a page of a phone (views/cockpit/RailHost.tsx).
import { lazy, useEffect, useId, useLayoutEffect, useRef, useState } from "react";
import { keepChoice } from "../lib/compatibility";
import { uiPrefChanged } from "../lib/ui-prefs";
import { directoryPanelKey, closePanel, openPanel, panelHeld, panelOpener, usePanelHeld, type Panel } from "../lib/panel";
import { activeComposer } from "../lib/links";
import { returnFocus, useEscapeClose } from "../ui/overlay";
import { CHAT_MIN, PANEL_MIN, useLayout } from "../lib/layout";
import { useLingers } from "../lib/lingers";
import { cx } from "../ui/atoms";
import { ResizeHandle } from "../ui/ResizeHandle";
import { afterBack, useCloseOnBack } from "../lib/back-close";
import { panelLabel } from "../lib/page-name";
import { t } from "../i18n";
import { DEPTH } from "./cockpit/motion";

// Files, Git, the file viewer and a link load when one is first opened (#2673): with their viewers (sheets, Office,
// compare, documents) they are a large part of the main bundle no first screen needs.
const FilesPanel = lazy(() => import("./session/FilesPanel").then((m) => ({ default: m.FilesPanel })));
const FileViewerPanel = lazy(() => import("./session/FileViewer").then((m) => ({ default: m.FileViewerPanel })));
const GitPanel = lazy(() => import("./session/GitPanel").then((m) => ({ default: m.GitPanel })));
const PreviewPanel = lazy(() => import("./session/PreviewPanel").then((m) => ({ default: m.PreviewPanel })));
const ReviewPanel = lazy(() => import("./session/ReviewPanel").then((m) => ({ default: m.ReviewPanel })));
const ChangesPanel = lazy(() => import("./session/ChangesPanel").then((m) => ({ default: m.ChangesPanel })));
const LinkPanel = lazy(() => import("./link/LinkPanel").then((m) => ({ default: m.LinkPanel })));
// a lead's Team (#5180): only on a lead's page, outside the first screen
const TeamPanel = lazy(() => import("./chat/TeamPanel").then((m) => ({ default: m.TeamPanel })));
// a session's Side sessions (#7944): the Team panel's layout, in the same chunk
const SidesPanel = lazy(() => import("./chat/TeamPanel").then((m) => ({ default: m.SidesPanel })));
// an Agent's Background tasks (#5421): opened by hand, outside the first screen
const BackgroundPanel = lazy(() => import("./chat/BackgroundPanel").then((m) => ({ default: m.BackgroundPanel })));
const KnowledgePagePanel = lazy(() => import("./knowledge/KnowledgePagePanel").then((m) => ({ default: m.KnowledgePagePanel })));

const WIDTH_KEY = "persona.panelWidth";
const DEFAULT_WIDTH = 600;
// the panel's least and the conversation's least beside it live with the shell's other widths (lib/layout.ts)
export { CHAT_MIN };

/**
 * The width the panel is drawn at: the one asked for (dragged, or remembered), within what leaves the page beside it
 * CHAT_MIN. `room` is the page's width plus the panel's, the part of the shell the two share (the sidebar's is not in
 * it), so a folded or hidden sidebar gives the panel more. Never under PANEL_MIN.
 */
export function panelWidth(want: number, room: number) {
  return Math.round(Math.max(PANEL_MIN, Math.min(want, room - CHAT_MIN)));
}

/** What a panel does wherever it is drawn, also while its code is on its way or did not come. `hidden`: it is there, out of sight. */
export function PanelPage({ hidden, children }: { hidden?: boolean; children: React.ReactNode }) {
  const box = useRef<HTMLDivElement>(null);
  // Back finds a file that is not saved: it has an entry of its own while there is one, so that it asks, and then goes on back
  const held = usePanelHeld();
  const [entry, setEntry] = useState(0); // the Back that asked took its entry: the next one gets its own
  useCloseOnBack(held, () => {
    panelHeld(() => afterBack(() => history.back()));
    setEntry((n) => n + 1);
  }, true, entry);
  // Esc closes it wherever the keyboard is, while it is drawn; from words half written in it, it only leaves the field
  useEscapeClose(!hidden, () => {
    const at = box.current?.querySelector<HTMLInputElement | HTMLTextAreaElement>(":is(textarea, input:not([type=checkbox], [type=radio], [type=range])):focus");
    if (at?.value) at.blur();
    else closePanel();
  });
  // Closed (Back, Esc, its button again): the focus goes back to the button that opened it, else to the message box, not
  // to the page (#5155).
  useEffect(() => {
    const el = box.current!;
    return () => returnFocus(el, panelOpener(), () => activeComposer()?.focus());
  }, []);
  return <div ref={box} className="flex min-h-0 flex-1 flex-col">{children}</div>;
}

/** The panel's column beside the page. */
export function SidePanel({ panel, children }: { panel?: Panel; children: (hidden: boolean) => React.ReactNode }) {
  // ⌘⇧↵ shows only the middle: the panel stays open (its terminal keeps running) but is not drawn
  const maximized = useLayout().maximized;
  // the width asked for; what is drawn is `shown`, which also fits the room there is now (the window, the sidebar).
  // Until the room is measured (or with no page beside it), the old cap: 72% of the window.
  const [width, setWidth] = useState(() => Math.max(PANEL_MIN, Number(localStorage.getItem(WIDTH_KEY)) || DEFAULT_WIDTH));
  const [room, setRoom] = useState(() => innerWidth * 0.72 + CHAT_MIN);
  const shown = panelWidth(width, room);
  const id = useId();
  const aside = useRef<HTMLElement>(null);
  const open = Boolean(panel);
  // Esc pressed twice, the second one is still meant for it, on its way out: it must not stop the turn behind it
  const lately = useLingers(open, DEPTH.duration);
  useEscapeClose(lately && !open, () => {});

  // The page (<main>, the panel's sibling, App.tsx) and the panel share the room: measure it before paint, and again
  // whenever the page's width changes (window resized, sidebar folded / hidden / back). Their sum does not change with
  // the panel's own width, so this does not feed back on itself.
  useLayoutEffect(() => {
    const el = aside.current;
    const main = el?.parentElement?.querySelector<HTMLElement>(":scope > main");
    if (!el || !main) return;
    const measure = () => setRoom(main.getBoundingClientRect().width + el.getBoundingClientRect().width);
    measure();
    if (typeof ResizeObserver === "undefined") return;
    const ro = new ResizeObserver(measure);
    ro.observe(main);
    return () => ro.disconnect();
  }, [open]);

  if (!panel) return null;
  const resize = (w: number) => {
    const next = panelWidth(w, room);
    setWidth(next);
    keepChoice(WIDTH_KEY, String(next));
    uiPrefChanged();
  };
  const reset = () => {
    setWidth(DEFAULT_WIDTH);
    keepChoice(WIDTH_KEY, null);
    uiPrefChanged();
  };
  return (
    <aside
      ref={aside}
      id={id}
      aria-label={panelLabel(panel)}
      className={cx("relative flex w-(--panel-w) shrink-0 flex-col border-l border-line bg-canvas", maximized && "hidden")}
      style={{ "--panel-w": `${shown}px` } as React.CSSProperties}
    >
      {/* the panel is on the right: dragging its left edge left (or ArrowLeft) widens it */}
      <ResizeHandle
        edge="left"
        value={shown}
        min={PANEL_MIN}
        max={panelWidth(Infinity, room)}
        onResize={setWidth}
        onCommit={resize}
        onReset={reset}
        label={t("sidepanel.resize_label")}
        title={t("sidepanel.resize_title")}
        controls={id}
      />
      {children(maximized)}
    </aside>
  );
}

/** Which panel it is, whatever it shows of what it has: another one starts anew. */
export function panelName(p: Panel): string {
  switch (p.kind) {
    case "files": case "git": case "review": return `${p.kind} ${directoryPanelKey(p)}`;
    case "file": return `file ${p.mid}:${p.path}:${p.line ?? ""}-${p.to ?? ""}`;
    case "link": return `link ${p.manager ?? ""} ${p.url}`;
    case "knowledge": return `knowledge ${p.ref}`;
    case "preview": return `preview ${p.mid}/${p.sid}/${p.port ?? ""}${p.path ?? ""}`;
    default: return `${p.kind} ${p.mid}/${p.sid}`;
  }
}

export function PanelBody({ panel: p }: { panel: Panel }) {
  switch (p.kind) {
    case "files":
      return <FilesPanel mid={p.mid} sid={p.sid} cwd={p.cwd} path={p.path} file={p.file} highlight={p.highlight} />;
    case "git":
      return <GitPanel mid={p.mid} sid={p.sid} cwd={p.cwd} at={p.at} />;
    case "review":
      return <ReviewPanel mid={p.mid} sid={p.sid} cwd={p.cwd} scope={p.scope} at={p.at} opened={p} onBack={p.from && (() => openPanel({ kind: "git", mid: p.mid, sid: p.sid, cwd: p.cwd }))} />;
    case "changes":
      return <ChangesPanel mid={p.mid} sid={p.sid} opened={p} />;
    case "file":
      return <FileViewerPanel mid={p.mid} sid={p.sid} path={p.path} cwd={p.cwd} line={p.line} to={p.to} />;
    case "link":
      return <LinkPanel url={p.url} title={p.title} manager={p.manager} />;
    case "team":
      return <TeamPanel mid={p.mid} sid={p.sid} worker={p.worker} at={p.at} />;
    case "sides":
      return <SidesPanel mid={p.mid} sid={p.sid} side={p.side} at={p.at} />;
    case "background":
      return <BackgroundPanel mid={p.mid} sid={p.sid} opened={p} />;
    case "knowledge":
      return <KnowledgePagePanel pageRef={p.ref} title={p.title} category={p.category} />;
    case "preview":
      return <PreviewPanel mid={p.mid} sid={p.sid} cwd={p.cwd} port={p.port} path={p.path} />;
  }
}

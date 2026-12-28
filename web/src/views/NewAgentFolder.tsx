// New agent's second step: the folder on the chosen computer the Agent starts in, in one frame. On top the folder's path,
// typed or pasted: a full path is followed once typing pauses (#9452: its subfolders, or for a partial name the folder it
// is in, keeping the names that start with it), a name narrows the rows. Under it Recent, the folders this computer's
// sessions ran in (a tap picks one), or Browse, the computer's folders (a tap goes in and picks it, the crumbs go back
// up, the house goes home), with a filter over the rows. ↑ ↓ in the path or the filter move through the rows, ↵ takes one.
import { Suspense, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, type KeyboardEvent } from "react";
import { api, enc, errorText, isAbort } from "../lib/api";
import { ago, shortPath } from "../lib/format";
import { lazyPage } from "../lib/lazy-page";
import { folderCrumbs, matchFolders, recentFolders, sameFolder, type NodeRecent, type RecentFolder } from "../lib/new-agent-folders";
import { composing } from "../lib/send-history";
import { startingWith, typedFolder } from "../lib/typed-folder";
import { cx, IconButton, Spinner } from "../ui/atoms";
import { Icon } from "../ui/icons";
import { ListError } from "../ui/ListError";
import { SearchField } from "../ui/SearchField";
import { SegmentedTrack } from "../ui/Segmented";
import { t } from "../i18n";

// naming a new folder for a start in a desktop app (#5480), loaded when such a launcher runs
const NewFolderButton = lazyPage(() => import("./NewAgentDesktop").then((m) => m.NewFolderButton));
const NewFolderNaming = lazyPage(() => import("./NewAgentDesktop").then((m) => m.NewFolderNaming));

/** A computer's answer for one folder (proto.DirList): its subfolders, and the folders its sessions ran in. */
interface Listing {
  path: string;
  parent?: string;
  entries: { name: string; path: string; is_git?: boolean }[];
  /** The computer's recent folders: null (Go's empty list) when it has none; missing from a node too old to list them. */
  recent?: NodeRecent[] | null;
}

type Tab = "recent" | "browse";
type Row = { path: string; name: string; at?: string; git?: boolean };

/** Keeps `row` in sight inside `list` without scrolling anything around it (a sheet's own scroller, iOS's viewport). */
function keepInView(list: HTMLElement, row: HTMLElement) {
  const top = row.offsetTop;
  const bottom = top + row.offsetHeight;
  if (top < list.scrollTop) list.scrollTop = top;
  else if (bottom > list.scrollTop + list.clientHeight) list.scrollTop = bottom - list.clientHeight;
}

export function NewAgentFolder({ open, mid, home, scope, cwd, picked, scratch, browseStart, sessions, onType, onPick, onSubmit, newFolder }: {
  open: boolean;
  /** The computer chosen. */
  mid: string;
  /** Its home folder as the hub knows it; "": not known (its answer for no folder names it). */
  home: string;
  /** Who reads (the owner, the manager): a change reads again, and another one's answer is never shown. */
  scope: string;
  /** The folder field's text. */
  cwd: string;
  /** The field names a directory chosen for this draft. A remembered value starts as a suggestion. */
  picked: boolean;
  /** A start in a desktop app with no folder picked (a temporary session): the field stays empty. */
  scratch: boolean;
  /** Where Browse starts when the field names no folder: "" home, or the desktop app's projects. */
  browseStart: string;
  /** Recent until the computer answers: the folders of the sessions the hub listed for it. */
  sessions: RecentFolder[];
  onType: (text: string) => void;
  onPick: (path: string) => void;
  /** ⌘↵ in the path or the filter: start. */
  onSubmit: () => void;
  /** A start in a desktop app may name a new folder in the folder browsed (NewAgentDesktop.tsx). */
  newFolder?: { naming: boolean; onName: () => void; onCancel: () => void; onUse: (path: string) => void };
}) {
  const id = useId();
  const listId = `${id}-folders`;
  const key = `${scope}\n${mid}`;
  const [tab, setTab] = useState<Tab>("recent");
  // Follow an explicit choice immediately, or a typed path after typing pauses.
  // A remembered path stays in the field until the owner opens Browse or picks it.
  const typed = useRef<string | null>(null);
  const selection = picked ? cwd : "";
  const [follow, setFollow] = useState({ key, text: selection, typed: false });
  useEffect(() => {
    if (!open) {
      setFollow({ key, text: "", typed: false });
      setTab("recent");
      return;
    }
    if (!picked || typed.current !== selection) {
      setFollow({ key, text: selection, typed: false });
      return;
    }
    const timer = setTimeout(() => setFollow({ key, text: selection, typed: true }), 250);
    return () => clearTimeout(timer);
  }, [open, key, picked, selection]);
  const type = (text: string) => {
    typed.current = text;
    setActive(-1);
    setQuery("");
    onType(text);
  };

  // a folder gone into from the list, and the folder it was listed in
  const wentFrom = useRef<{ path: string; parent: string } | null>(null);
  const following = scratch || follow.key !== key ? null : typedFolder(follow.text);
  const start = follow.key === key && tab === "browse" ? browseStart : "";
  const listing = following?.path || start;
  // where to look when that is no folder: for a typed path, beside its last part; for one gone into that cannot be read,
  // the folder it was listed in, where it stays picked; for one filled in (a folder removed since), where Browse starts
  const near = following && (follow.typed ? following.near
    : { path: wentFrom.current?.path === follow.text ? wentFrom.current.parent : start, prefix: "" });
  const nearPath = near?.path;
  const nearPrefix = near?.prefix ?? "";
  const [answer, setAnswer] = useState<{ key: string; dirs: Listing; prefix: string } | null>(null);
  const [failed, setFailed] = useState<{ key: string; reason: string } | null>(null);
  const [loading, setLoading] = useState(false);
  const [reads, setReads] = useState(0);
  // what the computer said of its home when asked for no folder: when the hub did not say
  const [homeSaid, setHomeSaid] = useState<{ key: string; path: string } | null>(null);
  useEffect(() => {
    if (!open || !mid) return;
    const controller = new AbortController();
    const read = (path: string) => api<Listing>(`/machines/${enc(mid)}/dirs?path=${enc(path)}`, { signal: controller.signal });
    setLoading(true);
    read(listing)
      .then((dirs) => ({ dirs, prefix: "" }))
      // the field's path naming no folder (yet): beside it, or where browsing starts
      .catch((error) => {
        if (isAbort(error) || nearPath === undefined) throw error;
        return read(nearPath).then((dirs) => ({ dirs, prefix: nearPrefix }));
      })
      .then(({ dirs, prefix }) => {
        if (controller.signal.aborted) return;
        setAnswer({ key, dirs, prefix });
        setFailed(null);
        if (!listing && dirs.path) setHomeSaid({ key, path: dirs.path });
      })
      .catch((error) => {
        if (controller.signal.aborted || isAbort(error)) return;
        setFailed({ key, reason: errorText(error) });
      })
      .finally(() => { if (!controller.signal.aborted) setLoading(false); });
    return () => controller.abort();
  }, [open, mid, key, listing, nearPath, nearPrefix, reads]);
  const current = answer?.key === key ? answer : null;
  const failure = failed?.key === key ? failed.reason : "";
  const homePath = home || (homeSaid?.key === key ? homeSaid.path : "");

  // a computer that answered with none has none; one too old to list them, or not answered yet, has the sessions' folders
  const recents = useMemo(() => recentFolders(current?.dirs.recent === null ? [] : current?.dirs.recent, sessions), [current, sessions]);
  const [query, setQuery] = useState("");
  // another computer: Recent first, nothing filtered
  useEffect(() => {
    setTab("recent");
    setQuery("");
    typed.current = null;
  }, [mid]);
  // a full path typed is browsed; an emptied field goes back to Recent
  useEffect(() => {
    if (follow.typed) setTab(typedFolder(follow.text) ? "browse" : "recent");
  }, [follow]);
  const listed = current?.dirs.path ?? "";
  const shown: Tab = recents.length ? tab : "browse";
  // a name typed in the path (no full path) narrows the rows as the filter does
  const name = !scratch && !typedFolder(cwd) ? cwd.trim() : "";
  const filter = query.trim() || name;
  const unread = shown === "browse" && Boolean(failure);
  const rows: Row[] = useMemo(() => shown === "recent"
    ? matchFolders(recents, filter, true)
    : unread ? [] : matchFolders(startingWith(current?.dirs.entries, current?.prefix ?? "").map((e) => ({ path: e.path, name: e.name, git: e.is_git })), filter),
  [shown, recents, current, filter, unread]);
  const [active, setActive] = useState(-1);
  const rowsKey = rows.map((r) => r.path).join("\n");
  useEffect(() => setActive(-1), [shown, rowsKey]);
  const list = useRef<HTMLDivElement>(null);
  useLayoutEffect(() => {
    const row = active >= 0 ? list.current?.querySelector<HTMLElement>(`[data-row="${active}"]`) : null;
    if (list.current && row) keepInView(list.current, row);
  }, [active]);

  // a folder picked or gone into is not filtered by what narrowed the list before
  const pick = (path: string) => {
    typed.current = null;
    wentFrom.current = shown === "browse" && current ? { path, parent: current.dirs.path } : null;
    setActive(-1);
    setQuery("");
    onPick(path);
  };
  const goHome = () => {
    setTab("browse");
    pick(homePath || "~");
  };
  const keys = (e: KeyboardEvent<HTMLInputElement>, field: "path" | "filter") => {
    if (composing(e.nativeEvent)) return;
    if (e.key === "ArrowDown" || e.key === "ArrowUp") {
      if (!rows.length) return;
      e.preventDefault();
      setActive((i) => (e.key === "ArrowDown" ? (i + 1) % rows.length : i <= 0 ? rows.length - 1 : i - 1));
    } else if (e.key === "Enter" && (e.metaKey || e.ctrlKey)) {
      e.preventDefault();
      onSubmit();
    } else if (e.key === "Enter") {
      // the row keyed to, else the first one a filter or a typed name leaves, else (a typed path) list it now
      const row = rows[active] ?? (filter ? rows[0] : undefined);
      if (row) {
        e.preventDefault();
        pick(row.path);
      } else if (field === "path" && typedFolder(cwd)) {
        e.preventDefault();
        setFollow({ key, text: cwd, typed: true });
      }
    } else if (e.key === "Escape" && active >= 0) {
      e.preventDefault();
      e.stopPropagation();
      setActive(-1);
    }
  };

  const crumbs = shown === "browse" && current && !unread ? folderCrumbs(current.dirs.path, homePath) : [];
  const trail = useRef<HTMLElement>(null);
  // the folder's own crumb in sight: a long path keeps its end
  useLayoutEffect(() => {
    if (trail.current) trail.current.scrollLeft = trail.current.scrollWidth;
  }, [listed, shown]);
  const naming = Boolean(newFolder?.naming && shown === "browse" && current && !unread);
  // what the rows come from is there: Recent's folders, or the computer's answer for the folder browsed
  const sourced = shown === "recent" || Boolean(current);
  const narrowed = Boolean(filter || (shown === "browse" && current?.prefix));
  const emptyLine = rows.length || !sourced ? "" : narrowed ? t("newagent.no_matching_folders") : shown === "browse" && !naming ? t("newagent.no_subfolders") : "";
  const activeRow = active >= 0 ? `${listId}-${active}` : undefined;
  return (
    <div data-testid="new-agent-folder" className="rounded-card bg-surface shadow-card">
      <div className="flex h-11 items-center gap-2 rounded-t-card border-b border-line px-3 transition-shadow duration-150 focus-within:shadow-[inset_0_0_0_1px_var(--accent)]">
        <Icon name="folder" size={15} className="shrink-0 text-ink-3" />
        <input
          role="combobox"
          aria-expanded
          aria-controls={listId}
          aria-autocomplete="list"
          aria-activedescendant={activeRow}
          aria-label={t("newagent.folder")}
          data-testid="new-agent-folder-path"
          value={scratch ? "" : cwd}
          onChange={(e) => type(e.target.value)}
          onKeyDown={(e) => keys(e, "path")}
          placeholder={t("newagent.folder_placeholder")}
          spellCheck={false}
          autoCapitalize="off"
          autoCorrect="off"
          className="h-full min-w-0 flex-1 bg-transparent font-mono text-meta text-ink outline-none placeholder:font-sans placeholder:text-ink-3"
        />
        {!scratch && cwd && <IconButton icon="x" label={t("newagent.clear_folder")} size={22} iconSize={12} onClick={() => type("")} />}
      </div>
      <div className="flex items-center gap-2 border-b border-line px-2 py-1.5">
        {recents.length > 0 && (
          <SegmentedTrack role="radiogroup" label={t("newagent.folder_view")} className="flex shrink-0 gap-0.5 rounded-control p-0.5" thumbClassName="rounded-chip">
            {(["recent", "browse"] as const).map((v) => (
              <button
                key={v}
                type="button"
                role="radio"
                aria-checked={shown === v}
                data-selected={shown === v}
                data-folder-view={v}
                onClick={() => {
                  if (v === "browse" && !picked && !scratch) setFollow({ key, text: cwd, typed: false });
                  setTab(v);
                }}
                className={cx(
                  "relative z-[1] h-7 rounded-chip px-2.5 text-label leading-tight whitespace-nowrap transition-colors duration-150 pointer-coarse:h-9",
                  shown === v ? "font-medium text-ink" : "text-ink-3 hover:text-ink-2",
                )}
              >
                {t(v === "recent" ? "newagent.recent" : "newagent.browse")}
              </button>
            ))}
          </SegmentedTrack>
        )}
        <IconButton icon="home" label={t("newagent.home_folder")} size={30} iconSize={14} onClick={goHome} className="ml-auto shrink-0" />
        <SearchField
          value={query}
          onChange={setQuery}
          onKeyDown={(e) => keys(e, "filter")}
          placeholder={t("newagent.filter_folders")}
          tone="inset"
          className="w-40 min-w-0 shrink max-sm:w-auto max-sm:flex-1"
        />
      </div>
      {shown === "browse" && (
        <div className="flex h-10 items-center gap-1 border-b border-line pr-2 pl-1.5">
          <nav ref={trail} aria-label={t("newagent.folder_trail")} className="-m-ring min-w-0 flex-1 overflow-x-auto scroll-p-ring p-ring scrollbar-none">
            <ol className="flex items-center whitespace-nowrap">
              {crumbs.map((c, i) => (
                <li key={c.path} className="flex items-center">
                  {i > 0 && <Icon name="chevronRight" size={11} className="mx-0.5 shrink-0 text-ink-3" />}
                  <button
                    type="button"
                    aria-current={i === crumbs.length - 1 ? "location" : undefined}
                    title={c.path}
                    onClick={() => pick(c.path)}
                    className={cx(
                      "touch-hit h-7 rounded-chip px-1.5 text-label transition-colors duration-150 hover:bg-hover",
                      i === crumbs.length - 1 ? "font-medium text-ink" : "text-ink-2 hover:text-ink",
                      c.home && "font-mono",
                    )}
                  >
                    {c.label}
                  </button>
                </li>
              ))}
            </ol>
          </nav>
          {loading && <Spinner size={10} className="shrink-0" />}
          {newFolder && current && !unread && !newFolder.naming && <Suspense fallback={null}><NewFolderButton onClick={newFolder.onName} /></Suspense>}
        </div>
      )}
      {naming && current && newFolder && (
        <Suspense fallback={null}>
          <div className="border-b border-line pt-1.5">
            <NewFolderNaming
              key={current.dirs.path}
              folder={current.dirs.path}
              onCancel={newFolder.onCancel}
              onUse={(made) => {
                typed.current = null;
                wentFrom.current = { path: made, parent: current.dirs.path };
                newFolder.onUse(made);
              }}
            />
          </div>
        </Suspense>
      )}
      {shown === "browse" && failure ? (
        <ListError text={t("newagent.folder_unreadable")} onRetry={() => setReads((n) => n + 1)} />
      ) : (
        <div
          ref={list}
          id={listId}
          role="listbox"
          aria-label={t(shown === "recent" ? "newagent.recent" : "newagent.browse")}
          aria-busy={loading || undefined}
          className={cx("relative max-h-56 overflow-y-auto overscroll-contain p-1 transition-opacity duration-150 max-sm:max-h-48", loading && current && shown === "browse" && "opacity-60")}
        >
          {rows.map((row, i) => {
            const chosen = !scratch && sameFolder(row.path, cwd);
            return (
              <div
                key={row.path}
                id={`${listId}-${i}`}
                role="option"
                aria-selected={chosen}
                data-row={i}
                data-folder={row.path}
                data-active={i === active || undefined}
                title={row.path}
                onClick={() => pick(row.path)}
                className={cx(
                  "flex h-9 cursor-pointer items-center gap-2.5 rounded-control px-2.5 transition-colors duration-100 pointer-coarse:h-11",
                  chosen ? "bg-accent-tint" : i === active ? "bg-hover" : "hover:bg-hover",
                )}
              >
                <Icon name={row.git ? "git" : "folder"} size={14} className={cx("shrink-0", chosen ? "text-ink-2" : "text-ink-3")} />
                <span className={cx("max-w-[60%] shrink-0 truncate text-meta text-ink", chosen && "font-medium")}>{row.name}</span>
                {shown === "recent" ? (
                  <span className="min-w-0 flex-1 truncate font-mono text-submeta text-ink-3">{shortPath(row.path)}</span>
                ) : <span className="flex-1" />}
                {chosen ? (
                  <Icon name="check" size={13} className="shrink-0 text-ink" />
                ) : shown === "recent" ? (
                  row.at && <span className="shrink-0 text-submeta text-ink-3">{ago(row.at, Date.now(), "narrow")}</span>
                ) : (
                  <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
                )}
              </div>
            );
          })}
          {!sourced && (
            // the first answer is on its way: the rows' places, not a spinner in an empty box
            <div aria-hidden data-testid="new-agent-folder-skeleton" className="flex flex-col gap-1 p-1">
              {[0, 1, 2].map((i) => <div key={i} className="h-7 rounded-control bg-field" style={{ opacity: 1 - i * 0.25 }} />)}
            </div>
          )}
          {emptyLine && <p className="px-2.5 py-2.5 text-label text-ink-3">{emptyLine}</p>}
        </div>
      )}
    </div>
  );
}

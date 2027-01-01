// The composer's one panel for + and @ (#5324, cindy's AtMentionPanel, at the owner's request). A typed @ opens it above the
// box, filtered by the text after the @, the keys staying in the box (ComposerPanelHandle). From the + it has a search box
// on top taking the keys: with a mouse it grows out of the box, on a finger's screen it stands above the box, with a ✕.
// Either way it stays off what the chat keeps over the box (PickerMenu). An empty query lists "Add" (files or images, Plan
// mode where the session has modes) and a few of each resource; a typed one every match in one list. The resources are
// Persona's (iOS PromptComposer.swift): files this chat's tools touched and the session's folder (a query with a slash
// browses that folder on the session's computer: `src/` lists src), the hub's workspaces in the Persona assistant, other
// sessions. Picking a folder keeps browsing, a file types `@path `, a workspace or a session becomes a context chip
// (Composer.tsx).
import { useEffect, useImperativeHandle, useMemo, useRef, useState, useSyncExternalStore, type Ref } from "react";
import { hanLang } from "../../lib/fonts";
import { api, enc } from "../../lib/api";
import { stampedHeaders } from "../../lib/manager-choice";
import { PickerMenu, type PickerButton } from "./PickerMenu";
import { useSkillCatalog, type CatalogMemory } from "./useSkillCatalog";
import { SkillDetail, SkillRow } from "./SkillRow";
import { SkillCatalogStatus } from "./SkillCatalogStatus";
import type { FsListing } from "../../lib/files";
import { matchAddresses } from "../../lib/inline-mentions";
import { browseTarget, byPrefix, nameMatches, relPath } from "../../lib/mentions";
import { otherSessions, pageSessions, sessionDetail } from "../../lib/mention-sessions";
import { sessionTitle } from "../../lib/format";
import type { RepositoryMentionRow } from "../../lib/mentions-repositories";
import { modeTitle } from "../../lib/session-actions";
import type { Todo } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { runtimeIdentity, runtimeOrder, runtimeRemoval, SESSIONS_LOOKUP_FEATURE } from "../../lib/runtime-list";
import { SessionList, SESSIONS_LIST_FEATURE } from "../../lib/session-list";
import type { HostWorkspace as Workspace } from "../../lib/workspace-catalog";
import { useStore } from "../../lib/store";
import { useLightLayer } from "../../lib/back-close";
import { hasFinePointer, NARROW, useMedia } from "../../lib/viewport";
import { useComposition } from "../../lib/ime";
import { IconButton } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { useEscapeClose } from "../../ui/overlay";
import { t } from "../../i18n";
import { matchingSkills, type MentionSkill, type SkillSource } from "../../lib/skill-mentions";

export interface AddressRow {
  kind: "address";
  addressKind?: "person" | "assistant";
  id: string;
  name: string;
  detail: string;
  group: string;
  mark: React.ReactNode;
  insert: string;
}

export interface MentionSource {
  /** A closed list of addresses inserts plain text without attaching private context. */
  addresses?: AddressRow[];
  /** The session's folder: relative paths and the first listing start here. */
  cwd?: string;
  /** This chat's draft key ("mid/sid"), left out of the sessions. */
  self?: string;
  /** Restrict directory browsing to inputs supported by a scoped file source. */
  allowsFileQuery?: (query: string) => boolean;
  /** Scheduled prompts have no live session to quote. */
  sessions?: boolean;
  /** Stable file references use the same execution context as the task. */
  referenceFiles?: { machine: string; cwd: string; launcher: string; runtime: string };
  /** The manager that resolved the task's file selection scope. */
  fileManager?: string;
  /** Absolute paths the chat's tools read or wrote, newest first (read when the panel opens). */
  files: () => string[];
  /** Offer the hub's workspaces (GET /workspaces): the Persona assistant, which works on any computer. */
  workspaces?: boolean;
  /** Offer the assistant's bound repositories (GET /assistant/repositories); string names the manager for X-Persona-Manager. */
  repositories?: string | boolean;
  /** Execution catalog. Ordinary Agents use session-owned facts; environment changes invalidate visible rows. */
  skills?: SkillSource;
}

export type MentionRow =
  | AddressRow
  | { kind: "skill"; id: string; skill: MentionSkill }
  | { kind: "file"; id: string; name: string; detail: string; insert: string; dir: boolean }
  | { kind: "workspace"; id: string; name: string; detail: string; workspace: Workspace }
  | { kind: "room"; id: string; name: string }
  | { kind: "task"; id: string; name: string; detail: string; todo: Todo }
  | RepositoryMentionRow
  | { kind: "session"; id: string; name: string; detail: string; session: Session };

/** The panel's own rows: the box's file picker and the session's Plan mode. */
type PanelAction = "attach" | "plan";
export type PanelPick = { kind: "action"; action: PanelAction } | { kind: "row"; row: MentionRow };

export interface ComposerPanelHandle {
  /** A key pressed in the message box while the panel is open from a typed @ (↑ ↓ move, Enter / Tab pick): true when the
   *  panel took it, so the box does nothing else with it. */
  key: (key: string) => boolean;
}

type Entry = { kind: "action"; action: PanelAction; label: string; icon: IconName; hint?: string; checked?: boolean } | { kind: "row"; row: MentionRow };

const NO_SESSIONS: Record<string, Session[]> = {};
const NO_ROWS: Session[] = [];
const MAX_ROWS = 40;
/** An empty query shows this many of each resource (cindy's EMPTY_QUERY_CONTEXT_SECTION_LIMIT); typing finds the rest. */
const EMPTY_PER_GROUP = 3;

function useSessionCatalog(enabled: boolean) {
  const paged = useStore((s) => enabled && s.features?.includes(SESSIONS_LIST_FEATURE));
  const summary = useStore((s) => Boolean(s.features?.includes(SESSIONS_LOOKUP_FEATURE)));
  const catalog = useMemo(() => new SessionList<Session>("/sessions", runtimeIdentity, runtimeOrder, undefined, runtimeRemoval,
    { summary, counts: false }), [summary]);
  const snapshot = useSyncExternalStore(catalog.subscribe, catalog.getSnapshot);
  useEffect(() => {
    if (!paged) return;
    let open = true;
    const read = async () => {
      await catalog.load();
      while (open && catalog.getSnapshot().hasMore) await catalog.more();
    };
    void read().catch(() => {}); // SessionList records the failed read in its snapshot.
    return () => {
      open = false;
      catalog.reset();
    };
  }, [catalog, paged]);
  return snapshot;
}

export interface AssistantMentions {
  references?: (query: string, limit: number) => MentionRow[];
  rows: (query: string) => MentionRow[];
  browsingRows?: (query: string) => MentionRow[];
  loading: boolean;
}

/** The rows for what is typed; the folder listings come from the session's computer (`/fs`), read once per folder while
 *  the panel is open. */
export function useMentionRows(query: string, source: MentionSource | undefined, machineId: string | undefined, skills?: MentionSkill[], assistant?: AssistantMentions): { rows: MentionRow[]; loading: boolean } {
  const sessionsEnabled = Boolean(source && source.sessions !== false);
  const sessions = useStore((s) => (sessionsEnabled ? s.sessions : NO_SESSIONS));
  const listed = useStore((s) => (sessionsEnabled ? s.sessionSummaries : NO_ROWS));
  const conversations = useStore((s) => (sessionsEnabled ? s.assistant?.conversations ?? NO_ROWS : NO_ROWS));
  const machines = useStore((s) => s.machines);
  const catalog = useSessionCatalog(sessionsEnabled);
  const pool = useMemo(() => pageSessions(sessions, [...catalog.rows, ...listed], conversations), [sessions, listed, catalog.rows, conversations]);
  const sessionRows = useMemo<MentionRow[]>(() => {
    const known = new Map(machines?.map((m) => [m.id, m]));
    const machineSearch = (id: string) => {
      const machine = known.get(id);
      return machine ? [machine.name, machine.hostname].join(" ") : id;
    };
    return otherSessions(pool, source?.self, query, machineSearch)
      .filter(s => !assistant?.references || s.origin !== "room")
      .map((s) => ({
        kind: "session", id: `session:${s.machine_id}/${s.session_id}`, name: sessionTitle(s),
        detail: sessionDetail(s, known.get(s.machine_id)?.name || s.machine_id), session: s,
      }));
  }, [pool, source?.self, query, machines, assistant?.references]);
  // Composer remounts this panel when the execution environment changes.
  const cache = useRef(new Map<string, FsListing | null>());
  const [, setTick] = useState(0);
  const [loading, setLoading] = useState(false);
  const files = useMemo(() => source?.files() ?? [], [source]);

  const cwd = source?.cwd;
  const target = source ? browseTarget(query, cwd) : null;
  const taskFiles = Boolean(source?.referenceFiles);
  const fileManager = taskFiles ? source?.fileManager : undefined;
  const dir = !source || !machineId || source.allowsFileQuery?.(query) === false ? null : target ? target.dir : cwd ?? null;
  const cacheKey = dir && (taskFiles ? JSON.stringify([fileManager, machineId, cwd, dir]) : dir);

  useEffect(() => {
    if (!dir || !machineId || !cacheKey || cache.current.has(cacheKey)) return;
    const ac = new AbortController();
    const timer = setTimeout(() => {
      setLoading(true);
      api<FsListing>(`/machines/${enc(machineId)}/fs?path=${enc(dir)}&cwd=${enc(cwd ?? "")}${taskFiles ? "&task_input=1" : ""}`,
        { signal: ac.signal, headers: stampedHeaders(fileManager) })
        .then((l) => { if (!ac.signal.aborted) cache.current.set(cacheKey, l); })
        .catch(() => {
          if (!ac.signal.aborted) cache.current.set(cacheKey, null); // not a folder / unreadable: no rows from it
        })
        .finally(() => {
          if (ac.signal.aborted) return;
          setLoading(false);
          setTick((n) => n + 1);
        });
    }, 120);
    return () => {
      clearTimeout(timer);
      ac.abort();
      setLoading(false);
    };
  }, [cacheKey, dir, machineId, cwd, taskFiles, fileManager]);

  const listing = cacheKey ? cache.current.get(cacheKey) : undefined;
  const rows = useMemo<MentionRow[]>(() => {
    if (!source) return [];
    if (source.addresses) {
      return matchAddresses(source.addresses, query);
    }
    const references = assistant?.references?.(query, query.trim() ? MAX_ROWS : EMPTY_PER_GROUP) ?? [];
    if (target) {
      const entries = (listing?.entries ?? []).filter((e) => nameMatches(e.name, target.filter));
      const ordered = [...byPrefix(entries.filter((e) => e.dir), (e) => e.name, target.filter), ...byPrefix(entries.filter((e) => !e.dir), (e) => e.name, target.filter)];
      const fileRows: MentionRow[] = ordered.slice(0, MAX_ROWS).map((e) => ({
        kind: "file",
        id: `fs:${target.typed}${e.name}`,
        name: e.dir ? `${e.name}/` : e.name,
        detail: target.typed,
        insert: `@${target.typed}${e.name}${e.dir ? "/" : " "}`,
        dir: e.dir,
      }));
      const repoRows = assistant?.browsingRows ? assistant.browsingRows(query) : [];
      return [...references, ...[...fileRows, ...repoRows].slice(0, MAX_ROWS), ...sessionRows];
    }
    const q = query.toLowerCase();
    const out: MentionRow[] = [];
    const used = new Set<string>();
    for (const p of files) {
      const rel = relPath(p, cwd);
      if (q && !rel.toLowerCase().includes(q)) continue;
      used.add(rel);
      const slash = rel.lastIndexOf("/");
      out.push({ kind: "file", id: `used:${p}`, name: rel.slice(slash + 1), detail: slash > 0 ? rel.slice(0, slash) : t("chat-composerpanel.used_files"), insert: `@${rel} `, dir: false });
    }
    const top = (listing?.entries ?? []).filter((e) => nameMatches(e.name, q) && !used.has(e.name));
    for (const e of [...byPrefix(top.filter((x) => x.dir), (x) => x.name, q), ...byPrefix(top.filter((x) => !x.dir), (x) => x.name, q)].slice(0, 12)) {
      out.push({ kind: "file", id: `top:${e.name}`, name: e.dir ? `${e.name}/` : e.name, detail: e.dir ? t("chat-composerpanel.folder") : t("chat-composerpanel.session_dir"), insert: `@${e.name}${e.dir ? "/" : " "}`, dir: e.dir });
    }
    if (assistant) {
      out.push(...assistant.rows(query));
    }
    // A large skill inventory must not crowd the existing resource groups out of the empty panel.
    const matches: MentionRow[] = matchingSkills(skills ?? [], q).map(skill => ({ kind: "skill", id: `skill:${skill.id}`, skill }));
    return [...references, ...matches, ...(q.trim() ? out : firstOfEach(out)).slice(0, MAX_ROWS), ...sessionRows];
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [query, source, listing, cwd, files, assistant, skills, sessionRows]);

  return { rows, loading: Boolean((loading && !listing) || assistant?.loading || catalog.loading || catalog.loadingMore) };
}

/** With an empty query, preview a few files, folders, workspaces and repositories. */
function firstOfEach(rows: MentionRow[]): MentionRow[] {
  const seen = new Map<string, number>();
  return rows.filter((r) => {
    const group = r.id.split(":", 1)[0];
    const n = seen.get(group) ?? 0;
    seen.set(group, n + 1);
    return n < EMPTY_PER_GROUP;
  });
}

export function ComposerPanel({
  from,
  query = "",
  source,
  machineId,
  attach,
  plan,
  onPick,
  onClose,
  handle,
  memory,
  assistant,
}: {
  /** "plus": opened from the + with its own search box; "at": a typed @, filtered by `query`. */
  from: "plus" | "at";
  query?: string;
  source?: MentionSource;
  machineId?: string;
  /** The Add files row: files and images where the session has a computer, images only elsewhere; none when the box is off. */
  attach?: "files" | "images";
  /** The Plan mode check row, where the session has modes. */
  plan?: { on: boolean };
  onPick: (pick: PanelPick) => void;
  /** Esc, Backspace in an empty search, a click outside: `refocus` puts the caret back in the message box. */
  onClose: (refocus: boolean) => void;
  handle?: Ref<ComposerPanelHandle>;
  memory?: CatalogMemory;
  assistant?: AssistantMentions;
}) {
  const [search, setSearch] = useState("");
  const q = from === "plus" ? search : query;
  const searchLabel = t(assistant?.references ? "chat-composerpanel.search_main" : source?.skills ? "chat-composerpanel.search_skills" : "chat-composerpanel.search");
  const browsing = Boolean(source && browseTarget(q, source.cwd));
  const empty = !q.trim();
  const catalog = useSkillCatalog(source?.skills, machineId, source?.cwd, memory);
  const skillStatus = source?.skills ? catalog.status : undefined;
  const { rows, loading } = useMentionRows(q, source, machineId, catalog.catalog?.skills, assistant);

  const entries = useMemo<Entry[]>(() => {
    const actions: Extract<Entry, { kind: "action" }>[] = [];
    if (attach) {
      actions.push({ kind: "action", action: "attach", label: t(attach === "files" ? "chat-composerpanel.add_files" : "chat-composerpanel.add_images"), icon: "clip", hint: attach === "files" ? t("chat-composerpanel.add_files_hint") : undefined });
    }
    if (plan) actions.push({ kind: "action", action: "plan", label: modeTitle("plan"), icon: "list", checked: plan.on });
    const resources: Entry[] = rows.map((row) => ({ kind: "row", row }));
    if (browsing) return resources;
    if (empty) return [...actions, ...resources];
    // a typed query is a resource first: an Add row comes after them, and only when a word of it starts with the query,
    // so `@a` + Enter picks api.ts rather than opening the file picker
    const lq = q.trim().toLowerCase();
    const starts = (label: string) => {
      const l = label.toLowerCase();
      return l.startsWith(lq) || l.split(/[\s…]+/).some((w) => w.startsWith(lq));
    };
    return [...resources, ...actions.filter((a) => starts(a.label))];
  }, [attach, plan, rows, empty, browsing, q]);

  const itemKey = (e: Entry) => e.kind === "action" ? e.action : e.row.id;
  const [selection, setSelection] = useState<{ query: string; id: string }>();
  const current = Math.max(0, selection?.query === q ? entries.findIndex(e => itemKey(e) === selection.id) : 0);
  const setActive = (index: number) => setSelection({ query: q, id: itemKey(entries[index]) });
  const selected = entries[current];
  const skill = selected?.kind === "row" && selected.row.kind === "skill" ? selected.row.skill : undefined;

  const choose = (e: Entry) => {
    if (e.kind === "action") return onPick({ kind: "action", action: e.action });
    // from the +, a folder opens in the search box; from a typed @ the box's token keeps browsing
    if (from === "plus" && e.row.kind === "file" && e.row.dir) return setSearch(e.row.insert.slice(1));
    onPick({ kind: "row", row: e.row });
  };
  const key = (k: string): boolean => {
    if (!entries.length) return false;
    if (k === "ArrowDown" || k === "ArrowUp") {
      setActive((current + (k === "ArrowDown" ? 1 : entries.length - 1)) % entries.length);
      return true;
    }
    if (k === "Enter" || k === "Tab") {
      choose(entries[current]);
      return true;
    }
    return false;
  };
  useImperativeHandle(handle, () => ({ key }));

  // from the +: a press anywhere else closes it (the + itself toggles it). pointerdown, so a touch closes it too: a phone's
  // tap sends no mousedown when the page handles the touch
  const root = useRef<HTMLDivElement>(null);
  useEffect(() => {
    if (from !== "plus") return;
    const down = (e: Event) => {
      const target = e.target as Element | null;
      if (root.current?.contains(target) || target?.closest?.("[data-composer-plus]")) return;
      onClose(false);
    };
    document.addEventListener("pointerdown", down);
    return () => document.removeEventListener("pointerdown", down);
  }, [from, onClose]);
  // on a narrow screen Back closes it too, staying in the chat
  useLightLayer(from === "plus", () => onClose(false), useMedia(NARROW));
  // Esc closes it wherever the keyboard is: on a touch screen its search box does not have it
  useEscapeClose(from === "plus", () => onClose(true));

  // the search box takes the keys at once; not on a touch screen alone, where the focus would raise the keyboard over the rows
  const searchBox = useRef<HTMLInputElement>(null);
  const ime = useComposition();
  useEffect(() => {
    if (from === "plus" && hasFinePointer()) searchBox.current?.focus({ preventScroll: true });
  }, [from]);

  const group = (e: Entry) => {
    if (e.kind === "action") return t("chat-composerpanel.add");
    if (e.row.kind === "address") return e.row.group;
    return t(({ task: "chat-composerpanel.tasks", room: "rooms.people", skill: "chat-composerpanel.skills", file: "chat-composerpanel.files",
      session: "chat-composerpanel.sessions", workspace: "chat-composerpanel.workspaces",
      repository: "chat-composerpanel.repositories" } as const)[e.row.kind]);
  };
  const terms = q.trim().toLowerCase().split(/\s+/).filter(Boolean);
  const highlightedName = (name: string) => {
    const title = name.toLowerCase();
    const match = terms.find((term) => title.includes(term));
    if (!match) return name;
    const start = title.indexOf(match);
    const end = start + match.length;
    return <>{name.slice(0, start)}<mark className="bg-accent-tint text-accent-ink">{name.slice(start, end)}</mark>{name.slice(end)}</>;
  };
  const row = (e: Entry, common: PickerButton) => {
    if (e.kind === "action") {
      return (
        <button key={`action:${e.action}`} {...common} data-panel-action={e.action} aria-checked={e.checked === undefined ? undefined : e.checked} title={e.hint} className="relative flex h-9 w-full items-center gap-2 rounded-control px-2.5 text-left text-sm text-ink [@media(pointer:coarse)]:h-11">
          <Icon name={e.icon} size={14} className="shrink-0" />
          <span className="min-w-0 flex-1 truncate">{e.label}</span>
          {e.checked && <Icon name="check" size={13} className="shrink-0 text-ink" />}
        </button>
      );
    }
    const r = e.row;
    if (r.kind === "address") return (
      <button key={r.id} {...common} data-room-address={r.id} data-address-kind={r.addressKind} className="relative flex h-8 w-full items-center gap-2 rounded-control px-2 text-meta text-ink pointer-coarse:h-11">
        {r.mark}<span lang={hanLang(r.name)} className="min-w-0 truncate font-medium">{highlightedName(r.name)}</span>
        {r.detail && <span className="ml-auto max-w-[48%] shrink-0 truncate text-label text-ink-3">{r.detail}</span>}
      </button>
    );
    if (r.kind === "skill") return <SkillRow skill={r.skill} common={common} />;
    if (r.kind === "session" || r.kind === "task" || r.kind === "room") {
      const detail = r.kind === "room" ? "" : r.detail;
      return (
        <button key={r.id} {...common} aria-label={detail ? `${r.name} · ${detail}` : r.name} className="relative flex min-h-11 w-full items-center gap-2 rounded-control px-2.5 py-1 text-left text-sm text-ink">
          <Icon name={({ task: "todo", session: "chat", room: "users" } as const)[r.kind]} size={16} className="shrink-0 text-ink-3" />
          <span className="grid min-w-0 gap-px">
            <span lang={hanLang(r.name)} className="truncate">{highlightedName(r.name)}</span>
            {detail && <span className="truncate text-xs text-ink-3">{detail}</span>}
          </span>
        </button>
      );
    }
    return (
      <button key={r.id} {...common} title={r.detail ? `${r.name} · ${r.detail}` : r.name} className="relative flex h-9 w-full items-center gap-2 rounded-control px-2.5 text-left text-sm text-ink [@media(pointer:coarse)]:h-11">
        <Icon name={r.kind === "repository" ? "git" : r.kind === "workspace" || r.dir ? "folder" : "file"} size={16} className="shrink-0 text-ink-3" />
        <span lang={hanLang(r.name)} className="min-w-0 truncate">{r.name}</span>
        {r.detail && <span className="ml-auto max-w-[min(240px,50%)] shrink-0 truncate pl-2 text-[12px] text-ink-3">{r.detail}</span>}
      </button>
    );
  };

  return (
    <PickerMenu root={root} mode={from} label={source?.addresses ? t("rooms.mention_list") : t("chat-composerpanel.label")}
      items={entries} current={current} itemKey={itemKey} group={group} onHover={setActive} onPick={choose}
      renderRow={row} title={skill?.name} detail={skill && <SkillDetail skill={skill} />}
      onBlur={(e) => {
        if (from === "plus" && !root.current?.contains(e.relatedTarget as Node | null)) onClose(false);
      }}
      header={from === "plus" && (
        <div className="relative flex shrink-0 items-center gap-1 px-1 pb-1.5">
          <Icon name="search" size={12} className="pointer-events-none absolute top-4 left-3.5 -translate-y-1/2 text-ink-3" />
          <input
            ref={searchBox}
            type="text"
            value={search}
            lang={hanLang(search || searchLabel)}
            data-composer-panel-search
            aria-label={searchLabel}
            placeholder={searchLabel}
            onChange={(e) => setSearch(e.target.value)}
            {...ime.handlers}
            onBlur={ime.onBlur}
            onKeyDown={(e) => {
              if (ime.busy(e.nativeEvent)) {
                // the IME's own Escape (cancelling a candidate) must not reach ChatView's interrupt on the window
                if (e.key === "Escape") e.stopPropagation();
                return;
              }
              if (e.key === "Backspace" && !search) {
                e.preventDefault();
                onClose(true);
                return;
              }
              if (e.key !== "Tab" && key(e.key)) e.preventDefault();
            }}
            className="h-8 min-w-0 flex-1 truncate rounded-full border border-line bg-transparent pr-2 pl-7 text-[13px] text-ink outline-none placeholder:text-ink-3 focus:border-line-strong [@media(pointer:coarse)]:text-[16px]"
          />
          {/* a finger has no Esc: the way out is in sight on a phone and a touch screen */}
          <span className="hidden shrink-0 max-sm:block pointer-coarse:block">
            <IconButton icon="x" size={32} iconSize={14} label={t("chat-composerpanel.close")} onClick={() => onClose(hasFinePointer())} />
          </span>
        </div>
      )}
      empty={!entries.length && skillStatus !== "loading" && (
        <div className="flex h-9 items-center justify-center text-meta text-ink-3">
          {loading ? t("chat-composerpanel.reading_folder") :
            browsing ? t("chat-composerpanel.no_match_in_folder") : t("chat-composerpanel.no_match")}
        </div>
      )}
      footer={<><SkillCatalogStatus status={skillStatus} />
        {from === "at" && !source?.addresses && empty && entries.length > 0 && <div className="mt-1 shrink-0 border-t border-line px-2.5 pt-1.5 pb-1 text-xs text-ink-3">{searchLabel}</div>}
      </>} />
  );
}

import { useAssistantName } from "../lib/assistant-identity";
import { shownManager, useShownManager } from "../lib/manager-choice";
// ⌘K: Beautiful UI's Search, over every agent — and the terminal panes of the computers
// (lib/terminals.ts, the /terminal page's data). `>` first (or ⌘⇧P) is command mode: the registered commands with their
// shortcuts, and whatever other modules add through registerContextCommands (lib/palette.ts). docs/web/web.md"Keyboard shortcuts".
import { useCallback, useEffect, useId, useLayoutEffect, useMemo, useRef, useState, useSyncExternalStore, type ReactNode } from "react";
import { credentialOwner, subscribeCredentialOwner, enc, api } from "../lib/api";
import { machineWithHub } from "../lib/mesh";
import { createPortal } from "react-dom";
import { ago, baseName, sessionDisplayTab, sessionTitle, sessionTitleDetail, shortPath, stateOf, tabLabel } from "../lib/format";
import { inMadeUpFolder, placeWords as sessionPlace } from "../lib/session-place";
import { useHerdrTabName } from "../lib/agents-display";
import { contextCommands, parseQuery, openPaletteWith, setPaletteQuery, usePalette, type PaletteCommand } from "../lib/palette";
import { appCommands, commandKeys, filterCommands, matchPaletteWords, orderGroups, placeHits, SETTINGS_WORDS, terminalHits, urgency, type MachinePanes, type PlaceHit, type PlaceInput, type TerminalHit } from "../lib/palette-search";
import { useNavPages } from "./SidebarParts";
import { TAB_INFO, TABS, WIRING_FEATURE } from "./settings/nav";
import { settingsHref } from "../lib/settings-href";
import { useOwner } from "../lib/owner";
import { useLookOf, useMission } from "./cockpit/mission-context";
import { Mark } from "./cockpit/Row";
import type { EvidenceSnippet } from "../lib/agent-chatlist-filter";
import { SESSIONS_LIST_FEATURE } from "../lib/session-list";
import { AGENT_ARCHIVES_FEATURE } from "../lib/agent-archives";
import { openTask } from "../lib/handoff";
import { isGroup, partnerOf, readersOf, roomName, useRooms } from "../lib/rooms";
import { scoped, useScope } from "../lib/current-assistant";
import { rowAlone, type MissionRow } from "../lib/mission";
import { TODOS_RECENT_FEATURE } from "../lib/rows/wire";
import { useTodoLookup } from "../lib/todo-owner-needs";
import { searchTodos } from "../lib/todo-rows";
import { compareTodosByClosure, type Todo } from "../lib/todos";
import { href, navigate, type Route } from "../lib/router";
import { composing } from "../lib/send-history";
import { useAgentSessions } from "../lib/sessions";
import { PALETTE_RECENT_CHATS, shownChats, useRecentChats } from "../lib/recent-chats";
import { chordParts, handlerOf, runShortcut, SCOPE_LABEL } from "../lib/shortcuts";
import { useStore } from "../lib/store";
import { buildTerminalTree, type PanesResponse } from "../lib/terminals";
import type { Session } from "../lib/types";
import { AgentMark, SessionMark } from "../ui/AgentMark";
import { CARD_OUT, cx, EASE, EXIT_MS, IconButton, Kbd, toast, useExit } from "../ui/atoms";
import { StatusMark } from "../ui/StatusMark";
import { Icon, NavIcon } from "../ui/icons";
import { useEscapeClose, useModalFocus } from "../ui/overlay";
import { useLightLayer } from "../lib/back-close";
import { useOpenTurn } from "../ui/page-turn";
import { BackButton, CLEAR_OF_EDGE, PHONE_PAGE, usePhonePage } from "../ui/PageHead";
import { copyFileMention, FilesHeading, FilesNotice, FileResultRow, openFileHit, usePaletteFiles, type FileRow } from "./palette/FilesSection";
import { AgentConditions } from "./palette/AgentConditions";
import { GroupMark } from "./people/GroupMark";
import { RoomAvatar } from "./people/parts";
import { useSavedSearches, type SavedSearchPanel } from "./palette/SavedSearches";
import type { SavedAgentSearch } from "../lib/saved-agent-searches";
import { runtimeSearchKey, useRuntimeSearch } from "./palette/RuntimeSearch";
import { t } from "../i18n";
import { byTime } from "../lib/times";
import { STATE_LABEL } from "../lib/state-labels";
import { NARROW, PHONE, useMedia } from "../lib/viewport";

interface Hit {
  key: string;
  s: Session;
  to: Route;
  score: number;
  /** An Agent found by what is inside it, not its name, project or computer (#6589): the line that matched, likewise. */
  evidence?: EvidenceSnippet;
}

/** One selectable row of the list: a conversation, a terminal pane, a page ("Go to"), a file
 *  (views/palette/FilesSection.tsx), or (command mode) a command. */
type Row =
  /** `recent`: in "Recently opened" (#2191), `previous` its first, the one ⌘K ⏎ goes back to. */
  | { kind: "session"; key: string; hit: Hit; recent?: boolean; previous?: boolean }
  | { kind: "pane"; key: string; hit: TerminalHit }
  | { kind: "place"; key: string; hit: PlaceHit }
  | { kind: "command"; key: string; cmd: PaletteCommand }
  | { kind: "saved"; key: string; item: SavedAgentSearch }
  | { kind: "task"; key: string; row: MissionRow }
  | FileRow;

// A result row's title, the line under it, and what its end says (a time, "Terminal"), as the Inbox, pane and
// conversation rows write them.
const ROW_TITLE = "block truncate text-[13px] font-medium text-ink";
const ROW_DETAIL = "block truncate text-[11.5px] text-ink-3";
const ROW_END = "shrink-0 text-[11px] text-ink-3";

/** A group's heading above its first row ("Inbox", "Go to"), in a label's capitals; `asWritten`: one that holds a name
 *  (the pane's, the space's), which capitals would rewrite. */
const groupHeadingClass = "px-2.5 pt-2 pb-1 text-[10.5px] font-medium tracking-[0.06em] text-ink-3";
function GroupHeading({ children, asWritten = false }: { children: React.ReactNode; asWritten?: boolean }) {
  return <div className={asWritten ? groupHeadingClass : `${groupHeadingClass} uppercase`}>{children}</div>;
}

/** One row of the list as drawn: the option, and the heading above it when a group starts there. */
interface Section {
  key: string;
  heading: ReactNode;
  row: ReactNode;
}

/** The rows in their groups: a group with a heading is a role=group named by it, so a screen reader hears the
 *  heading with the options and the listbox holds only options and groups. */
function sections(items: Section[], listId: string): ReactNode[] {
  const groups: { key: string; heading: ReactNode; rows: Section[] }[] = [];
  for (const it of items) {
    if (it.heading || !groups.length) groups.push({ key: it.key, heading: it.heading, rows: [] });
    groups[groups.length - 1].rows.push(it);
  }
  return groups.map((g, n) => {
    const rows = g.rows.map((it) => <div key={it.key} role="none">{it.row}</div>);
    if (!g.heading) return <div key={g.key} role="none">{rows}</div>;
    const id = `${listId}-g${n}`;
    return (
      <div key={g.key} role="group" aria-labelledby={id}>
        <div id={id}>{g.heading}</div>
        {rows}
      </div>
    );
  });
}

/** Tasks listed with nothing typed (the open ones), and for a search, which looks through every task there is. */
const TASKS_AT_REST = 7;
const TASKS_FOUND = 20;

/** An Agent's match by its title (starting with what was typed 100, containing it 80), then every word in its folder,
 *  computer or last line (40), until lib/agent-search.ts has loaded. */
function score(s: Session, q: string, machine: string, preferTab = false): number {
  return matchPaletteWords(sessionTitle(s, preferTab), q, [sessionTitle(s, false), s.cwd, s.space_name, s.slot_name, machine, s.last_text].join(" "));
}

const MAIN: Route = { name: "persona" };

/** The Agent "Go back" opens (#2191): the newest opened here, other than the one on the page, that still exists. */
function previousChat(recent: { entries: string[]; current: string }, sessions: Session[]): { s: Session; to: Route } | null {
  const find = (k: string): { s: Session; to: Route } | null => {
    const s = sessions.find((c) => `s:${c.machine_id}/${c.session_id}` === k);
    return s ? { s, to: { name: "session", mid: s.machine_id, sid: s.session_id } } : null;
  };
  const [key] = shownChats(recent.entries, recent.current, (k) => find(k) !== null, 1);
  return key ? find(key) : null;
}

export function Palette({ open: asked, onClose, onNewAgent, pane, route = MAIN }: { open: boolean; onClose: () => void; onNewAgent: () => void; pane?: { mid: string; sid: string }; route?: Route }) {
  // on a phone it is a page of its own
  const page = usePhonePage(), open = useOpenTurn(page !== null, asked);
  const preferTab = useHerdrTabName();
  // what is typed lives in the store (lib/palette.ts): the shortcuts open it in a mode (`>` for commands) and read it
  const owner = useSyncExternalStore(subscribeCredentialOwner, credentialOwner, credentialOwner);
  const manager = useShownManager();
  const scope = JSON.stringify([owner, manager]);
  const account = JSON.stringify([owner]);
  const priorAccount = useRef(account);
  const currentScope = useCallback(() => scope === JSON.stringify([credentialOwner(), shownManager()]), [scope]);
  const q = usePalette().query;
  const setQ = setPaletteQuery;
  const { mode, text } = parseQuery(q);
  const [savedPanel, setSavedPanel] = useState<SavedSearchPanel | null>(null);
  const saved = useSavedSearches(open && mode === "jump", savedPanel);
  const managing = savedPanel?.scope === saved.scope ? savedPanel : null;
  useEffect(() => { if (savedPanel && !managing) setSavedPanel(null); }, [savedPanel, managing]);
  // Both search tools arrive with the opened palette, outside its idle chunk. Their data lifetimes remain
  // independent: saved queries follow the default manager; runtime matches are hub-wide and require typed input.
  const agentSearch = saved.module;
  // `machine:`, `project:`, `is:pinned`, `since:`… speak of Agent sessions: with one, only they are listed (#6589)
  const operators = mode === "jump" && Boolean(agentSearch?.hasSearchOperators(text));
  const [selection, setSelection] = useState<{ query: string; key: string }>({ query: q, key: "" });
  // the highlight under the chosen row: placed at once the first time, then it glides
  const [mark, setMark] = useState<{ top: number; height: number; glide: boolean } | null>(null);
  const sessions = useAgentSessions();
  // the Agents opened here, newest first, and the one on the page (#2191)
  const recentChats = useRecentChats();
  const assistant = useStore((s) => s.assistant);
  const machines = useStore((s) => s.machines);
  const pins = useStore((s) => s.pins);
  const interactions = useStore((s) => s.interactions);
  const bySession = useStore((s) => s.sessions);
  const bounded = useStore((s) => s.features.includes(SESSIONS_LIST_FEATURE));
  const runtimeSearchOn = useStore((s) => s.features.includes("sessions_search"));
  const todosRecentOn = useStore((s) => s.features.includes(TODOS_RECENT_FEATURE));
  const assistantScope = useScope();
  const todoLookup = useTodoLookup();
  const runtimeSearch = useRuntimeSearch({ open: open && !managing, jump: mode === "jump", query: text, capable: runtimeSearchOn, bounded, module: agentSearch, loadError: saved.failed ? t("palette.saved_searches_failed") : "", owner: saved.owner });
  // On-demand hub search for tasks finished more than 3 days ago (omitted from pushed rows under todos_recent_v1).
  const [remoteTodos, setRemoteTodos] = useState<{ key: string; todos: Todo[]; loading: boolean }>({ key: "", todos: [], loading: false });
  const trimmedTodoQuery = text.trim();
  const todoSearchWant = open && !managing && mode === "jump" && !operators && todosRecentOn && Boolean(trimmedTodoQuery);
  const todoSearchKey = todoSearchWant ? JSON.stringify([owner, trimmedTodoQuery]) : "";
  useEffect(() => {
    if (!todoSearchKey) {
      setRemoteTodos((prev) => (prev.key ? { key: "", todos: [], loading: false } : prev));
      return;
    }
    const [, trimmed] = JSON.parse(todoSearchKey) as [string, string];
    const controller = new AbortController();
    const timer = window.setTimeout(() => {
      setRemoteTodos((prev) => (prev.key === todoSearchKey ? { ...prev, loading: true } : { key: todoSearchKey, todos: [], loading: true }));
      void searchTodos(trimmed, TASKS_FOUND, controller.signal).then(
        (todos) => {
          if (!controller.signal.aborted) setRemoteTodos({ key: todoSearchKey, todos, loading: false });
        },
        () => {
          if (!controller.signal.aborted) setRemoteTodos({ key: todoSearchKey, todos: [], loading: false });
        },
      );
    }, 200);
    return () => {
      clearTimeout(timer);
      controller.abort();
    };
  }, [todoSearchKey]);
  const remoteTodoHits = useMemo(
    () => (todoSearchKey && remoteTodos.key === todoSearchKey ? scoped(remoteTodos.todos, assistantScope) : []),
    [todoSearchKey, remoteTodos, assistantScope],
  );
  const remoteTodosLoading = Boolean(todoSearchKey) && (remoteTodos.key !== todoSearchKey || remoteTodos.loading);
  const mission = useMission();
  const lookOf = useLookOf();
  const panesOn = useStore((s) => s.features.includes("terminal_panes")), archives = useStore((s) => s.features.includes(AGENT_ARCHIVES_FEATURE));
  // "Go to" (the Mac's quick open): Persona and every page
  const { pages } = useNavPages();
  // the chats with colleagues and the groups, and with them the page of all of them, once the server has any
  const { rooms, here: roomsHere } = useRooms();
  // the pages come anew each render: kept by what they are, so the list (and the highlight under it) stays put
  const hasAssistant = Boolean(assistant), assistantName = useAssistantName();
  const pagesKey = pages.map((p) => [p.k, p.label, p.icon, href(p.to)].join("\u0001")).join("\n");
  const places = useMemo<PlaceInput[]>(
    () => [
      ...(hasAssistant ? [{ key: "persona", title: t("palette.place_persona"), icon: "main" as const, to: { name: "persona" } as Route }] : []),
      ...pages.map((p) => ({ key: p.k, title: p.label, icon: p.icon, to: p.to })),
      ...(archives ? [{ key: "archives", title: t("agentmenus.archived_agents"), icon: "archive" as const, to: { name: "agent-archives" } as Route }] : []),
      ...(roomsHere ? [{ key: "people", title: t("rooms-people.all_of_them"), icon: "users" as const, to: { name: "people" } as Route }] : []),
    ].map((p) => ({ ...p, words: agentSearch?.placeWords(p.key) ?? "" })),
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `pages` is new each render; pagesKey says what it holds
    [hasAssistant, assistantName, pagesKey, archives, roomsHere, agentSearch],
  );
  // Settings' own pages, found by name once something is typed: Capabilities only where the server serves it
  const wired = useStore((s) => s.features.includes(WIRING_FEATURE)), phone = useMedia(PHONE);
  // the Names page is there only with a manager that keeps the owner's name
  const named = Boolean(useOwner());
  const settingsPlaces = useMemo<PlaceInput[]>(
    () => TABS.filter((k) => (wired || k !== "wiring") && (named || k !== "names")).map((k) => ({ key: `settings:${k}`, title: TAB_INFO[k].label, icon: TAB_INFO[k].icon, to: settingsHref(k, null, phone), within: t("sidebar.nav_settings"), ...SETTINGS_WORDS[k] })),
    [wired, named, phone],
  );
  // each chat found by the names, the assistants and the teams in it, a group by its own name too, once something is typed
  const chatPlaces = useMemo<PlaceInput[]>(() => rooms.flatMap((room) => {
    const them = partnerOf(room), people = isGroup(room) ? readersOf(room) : them ? [them] : [];
    // an invitation nobody took has nobody to find it by
    return isGroup(room) || them ? [{ key: `chat:${room.id}`, title: roomName(room), icon: "users" as const,
      picture: them ? <RoomAvatar room={room.id} person={them} size={18} /> : <GroupMark room={room.id} people={people} size={18} />,
      to: { name: "chat", id: room.id } as Route, words: people.map((one) => [one.name, one.assistant, one.team].join(" ")).join(" "), within: t("rooms-tasks.chat") }] : [];
  }), [rooms]);
  const rows = useRef<(HTMLButtonElement | null)[]>([]);
  const list = useRef<HTMLDivElement>(null);
  // the listbox and its options, for the field's aria-controls / aria-activedescendant
  const listId = useId();
  const optionId = (i: number) => `${listId}-${i}`;

  // Query changes independently start at the first result. Reopening also drops the previous choice and the highlight,
  // while rendering: a frame that measured the old row first would have the highlight glide away from it.
  const [wasOpen, setWasOpen] = useState(open);
  if (wasOpen !== open) {
    setWasOpen(open);
    if (open) {
      setSelection({ query: q, key: "" });
      setMark(null);
    }
  }

  // The terminal panes of the online computers, read when the palette opens (the /terminal page's endpoint).
  const onlineKey = machines.filter((m) => m.online).map((m) => m.id).join("\n");
  const [trees, setTrees] = useState<Record<string, PanesResponse>>({});
  useEffect(() => {
    if (!open || !panesOn || !onlineKey) return;
    let live = true;
    for (const mid of onlineKey.split("\n")) {
      api<PanesResponse>(`/machines/${enc(mid)}/panes`).then(
        (res) => live && setTrees((t) => ({ ...t, [mid]: res })),
        () => {}, // a computer that cannot be read just has no panes here
      );
    }
    return () => {
      live = false;
    };
  }, [open, panesOn, onlineKey]);
  const machinePanes = useMemo<MachinePanes[]>(
    () =>
      machines.flatMap((m) =>
        trees[m.id] ? [{ mid: m.id, machine: machineWithHub(m.id, machines), spaces: buildTerminalTree(trees[m.id], bySession[m.id] ?? []), sessionIds: new Set((bySession[m.id] ?? []).map((x) => x.session_id)) }] : [],
      ),
    [machines, trees, bySession],
  );

  useLayoutEffect(() => {
    if (priorAccount.current !== account) { priorAccount.current = account; onClose(); }
  }, [account, onClose]);
  const found = useMemo((): { rows: Row[]; more: number } => {
    if (mode !== "jump") return { rows: [], more: 0 };
    const query = text.toLowerCase();
    let out: Hit[] = [];
    // an Agent as the list's search found it: its operators, then its name, its project or computer, what is inside it
    const ctx = { machines, pins, interactions, now: Date.now() };
    for (const s of sessions) {
      const found = agentSearch ? agentSearch.agentSearchHit(s, text, ctx, preferTab) : { score: score(s, query, machineWithHub(s.machine_id, machines), preferTab), snippet: undefined };
      if (found.score) out.push({ key: `s:${runtimeSearchKey(s)}`, s, to: { name: "session", mid: s.machine_id, sid: s.session_id }, score: found.score + (stateOf(s) === "offline" ? 0 : 5), evidence: found.snippet });
    }
    // The server's grouped matches and evidence are never matched again against truncated summaries.
    const merged = runtimeSearch.mergeHits?.(out, sessions, runtimeSearch);
    const remoteKeys = merged?.remoteKeys ?? new Set<string>();
    out = merged?.hits ?? out;
    // nothing typed: the Agents opened here come first, newest first, without the one on the page (#2191); the
    // first is the one before it, picked already, so ⌘K ⏎ goes back to it
    // The recent-chat ledger predates tuple render identities. Resolve its existing keys without changing what
    // was recorded; result keys themselves stay stable when a remote-only match later enters the local cache.
    const byKey = new Map(out.map((h) => [`s:${h.s.machine_id}/${h.s.session_id}`, h]));
    const recent = query ? [] : shownChats(recentChats.entries, recentChats.current, (k) => byKey.has(k), PALETTE_RECENT_CHATS);
    const recentRows: Row[] = recent.map((k, i) => ({ kind: "session" as const, key: byKey.get(k)!.key, hit: byKey.get(k)!, recent: true, previous: i === 0 }));
    const recentKeys = new Set(recentRows.map((row) => row.key));
    const all: (Row & { score: number; at: string })[] = [
      ...out.filter((h) => !recentKeys.has(h.key)).map((h) => ({ kind: "session" as const, key: h.key, hit: h, score: h.score, at: h.s.updated_at ?? "" })),
      ...(operators ? [] : terminalHits(machinePanes, text)).map((h) => ({ kind: "pane" as const, key: h.key, hit: h, score: h.score, at: "" })),
    ];
    all.sort((a, b) => b.score - a.score || (a.kind === "session" && b.kind === "session"
      ? urgency(stateOf(a.hit.s)) - urgency(stateOf(b.hit.s)) || (agentSearch ? agentSearch.runtimeOrder(a.hit.s, b.hit.s) : byTime(b.at, a.at))
      : byTime(b.at, a.at)));
    const go = (operators ? [] : placeHits(query ? [...places, ...chatPlaces, ...settingsPlaces] : places, text)).map((h) => ({ kind: "place" as const, key: h.key, hit: h, score: h.score }));
    const savedRows: Row[] = !query && !saved.state.unsupported ? (saved.state.document?.searches ?? []).slice(0, 5).map((item) => ({ kind: "saved", key: `saved:${item.id}`, item })) : [];
    // every task there is, finished ones too: this is where last month's work is found
    const taskQuery = text.trim().toLowerCase().replace(/\s+/g, " ");
    const taskRow = (row: MissionRow, score = 1) => ({ kind: "task" as const, key: `t:${row.id}`, row, score });
    const scoreTask = (row: MissionRow) => {
      const id = row.id.toLowerCase();
      if (taskQuery && (id === taskQuery || id.startsWith(taskQuery))) return 90;
      return matchPaletteWords(row.title, taskQuery, [row.todo!.notes, row.todo!.project, row.todo!.id].join(" "));
    };
    const tasks = operators ? [] : taskQuery
      ? (() => {
        const now = Date.now();
        const hits: (ReturnType<typeof taskRow>)[] = [];
        for (const row of mission.tasks.values()) {
          const s = scoreTask(row);
          if (s) hits.push(taskRow(row, s));
        }
        // Server search matches against untruncated notes; never drop remote hits if lightTodo clipped notes to 180 chars.
        for (const todo of remoteTodoHits) {
          if (mission.tasks.has(todo.id)) continue;
          const row = rowAlone(todo, todoLookup, now);
          hits.push(taskRow(row, scoreTask(row) || 40));
        }
        return hits
          .sort((a, b) => b.score - a.score || Number(a.row.place?.zone === "done") - Number(b.row.place?.zone === "done") || compareTodosByClosure(a.row.todo!, b.row.todo!)).slice(0, TASKS_FOUND);
      })()
      : [...new Set([...mission.needs.map(({ todo }) => todo && mission.tasks.get(todo.id)), ...mission.active, ...mission.waiting])].flatMap((row) => row?.todo ? [taskRow(row)] : []).slice(0, TASKS_AT_REST);
    // Loaded runtime pages stay reachable; other local rows keep a cap, a wider one under a search so that 30 Agents at
    // work are all found. What a search still leaves out is counted under the list.
    const searching = operators || Boolean(query), cap = searching ? 100 : 40;
    let others = 0;
    const window = all.filter((row) => remoteKeys.has(row.key) || others++ < cap);
    return { rows: [...recentRows, ...savedRows, ...orderGroups<Row & { score: number }>([tasks, window, go]).flat()], more: searching ? Math.max(0, others - cap) : 0 };
  }, [mode, text, operators, agentSearch, sessions, machines, pins, interactions, machinePanes, places, chatPlaces, settingsPlaces, recentChats, mission, remoteTodoHits, todoLookup, saved.state.document, saved.state.unsupported, runtimeSearch.hits, runtimeSearch.loaded, runtimeSearch.supported, runtimeSearch.loading, runtimeSearch.loadingMore, runtimeSearch.hasMore, runtimeSearch.error, runtimeSearch.moreError, runtimeSearch.mergeHits, preferTab]);

  // command mode: what other modules offer for here, then the registered commands with their shortcuts
  const commands = useMemo((): Row[] => {
    if (!open || mode !== "command") return [];
    const run = (id: string, digit?: number) => {
      if (!runShortcut(id, { digit })) toast(t("palette.command_unavailable"));
    };
    // Go back to the previous Agent (#2191): the newest opened here other than the one on the page that still exists
    const back = previousChat(recentChats, sessions);
    const extra: PaletteCommand[] = [
      ...(back ? [{ id: "app:previous-chat", title: t("palette.previous_chat"), detail: sessionTitle(back.s, preferTab), section: SCOPE_LABEL.global, icon: "undo" as const, keywords: "back previous last recent 返回 上一个 最近", run: () => navigate(back.to) }] : []), // i18n-ignore: search words in both languages, as PLACE_WORDS
      { id: "app:new-agent", title: t("palette.new_agent"), section: SCOPE_LABEL.global, icon: "plus", keywords: "new agent", run: onNewAgent },
    ];
    const all = [...contextCommands({ route, pane }), ...appCommands({ available: (id) => Boolean(handlerOf(id)), run, machines: machines.map((m) => ({ id: m.id, name: m.name })), extra })];
    return filterCommands(all, text).map((cmd) => ({ kind: "command" as const, key: cmd.id, cmd }));
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `route` is parsed anew each render; its path says it all
  }, [open, mode, text, machines, pane?.mid, pane?.sid, href(route), onNewAgent, recentChats, sessions, preferTab]);
  // the files under the directory of the page (#2438): listed after the conversations and panes
  const files = usePaletteFiles({ open: open && !managing, jump: mode === "jump" && !operators, text, route, pane, machinePanes });
  const shown = useMemo(() => (mode === "command" ? commands : [...found.rows, ...files.rows]), [mode, commands, found.rows, files.rows]);

  // Saved shortcuts can arrive or move while the palette is open. Keep the highlighted identity rather than
  // opening whichever row later happens to occupy that index; a removed choice waits for another arrow press.
  const hasChoice = selection.query === q && selection.key !== "";
  const active = hasChoice ? shown.findIndex((row) => row.key === selection.key) : 0;
  const activeKey = shown[active]?.key;
  const setActive = (index: number) => setSelection({ query: q, key: shown[index]?.key ?? "" });
  useLayoutEffect(() => { if (open && activeKey && !hasChoice) setSelection({ query: q, key: activeKey }); }, [open, q, activeKey, hasChoice]);
  useLayoutEffect(() => {
    const el = rows.current[active];
    setMark((was) => el ? { top: el.offsetTop, height: el.offsetHeight, glide: was !== null } : null);
    if (input.current === document.activeElement) el?.scrollIntoView({ block: "nearest" });
  }, [active, shown]);

  // It leaves as Dialog does (ui/atoms.tsx useExit): a fade and the card back down, showing what it last showed.
  const backdrop = useRef<HTMLDivElement>(null);
  const card = useRef<HTMLDivElement>(null);
  const input = useRef<HTMLInputElement>(null);
  const kept = useRef<ReactNode>(null);
  const keptAt = scope;
  const keptScope = useRef(keptAt);
  if (keptScope.current !== keptAt) kept.current = null;
  keptScope.current = keptAt;
  const exit = useExit(open, EXIT_MS.card, () => [
    backdrop.current?.animate([{ opacity: 1 }, { opacity: 0 }], { duration: EXIT_MS.card, easing: EASE, fill: "forwards" }),
    card.current?.animate(CARD_OUT, { duration: EXIT_MS.card, easing: EASE, fill: "forwards" }),
  ]);
  // a modal for the keyboard (ui/overlay.ts): Tab stays in, and closing gives the focus back to where it was. Called
  // before the effect below, so it notes that place before the field takes the focus.
  useModalFocus(card, open && !managing);
  // Esc closes it wherever the focus is in it (the field, a row Tab reached, the Filter), and only it: a Dialog under it
  // stays open, a menu over it (the Filter's) closes first
  useEscapeClose(open && !managing, onClose);
  // on a narrow screen Back closes it first, as it does the drawer and the sheets (lib/back-close.ts); a pick that goes
  // to a page takes its entry over, and a sheet opened from it (Saved searches, a command's) reuses it
  useLightLayer(open && !managing, onClose, useMedia(NARROW));
  // the field takes the focus on every open (opened again on its way out, it is not mounted anew)
  useEffect(() => {
    if (open && !managing) input.current?.focus({ preventScroll: true });
  }, [open, managing]);

  if (managing && saved.module && saved.model) {
    const finish = (query: string) => { setSavedPanel(null); openPaletteWith(query); };
    return <saved.module.SavedSearchesDialog key={saved.scope} model={saved.model} initialQuery={managing.initialQuery} onReturn={() => finish(managing.returnQuery)} onApply={finish} />;
  }
  if (page ? !open : !exit.mounted) return null;
  const pick = (r: Row) => {
    if (!currentScope()) return;
    if (r.kind === "saved") { setQ(r.item.query); input.current?.focus({ preventScroll: true }); return; }
    onClose();
    if (r.kind === "command") r.cmd.run();
    else if (r.kind === "file") openFileHit(r);
    else if (r.kind === "place") navigate(r.hit.place.to);
    else if (r.kind === "task") openTask(r.row.id, r.row.title);
    else navigate(r.hit.to);
  };
  const manage = (save = false) => {
    if (!saved.module || !saved.model) return;
    setSavedPanel({ scope: saved.scope, returnQuery: q, ...(save ? { initialQuery: text } : {}) });
    onClose();
  };
  const command = mode === "command";
  const label = command ? t("palette.command_palette") : t("palette.search_sessions");
  // On a narrow screen it sits in the part a soft keyboard leaves (--kb-top / --kb-h, lib/viewport.ts), the card no
  // taller than that: the list scrolls its last row above the keyboard. With no keyboard that part is the whole screen
  // and the gap under the card is 0, so a card that fits stays where it was.
  return createPortal(
    <div ref={backdrop} data-closing={exit.leaving || undefined} inert={exit.leaving || undefined} className={page ? cx("z-40", PHONE_PAGE, CLEAR_OF_EDGE) : "fixed inset-0 z-40 flex items-start justify-center bg-black/20 px-4 pt-[14vh] dark:bg-black/45 max-lg:top-(--kb-top) max-lg:bottom-auto max-lg:h-(--kb-h) max-lg:pb-[min(0.75rem,calc(100dvh-var(--kb-h)))]"} style={page ? undefined : { animation: `fade-in var(--dur-state) ${EASE} both` }} onMouseDown={(e) => e.target === e.currentTarget && onClose()}>
      <div ref={card} role="dialog" aria-modal="true" tabIndex={-1} data-shortcut-layer={open || undefined} aria-label={label} className={page ? "flex min-h-0 flex-1 flex-col outline-none" : "w-full max-w-[560px] overflow-hidden rounded-[14px] bg-surface shadow-overlay outline-none max-lg:flex max-lg:max-h-full max-lg:flex-col"} style={page ? undefined : { animation: `slide-up var(--dur-state) ${EASE} both` }}>
        {/* on the way out it shows what it showed when open: closed, the lists below come back empty */}
        {open ? (kept.current = <>
        <div className="flex h-12 shrink-0 items-center gap-2.5 border-b border-line px-4">
          {page && <BackButton to={page.name} onBack={onClose} />}
          {/* a press on the magnifier or beside the words writes here; the buttons after it are their own */}
          <label className="flex min-w-0 flex-1 items-center gap-2.5 self-stretch">
            {!page && <Icon name="search" size={15} className="text-ink-3" />}
            <input
              ref={input}
              role="combobox"
              aria-label={label}
              aria-autocomplete="list"
              aria-expanded={shown.length > 0}
              aria-controls={shown.length > 0 ? listId : undefined}
              aria-activedescendant={shown[active] ? optionId(active) : undefined}
              value={q}
              onChange={(e) => setQ(e.target.value)}
              onKeyDown={(e) => {
                if (composing(e.nativeEvent)) {
                  if (e.key === "Escape") e.stopPropagation(); // it ends the input method's word, not the palette
                  return;
                }
                if (e.key === "ArrowDown" || e.key === "ArrowUp") {
                  e.preventDefault();
                  if (shown.length) setActive(active < 0 ? (e.key === "ArrowDown" ? 0 : shown.length - 1) : (active + (e.key === "ArrowDown" ? 1 : shown.length - 1)) % shown.length);
                } else if (e.key === "Enter") {
                  e.preventDefault();
                  const row = shown[active];
                  if (row?.kind === "file" && (e.metaKey || e.ctrlKey)) {
                    onClose();
                    void copyFileMention(row);
                  } else if (row) pick(row);
                }
              }}
              placeholder={command ? t("palette.command_placeholder") : files.ctx ? t("files-find.searching_placeholder") : t("palette.search_placeholder")}
              className="min-w-0 flex-1 bg-transparent text-[14px] text-ink outline-none placeholder:text-ink-3"
            />
          </label>
          {q && <IconButton icon="x" iconSize={13} size={24} label={t("ui-searchfield.clear")} onClick={() => { setQ(""); input.current?.focus({ preventScroll: true }); }} />}
          {/* the Agents list's filter choices, written into the query as its operators (#6589) */}
          {!command && <AgentConditions query={text} onQuery={(next) => setQ(next && `${next} `)} search={agentSearch} want={saved.retry} sessions={sessions} onDone={() => input.current?.focus({ preventScroll: true })} />}
          {!command && <IconButton icon="book" label={t("palette.saved_searches")} disabled={!saved.module || !saved.model} onClick={() => manage()} />}
          {/* the key hints are for a keyboard: a touch screen has none (#1996) */}
          <span className="contents [@media(pointer:coarse)]:hidden">
            <Kbd>Esc</Kbd>
          </span>
        </div>
        <div ref={list} className={cx("relative overflow-y-auto p-1.5", page ? "min-h-0 flex-1" : "max-h-[52vh]")} onMouseLeave={() => {}}>
          <span aria-hidden className="pointer-events-none absolute inset-x-1.5 rounded-[8px] bg-side-on shadow-(--side-on-edge)" style={{ top: 0, transform: `translateY(${mark?.top ?? 0}px)`, height: mark?.height ?? 0, opacity: mark ? 1 : 0, transition: mark?.glide ? `transform var(--dur-touch) ${EASE}, height var(--dur-touch) ${EASE}` : "none" }} />
          {shown.length > 0 && (
          <div role="listbox" id={listId} aria-label={label}>
          {sections(shown.map((r, i): Section => {
            const ref = (el: HTMLButtonElement | null) => {
              rows.current[i] = el;
            };
            const rowClass = "relative z-10 flex w-full items-center gap-3 rounded-[8px] px-2.5 py-2 text-left [@media(pointer:coarse)]:min-h-11";
            const option = { id: optionId(i), role: "option" as const, "aria-selected": i === active };
            if (r.kind === "command") {
              const c = r.cmd;
              const heading = c.section && c.section !== (shown[i - 1] as Extract<Row, { kind: "command" }> | undefined)?.cmd.section;
              return {
                key: r.key,
                heading: heading ? <GroupHeading asWritten={c.sectionAsWritten}>{c.section}</GroupHeading> : null,
                row: (
                  <button ref={ref} type="button" {...option} onMouseMove={() => setActive(i)} onClick={() => pick(r)} className={rowClass}>
                    <span className="flex size-5 shrink-0 items-center justify-center">{c.icon && <Icon name={c.icon} size={13} className={c.danger ? "text-red" : "text-ink-3"} />}</span>
                    <span className={`min-w-0 flex-1 truncate text-[13px] ${c.danger ? "text-red" : "text-ink"}`}>
                      {c.title}
                      {c.detail && <span className="ml-2 text-[12px] text-ink-3">{c.detail}</span>}
                    </span>
                    {c.chord && (
                      <span className="flex shrink-0 items-center gap-1 [@media(pointer:coarse)]:hidden">
                        {commandKeys(c).map((k, n) => (
                          <Kbd key={n}>{k}</Kbd>
                        ))}
                      </span>
                    )}
                  </button>
                ),
              };
            }
            if (r.kind === "saved") return { key: r.key, heading: shown[i - 1]?.kind !== "saved" ? <GroupHeading>{t("palette.saved_searches")}</GroupHeading> : null,
              row: saved.module ? <saved.module.SavedSearchQuickRow ref={ref} item={r.item} option={option} className={rowClass} onMouseMove={() => setActive(i)} onClick={() => pick(r)} /> : null };
            if (r.kind === "file") {
              const first = (shown[i - 1] as Row | undefined)?.kind !== "file";
              return { key: r.key, heading: first ? <FilesHeading /> : null, row: <FileResultRow ref={ref} row={r} option={option} className={rowClass} onMouseMove={() => setActive(i)} onClick={() => pick(r)} /> };
            }
            if (r.kind === "task") {
              return {
                key: r.key,
                heading: (shown[i - 1] as Row | undefined)?.kind !== r.kind ? <GroupHeading>{t("cockpit.palette_tasks")}</GroupHeading> : null,
                row: (
                  <button ref={ref} type="button" {...option} data-palette-task={r.row.id} onMouseMove={() => setActive(i)} onClick={() => pick(r)} className={rowClass}>
                    <span className="flex size-5 shrink-0 items-center justify-center"><Mark state={lookOf(r.row).state} /></span>
                    <span className="min-w-0 flex-1 truncate text-meta font-medium text-ink">{r.row.title}</span>
                    <span className="shrink-0 text-label text-ink-3">{lookOf(r.row).word}</span>
                  </button>
                ),
              };
            }
            if (r.kind === "place") {
              const heading = (shown[i - 1] as Row | undefined)?.kind !== r.kind;
              return {
                key: r.key,
                heading: heading ? <GroupHeading>{t("palette.group_places")}</GroupHeading> : null,
                row: (
                  <button ref={ref} type="button" {...option} onMouseMove={() => setActive(i)} onClick={() => pick(r)} className={rowClass}>
                    <span className="flex size-5 shrink-0 items-center justify-center">{r.hit.place.picture ?? <NavIcon name={r.hit.place.icon} size={16} className="text-ink-3" />}</span>
                    <span className="min-w-0 flex-1 truncate text-[13px] font-medium text-ink">{r.hit.place.title}</span>
                    {r.hit.place.within && <span className={ROW_END}>{r.hit.place.within}</span>}
                  </button>
                ),
              };
            }
            // the conversations and panes have a heading only after another group ("Recently opened", "Inbox" or "Go to");
            // "Recently opened" has its own
            const before = shown[i - 1] as Row | undefined;
            const prev = before?.kind;
            const recent = r.kind === "session" && r.recent;
            const afterRecent = before?.kind === "session" && before.recent && !recent;
            const sessionsHeading = recent
              ? (i === 0 ? <GroupHeading>{t("palette.group_recent")}</GroupHeading> : null)
              : (i > 0 && ((prev !== "session" && prev !== "pane") || afterRecent) ? <GroupHeading>{t("palette.group_sessions")}</GroupHeading> : null);
            if (r.kind === "pane") {
              const h = r.hit;
              return {
                key: r.key,
                heading: sessionsHeading,
                row: (
                <button ref={ref} type="button" {...option} onMouseMove={() => setActive(i)} onClick={() => pick(r)} className={rowClass}>
                  {h.state !== "shell" && h.agent && <AgentMark agent={h.agent} surface={h.surface} size={14} />}
                  <span className="flex size-5 shrink-0 items-center justify-center">{h.state === "shell" ? <Icon name="terminal" size={13} className="text-ink-3" /> : <StatusMark state={h.state} />}</span>
                  <span className="min-w-0 flex-1">
                    <span className={ROW_TITLE}>{h.title}</span>
                    <span className={ROW_DETAIL}>{[h.trail, h.detail].filter(Boolean).join(" · ")}</span>
                  </span>
                  <span className={ROW_END}>{t("palette.terminal")}</span>
                </button>
                ),
              };
            }
            const h = r.hit;
            const st = stateOf(h.s);
            // an Agent says where it runs, or in a folder made up for it where it works, as its own page does; its folder's
            // path follows, unless the space or the tab (in the line or as the title) already says its last name
            const cli = sessionTitleDetail(h.s, preferTab), computer = machineWithHub(h.s.machine_id, machines);
            const tab = sessionDisplayTab(h.s, preferTab) ? "" : tabLabel(h.s);
            const path = shortPath(h.s.cwd), named = [h.s.space_name, tabLabel(h.s)].includes(baseName(path));
            const meta = [cli, ...inMadeUpFolder(h.s) ? [sessionPlace(h.s, computer)] : [[computer, h.s.space_name, tab].filter(Boolean).join(" › "), named ? "" : path]].filter(Boolean).join(" · ");
            return {
              key: h.key,
              heading: sessionsHeading,
              row: (
              <button ref={ref} type="button" {...option} onMouseMove={() => setActive(i)} onClick={() => pick(r)} className={rowClass}>
                <SessionMark s={h.s} size={14} />
                <span className="flex size-5 shrink-0 items-center justify-center"><StatusMark state={st} /></span>
                <span className="min-w-0 flex-1">
                  <span className="flex min-w-0 items-center gap-1.5">
                    <span className="truncate text-[13px] font-medium text-ink" title={cli || undefined}>{sessionTitle(h.s, preferTab)}</span>
                    {r.previous && <span className="shrink-0 rounded-[5px] bg-field px-1.5 text-[10.5px] text-ink-3 shadow-hairline">{t("palette.previous")}</span>}
                  </span>
                  {h.evidence ? (
                    <span className={ROW_DETAIL} data-evidence={h.evidence.role}>
                      {h.evidence.before}
                      <mark className="rounded-[3px] bg-accent-tint text-ink">{h.evidence.match}</mark>
                      {h.evidence.after}
                    </span>
                  ) : (
                    <span className={ROW_DETAIL}>{meta}</span>
                  )}
                </span>
                <span className={ROW_END}>{st === "offline" ? ago(h.s.updated_at) : STATE_LABEL[st]}</span>
              </button>
              ),
            };
          }), listId)}
          </div>
          )}
          {!command && found.more > 0 && <p className="px-2.5 py-2 text-[11.5px] text-ink-3">{t("palette.more_hits", { count: found.more })}</p>}
          {shown.length === 0 && command && (
            <div className="px-4 py-10 text-center">
              <p className="text-[13px] font-medium text-ink">{t("palette.no_commands")}</p>
              <p className="mt-0.5 text-[12px] text-ink-3">{t("palette.no_commands_hint")}</p>
            </div>
          )}
          {!command && runtimeSearch.Notice && <runtimeSearch.Notice search={runtimeSearch} onReturnFocus={() => input.current?.focus({ preventScroll: true })} />}
          {!command && <FilesNotice status={files.status} text={text} count={files.rows.length} />}
          {shown.length === 0 && !command && files.status !== "loading" && !runtimeSearch.loading && !remoteTodosLoading && !runtimeSearch.error && !runtimeSearch.moreError && saved.module &&
            <saved.module.EmptySearch query={q} onNewAgent={() => { onClose(); onNewAgent(); }} />}
        </div>
        {!command && saved.module && <saved.module.SavedSearchFooter query={text} state={saved.state} onSave={() => manage(true)} />}
        {!command && saved.failed && <div role="alert" className="px-4 py-2 text-xs text-red">{t("palette.saved_searches_failed")} <button type="button" className="text-accent-ink underline" onClick={saved.retry}>{t("palette.saved_searches_retry")}</button></div>}
        <div className="flex items-center gap-3 border-t border-line bg-inset px-4 py-2 text-[11px] text-ink-3 [@media(pointer:coarse)]:hidden">
          <span className="flex items-center gap-1">
            <Kbd>↑</Kbd>
            <Kbd>↓</Kbd> {t("palette.select")}
          </span>
          <span className="flex items-center gap-1">
            <Kbd>↵</Kbd> {command ? t("palette.run") : t("palette.open")}
          </span>
          {shown[active]?.kind === "file" && (
            <span className="flex items-center gap-1">
              <Kbd>{chordParts("Mod+Enter")[0]}</Kbd>
              <Kbd>↵</Kbd> {t("files-find.copy_mention")}
            </span>
          )}
          {!command && (
            <span className="flex items-center gap-1">
              <Kbd>&gt;</Kbd> {t("palette.commands")}
            </span>
          )}
        </div>
        </>) : kept.current}
      </div>
    </div>,
    document.body,
  );
}

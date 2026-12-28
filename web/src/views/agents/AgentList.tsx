// The sidebar's Agents: pins first, then everybody else in groups that fold by the computer and the folder they work in
// (lib/agent-projects.ts), or by when they last did something (lib/agent-times.ts). The menu over the list has both.
// The page holds every row (lib/sessions.ts), so nothing is asked of the hub here.
import { Fragment, memo, useCallback, useEffect, useLayoutEffect, useMemo, useRef, useState, type ComponentProps, type ReactNode, type RefObject } from "react";
import { t } from "../../i18n";
import { flipPin } from "../../lib/agent-actions";
import { AGENT_ARCHIVES_FEATURE, useKnownArchivedIdentities } from "../../lib/agent-archives";
import { isSupervisorRow } from "../../lib/agent-filter";
import { agentLook } from "../../lib/agent-look";
import { agentComputers, inSight, projectKeys, standing, type AgentComputer, type AgentProject } from "../../lib/agent-projects";
import { agentTimes, type AgentTime, type TimeStand } from "../../lib/agent-times";
import { keepAgents, keptAgents } from "../../lib/agents-snapshot";
import { keepChoice, storedValue } from "../../lib/compatibility";
import { computerIcon } from "../../lib/computer-icon";
import { useScoped } from "../../lib/current-assistant";
import { restedFor, sessionTitle } from "../../lib/format";
import { machineWithHub } from "../../lib/mesh";
import { agentKey, NO_PINS, partitionPinnedSessions, UNREAD_PINS } from "../../lib/pins";
import { navigate } from "../../lib/router";
import { runtimeIdentity } from "../../lib/runtime-list";
import { answeredSessions } from "../../lib/session-answers";
import { sessionListState } from "../../lib/session-list-state";
import { placeWords } from "../../lib/session-place";
import { retryFullAgentSessions, useFullAgentSessions } from "../../lib/sessions";
import { onFoldAll } from "../../lib/sidebar-api";
import { sameValue } from "../../lib/stable-lines";
import { selectSidebarMachines } from "../../lib/sidebar-machines";
import { useHubUnreachable, useStore } from "../../lib/store";
import { allSupervisorSessionKeys } from "../../lib/todo-members";
import type { Session } from "../../lib/types";
import { useFolds } from "../../lib/use-folded";
import { Menu, useNow } from "../../ui/atoms";
import { FoldAllButton } from "../../ui/FoldAllButton";
import { lazyOverlay } from "../../ui/LazyOverlay";
import { Icon, type IconName } from "../../ui/icons";
import { ListError } from "../../ui/ListError";
import type { MenuAt } from "../../ui/menu-model";
import { AgentRowMenu } from "../AgentMenus";
import { DeleteSessionDialog, RenameDialog, SessionInfoDialog } from "../chat/SessionDialogs";
import { rowClass, rowKey, type GoFn } from "../SidebarParts";
import { PersonalAgents, SessionRow } from "../SidebarRows";
import { Fold, FoldArrow, Section } from "../SidebarSection";
import { captureSidebarAgentRow, onSidebarAgentRemoval } from "../sidebar-agent-removal";

const ListNotices = memo(lazyOverlay(() => import("./ListNotices").then((m) => m.ListNotices)));

/** Whether somebody is at the list: the pointer or the keyboard. */
const isAt = (list: HTMLElement | null) => Boolean(list && (list.matches(":hover") || list.contains(document.activeElement)));

/** Brings the open row into sight when it is opened elsewhere, and keeps it there until somebody is at the list (what this returns);
 *  one that was pressed here stays where it is. */
function useOpenRow(list: RefObject<HTMLElement | null>, activeKey: string) {
  const follows = useRef(false), was = useRef("");
  useLayoutEffect(() => {
    if (was.current !== activeKey) {
      was.current = activeKey;
      follows.current = !isAt(list.current);
    }
    const row = follows.current && list.current?.querySelector('[data-sidebar-session][aria-current="page"]'), box = list.current?.closest("[data-row-scroller]");
    if (!row || !box) return;
    // not scrollIntoView: it moves whatever else can scroll, a phone's page that is off the screen too
    const at = row.getBoundingClientRect(), view = box.getBoundingClientRect();
    if (at.top < view.top || at.bottom > view.bottom) box.scrollTop += at.top + at.height / 2 - (view.top + view.height / 2);
  });
  return useCallback(() => { follows.current = false; }, []);
}

// What the owner chose in this browser is kept where it always was: the view, and each group's fold.
const BY_TIME = "persona.agentsByTime", FOLD = "sessions-by:runtime:";
/** A group's fold: what it is kept under, and whether it is folded before anybody has chosen. */
type FoldAt = readonly [key: string, initial: boolean];
const timeFold = (time: AgentTime): FoldAt => [`${FOLD}time:${time}`, time === "week" || time === "earlier"];
const projectFold = ({ key }: AgentProject): FoldAt => [`${FOLD}group:${key}`, false];
const NOBODY: never[] = [];
/** A button of the line over the list: as wide as the one for a new Agent, which it stands under. */
const OVER = "touch-hit flex h-full w-(--sidebar-row) shrink-0 items-center justify-center rounded-control text-ink-3 transition-colors duration-(--dur-touch) hover:bg-side-hover hover:text-ink aria-expanded:bg-side-hover aria-expanded:text-ink";
const TIME_ICON: Record<AgentTime, IconName> = { active: "activity", today: "calendar", yesterday: "calendar", week: "calendar", earlier: "history" };

export const AgentList = memo(function AgentList({ activeKey, go, onNavigate }: { activeKey: string; go: GoFn; onNavigate?: () => void }) {
  const { sessions, loaded, error } = useFullAgentSessions(), before = useMemo(() => loaded ? undefined : keptAgents(), [loaded]);
  const all = useScoped(before?.rows.length ? before.rows : sessions);
  const interactions = useStore((s) => s.interactions), answered = useStore((s) => s.answered);
  // the hub names the pins in its own time
  const told = useStore((s) => s.pins), kept = useRef(NO_PINS);
  if (before) kept.current = before.pins;
  const pins = told === UNREAD_PINS ? kept.current : told;
  const todos = useStore((s) => s.todos), supervisors = allSupervisorSessionKeys(todos);
  const known = useStore(selectSidebarMachines), machines = known.length ? known : before?.computers ?? known, lost = useHubUnreachable();
  // out of reach, nothing pretends to go on; while the page only starts, the list stands as it stood
  const cut = useStore((s) => s.conn !== "online") && loaded || lost;
  const archived = useKnownArchivedIdentities();
  const rows = useMemo(() => {
    const list = answeredSessions(all, interactions, answered);
    return archived.size ? list.filter((s) => !archived.has(runtimeIdentity(s))) : list;
  }, [all, interactions, answered, archived]);
  const { pinned, unpinned } = useMemo(() => partitionPinnedSessions(rows, pins), [rows, pins]);
  const away = useMemo(() => new Set(machines.filter((m) => !m.online).map((m) => m.id)), [machines]), order = useMemo(() => machines.map((m) => m.id), [machines]);
  const several = useMemo(() => new Set(rows.map((s) => s.machine_id)).size > 1, [rows]), keyOf = useMemo(() => projectKeys(rows), [rows]);

  useEffect(() => { if (loaded) keepAgents({ rows, computers: machines.map((m) => ({ ...m, name: machineWithHub(m.id, machines) })), pins }); }, [loaded, rows, machines, pins]);

  const scroller = useRef<HTMLDivElement>(null), list = useRef<HTMLDivElement>(null), grouped = useRef<HTMLDivElement>(null), now = useNow(60_000), leave = useOpenRow(list, activeKey);
  const [byTime, setByTime] = useState(() => storedValue(BY_TIME) === "1"), { folded, fold } = useFolds();
  // the lines of those out of sight that are open, by the project's key or, for its projects with nobody in sight, the computer's
  const [open, setOpen] = useState<ReadonlySet<string>>(new Set());
  const toggle = useCallback((key: string) => setOpen((was) => { const next = new Set(was); if (!next.delete(key)) next.add(key); return next; }), []);
  // a computer that could be reached neither on the page before nor since starts folded; one that only blinks, as every release and each
  // new version of its node makes it, moves nothing
  const [met] = useState(() => new Set<string>());
  for (const { id, online } of machines) if (online) met.add(id);
  const computerFold = (id: string): FoldAt => [`${FOLD}group:computer:${id}`, away.has(id) && !met.has(id)];

  const isOpen = useCallback((s: Session) => rowKey(s) === activeKey, [activeKey]);
  // a supervisor reports to the assistant: it is here for the owner only when it asks them something
  const wanted = (s: Session) => isOpen(s) || sessionListState(s) === "needs_you";
  // Group only the rows below the pins.
  const shown = useRef<ReadonlySet<string>>(new Set()), headed = useRef<ReadonlySet<string>>(new Set()), stood = useRef<ReadonlyMap<string, TimeStand>>(new Map());
  const folderPins = useRef(pins.sessions);
  if (!byTime) {
    let returning: Set<string> | undefined;
    if (folderPins.current !== pins.sessions) {
      returning = new Set(folderPins.current);
      for (const key of pins.sessions) returning.delete(key);
      folderPins.current = pins.sessions;
    }
    shown.current = standing(unpinned, shown.current, (s) => isSupervisorRow(s, supervisors) ? wanted(s) : isOpen(s) || inSight(s, now, away.has(s.machine_id)), isAt(grouped.current), (s) => {
      const key = keyOf(s);
      return open.has(key) && (headed.current.has(key) ? !folded(`${FOLD}group:${key}`) : open.has(s.machine_id)) && !(several && folded(...computerFold(s.machine_id)));
    }, returning);
  }
  const listed = shown.current;
  const computers = useMemo(() => byTime ? NOBODY : agentComputers(unpinned.filter((s) => listed.has(agentKey(s)) || !isSupervisorRow(s, supervisors)), keyOf, listed, order), [byTime, unpinned, keyOf, listed, supervisors, order]);
  const times = useMemo(() => {
    if (!byTime) return NOBODY;
    const watched = isAt(grouped.current), was = stood.current;
    const { groups, stands } = agentTimes(unpinned.filter((s) => !isSupervisorRow(s, supervisors) || wanted(s) || watched && was.has(agentKey(s))), { now, away, before: was, watched });
    stood.current = stands;
    return groups;
    // eslint-disable-next-line react-hooks/exhaustive-deps -- `wanted` follows from the rest
  }, [byTime, unpinned, supervisors, now, away, activeKey]);
  useEffect(() => { headed.current = new Set(computers.flatMap((c) => c.projects.map((p) => p.key))); }, [computers]);

  const groups = byTime ? times.map(({ time }) => timeFold(time)) : computers.flatMap((c) => [...(several ? [computerFold(c.id)] : []), ...c.projects.map(projectFold)]);
  // what stands in a folded computer is not in sight, and the button has to change what is
  const anyOpen = byTime || !several ? groups.some((at) => !folded(...at)) : computers.some((c) => !folded(...computerFold(c.id)));
  const foldAll = (shut: boolean) => { fold(groups.map(([key]) => key), shut); if (shut) setOpen(new Set()); };
  const [listMenu, setListMenu] = useState<HTMLElement | null>(null), archives = useStore((s) => s.features.includes(AGENT_ARCHIVES_FEATURE));
  const view = (time: boolean) => { keepChoice(BY_TIME, time ? "1" : "0"); setByTime(time); scroller.current!.scrollTop = 0; };
  const listOptions = useRef<HTMLButtonElement>(null);
  type PinFocus = { session: Session; target?: HTMLElement | null };
  const pinFocus = useRef<PinFocus | null>(null);
  const changePin = (s: Session) => {
    const focus: PinFocus = { session: s };
    if (list.current?.contains(document.activeElement)) pinFocus.current = focus;
    void flipPin(s, () => {
      if (focus.target === document.activeElement) pinFocus.current = focus;
    });
  };
  // A pin move remounts the row. Restore focus after the optimistic move or its rollback.
  useLayoutEffect(() => {
    const focus = pinFocus.current;
    if (!focus) return;
    pinFocus.current = null;
    if (document.activeElement !== document.body && document.activeElement !== focus.target) return;
    const s = focus.session;
    const visible = (selector: string) => [...list.current!.querySelectorAll<HTMLElement>(selector)].filter((el) => !el.closest("[inert]"));
    const row = visible("[data-sidebar-session-key]").find((el) => el.dataset.sidebarSessionKey === agentKey(s));
    const group = byTime ? stood.current.get(agentKey(s))?.time : keyOf(s);
    const sections = visible("section[data-session-group], section[data-session-computer]");
    const project = sections.find((el) => el.dataset.sessionGroup === (byTime ? "time:" + group : group));
    const computer = sections.find((el) => el.dataset.sessionComputer === s.machine_id);
    const heading = (el: HTMLElement | undefined) => el?.querySelector<HTMLElement>(":scope > h2 > [data-group-heading]");
    const earlier = visible("[data-earlier-computer]").find((el) => el.dataset.earlierComputer === s.machine_id);
    focus.target = row ?? heading(project) ?? heading(computer) ?? earlier ?? listOptions.current;
    focus.target?.focus();
  });

  const latest = useRef(foldAll);
  useEffect(() => { latest.current = foldAll; });
  useEffect(() => onFoldAll((shut) => {
    latest.current(shut);
    // the focus does not go away with the row it was on
    if (shut) document.activeElement?.closest("[data-sidebar-agent-groups] > section")?.querySelector<HTMLElement>("[data-group-heading]")?.focus();
  }), []);

  useEffect(() => onSidebarAgentRemoval((key) => captureSidebarAgentRow(scroller.current, key)), []);
  const [menu, setMenu] = useState<{ s: Session; anchor: HTMLElement; at?: MenuAt } | null>(null);
  const [renaming, setRenaming] = useState<Session | null>(null), [deleting, setDeleting] = useState<Session | null>(null), [asked, setAsked] = useState<Session | null>(null);
  const onMenu = useCallback((s: Session, anchor: HTMLElement, at?: MenuAt) => setMenu((was) => was?.anchor === anchor && was.at?.anchor === anchor ? null : { s, anchor, at }), []);

  const computer = (id: string) => machineWithHub(id, machines);
  /** What a computer's heading says of it: its name and kind, whether it can be reached, and after the first minute since when not. */
  const computerSaid = (id: string) => {
    const m = machines.find((x) => x.id === id), reach = !m || cut ? null : m.online ? "here" as const : "away" as const, ago = now - Date.parse(m?.last_seen ?? "");
    return { icon: computerIcon(m), title: computer(id), reach, gone: reach === "away" && !(ago < 60_000) ? [t("sidebar.offline"), ago >= 0 && restedFor(ago)].filter(Boolean).join(" · ") : undefined };
  };
  // a push changes none of what draws a row, so that a group whose Agents stay as they were stays still (Group)
  const litKey = menu ? agentKey(menu.s) : "";
  const draw = useCallback((s: Session, later = false) => {
    const key = agentKey(s);
    return <SessionRow key={key} s={s} active={isOpen(s)} go={go} onMenu={onMenu} lit={litKey === key} place={placeWords(s, several ? machineWithHub(s.machine_id, machines) : "")} away={away.has(s.machine_id)} cut={cut} later={later} />;
  }, [isOpen, go, onMenu, litKey, several, machines, away, cut]);
  /** What a group draws with, and its fold as it stands. */
  const groupProps = (at: FoldAt) => ({ draw, isOpen, away, cut, fold, at: at[0], shut: folded(...at) });
  const nameOf = ({ name, above }: AgentProject) => [name || t("sidebar.no_folder"), above].filter(Boolean).join(" · ");
  const folders = ({ id, projects, old }: AgentComputer) => <>
    {projects.map((project) => <Group key={project.key} {...groupProps(projectFold(project))} data-session-group={project.key} icon="folder" title={nameOf(project)} rows={project.rows} project={project} opened={open.has(project.key)} toggle={toggle} />)}
    {old.length > 0 && <Earlier computer={id} label={t("sidebar.earlier_projects")} count={old.length} open={open.has(id)} onToggle={() => toggle(id)}>{() => old.map((project) => earlierOf(project, nameOf(project), open.has(project.key), toggle, isOpen, draw))}</Earlier>}
  </>;
  return <>
    {/* the line stays for the archived ones: their one way in, when the last Agent here has been archived */}
    {(rows.length > 0 || archives) && <div data-agents-view={byTime ? "time" : "folder"} className="mt-3 flex h-7 items-center pr-2.5 pl-5 [@media(pointer:coarse)]:h-11">
      <span className="min-w-0 flex-1 truncate text-label font-medium text-ink-3">{t("sidebar.agents")}</span>
      {groups.length > 0 && <span data-fold-all className="relative flex h-full"><FoldAllButton label={t(anyOpen ? "sidebar.fold_all" : "sidebar.open_all")} expand={!anyOpen} size={14} onClick={() => foldAll(anyOpen)} className={OVER} /></span>}
      <button ref={listOptions} type="button" aria-label={t("sidebar.list_view")} title={t("sidebar.list_view")} aria-haspopup="menu" aria-expanded={listMenu !== null} onClick={(e) => { const at = e.currentTarget; setListMenu((was) => was ? null : at); }} className={OVER}><Icon name="more" size={16} /></button>
    </div>}
    {/* `relative` keeps what only a screen reader hears inside the list: placed against the column it made the page taller than the
        window, and going to a line of the chat then moved the whole page */}
    <div ref={scroller} data-row-scroller className="sidebar-scroll relative min-h-0 flex-1 overflow-y-auto overscroll-contain px-2.5 pt-1.5 pb-3">
      <div ref={list} data-sidebar-agents onPointerEnter={leave} onFocus={leave}>
        {pinned.map((s) => draw(s))}
        <PersonalAgents activeKey={activeKey} go={go} />
        <div ref={grouped} data-sidebar-agent-groups className="[section+&]:mt-3.5">
          <ListNotices />
          {loaded && !rows.length && !error && !lost && <p className="px-2.5 pt-2 text-label text-ink-3">{t("sidebar.no_agents")}</p>}
          {rows.length || loaded ? byTime ? times.map(({ time, rows }) => (
            <Group key={time} {...groupProps(timeFold(time))} data-session-group={`time:${time}`} icon={TIME_ICON[time]} title={t(`sidebar.time_${time}`)} rows={rows} later={time === "week" || time === "earlier"} />
          )) : computers.map((c) => several ? (
            <Group key={c.id} {...groupProps(computerFold(c.id))} data-session-computer={c.id} {...computerSaid(c.id)} rows={c.projects.flatMap((p) => p.rows)}>
              {() => folders(c)}
            </Group>
          ) : <Fragment key={c.id}>{folders(c)}</Fragment>)
            : lost ? <p className="px-2.5 pt-4 text-label text-ink-3">{t("sidebar.agents_offline")}</p>
            : error ? <div className="pt-2"><ListError text={t("sidebar.agents_read_failed", { error })} onRetry={retryFullAgentSessions} /></div>
            : <p role="status" className="motion-wait px-2.5 pt-4 text-label text-ink-3">{t("sidebar.loading")}</p>}
        </div>
      </div>
    </div>
    {listMenu && <Menu anchor={listMenu} align="right" width={176} onClose={() => setListMenu(null)} items={[
      { key: "folder", label: t("sidebar.list_by_folder"), icon: "folder", radio: true, checked: !byTime, onSelect: () => view(false) },
      { key: "time", label: t("sidebar.list_by_time"), icon: "clock", radio: true, checked: byTime, onSelect: () => view(true) },
      ...(archives ? [{ key: "archived", label: t("agentmenus.archived_agents"), icon: "archive" as const, divider: true, onSelect: () => { navigate({ name: "agent-archives" }); onNavigate?.(); } }] : []),
    ]} />}
    {menu && <AgentRowMenu s={menu.s} anchor={menu.anchor} at={menu.at} onClose={() => setMenu(null)} onPin={changePin} onRename={setRenaming} onDelete={setDeleting} onDetails={setAsked} onNavigate={onNavigate} />}
    {renaming && <RenameDialog open session={renaming} onClose={() => setRenaming(null)} />}
    {asked && <SessionInfoDialog open session={asked} title={sessionTitle(asked)} machineName={computer(asked.machine_id)} onClose={() => setAsked(null)} />}
    {deleting && <DeleteSessionDialog open session={deleting} machineName={computer(deleting.machine_id)} onClose={() => setDeleting(null)} />}
  </>;
});

/** A project's Agents that are out of sight, as the line under it that they open from. */
const earlierOf = (project: AgentProject, label: string, opened: boolean | undefined, toggle: (key: string) => void, isOpen: (s: Session) => boolean, draw: (s: Session, later: boolean) => ReactNode) => project.earlier.length > 0 && (
  <Earlier key={project.key} label={label} count={project.earlier.length} open={Boolean(opened)} onToggle={() => toggle(project.key)}>{() => <Rows of={project.earlier} isOpen={isOpen} draw={(s) => draw(s, true)} />}</Earlier>
);

/** A group, its heading and fold. A push makes every group anew, most of them holding the rows they held before: those are not drawn
 *  again, so everything a group draws comes through its props, compared by what they hold. A computer's folders come as `children`. */
const Group = memo(function Group({ rows, at, shut, fold, draw, isOpen, away, cut, project, opened, toggle, later, children, ...head }: {
  rows: readonly Session[];
  /** Its fold's key, and whether it is folded. */
  at: string; shut: boolean; fold: (keys: readonly string[], shut: boolean) => void;
  draw: (s: Session, later?: boolean) => ReactNode; isOpen: (s: Session) => boolean; away: ReadonlySet<string>; cut: boolean;
  /** A project: its Agents out of sight, and whether their line is open. */
  project?: AgentProject; opened?: boolean; toggle?: (key: string) => void;
  /** Its rows are drawn as they come into view (the days long past). */
  later?: boolean;
  children?: () => ReactNode;
} & Pick<ComponentProps<typeof Section>, "icon" | "title" | "reach" | "gone">) {
  const here = rows.find(isOpen), out = project?.earlier.length;
  const asks = cut ? 0 : rows.filter((s) => sessionListState(s) === "needs_you" && !away.has(s.machine_id)).length;
  const working = cut ? 0 : rows.filter((s) => !away.has(s.machine_id) && agentLook(s, undefined).state === "working").length;
  return (
    <Section {...head} n={rows.length} label={t("sidebar.agent_count", { count: rows.length })}
      asks={asks} working={working} earlier={out} folded={shut} onToggle={() => fold([at], !shut)} kept={here && draw(here)}>
      {children ?? (() => <><Rows of={rows} isOpen={isOpen} draw={(s) => draw(s, later)} />{project && earlierOf(project, t("sidebar.earlier"), opened, toggle!, isOpen, draw)}</>)}
    </Section>
  );
}, sameValue);

const STEP = 100;
/** A group's Agents, a hundred at a time and as far as the one that is open: a folder may hold more than a thousand. */
function Rows({ of, isOpen, draw }: { of: readonly Session[]; isOpen: (s: Session) => boolean; draw: (s: Session) => ReactNode }) {
  const [most, setMost] = useState(STEP), end = Math.max(most, of.findIndex(isOpen) + 1);
  return <>
    {of.slice(0, end).map((s) => draw(s))}
    {of.length > end && <button type="button" onClick={() => setMost(end + STEP)} className={LINE}><FoldArrow open />{t("paged-agents.more")}<span className="tabular-nums">{of.length - end}</span></button>}
  </>;
}

const LINE = rowClass(false, { tone: "text-ink-3", size: "text-label" });
/** Those out of sight, as one quiet line that they open under. */
function Earlier({ computer, label, count, open, onToggle, children }: { computer?: string; label: string; count: number; open: boolean; onToggle: () => void; children: () => ReactNode }) {
  return <>
    <button type="button" data-earlier-computer={computer} aria-expanded={open} onClick={onToggle} className={LINE}>
      <FoldArrow open={open} />
      <span className="min-w-0 truncate">{label}</span>
      <span className="tabular-nums">{count}</span>
    </button>
    <Fold open={open}>{children}</Fold>
  </>;
}

// The rows of the left column: Main, an Agent, and the personal Agents. Each is one line over the whole width, a mark and a name.
import { memo, useCallback, useEffect, useState, useSyncExternalStore, type ReactNode } from "react";
import { hanLang } from "../lib/fonts";
import { t } from "../i18n";
import { isSupervisorRow } from "../lib/agent-filter";
import { agentLook, type AgentLook } from "../lib/agent-look";
import { assignSection, personalHideDeps, personalSessions, providerLabel, removeAgentSession, togglePin, updateAgentPrefs, useAgentList, useAgentPrefs, useGoingIds, usePersonalUnread, type AgentPrefs, type AgentSession } from "../lib/agents";
import { sessionAgent } from "../lib/agent-kind";
import { useHerdrTabName } from "../lib/agents-display";
import { useLeftDraft } from "../lib/drafts";
import { foldedRow } from "../lib/folded-rows";
import { ago, sessionTitle, sessionTitleDetail } from "../lib/format";
import { needsYouCountLabel } from "../lib/needs-you";
import { agentKey } from "../lib/pins";
import { href, type Route } from "../lib/router";
import { draftLine, rowEnd, rowReason } from "../lib/row-line";
import { markSessionAlertViewed, sessionAbnormallyEnded, sessionListState } from "../lib/session-list-state";
import { ariaKeyshortcuts } from "../lib/shortcuts";
import { countSides } from "../lib/side-fold";
import { stateName } from "../lib/state-labels";
import { rememberSessionRow, useStore } from "../lib/store";
import { allSupervisorSessionKeys, memberRoles, supervisorSessions } from "../lib/todo-members";
import type { Todo } from "../lib/todos";
import type { Session } from "../lib/types";
import { useHeldSides } from "../lib/use-child-sessions";
import { useFolded } from "../lib/use-folded";
import { waitLine } from "../lib/waits";
import { cx, Menu, useNow, type MenuItem } from "../ui/atoms";
import { contextMenuProps } from "../ui/context-menu";
import type { MenuAt } from "../ui/menu-model";
import { Icon, NavIcon } from "../ui/icons";
import { AgentMark } from "../ui/AgentMark";
import { StatusMark } from "../ui/StatusMark";
import { AgentAvatar } from "./agents/AgentAvatar";
import { PersonalAgentList } from "./agents/PersonalAgentList";
import { useMissionPart } from "./cockpit/mission-context";
import { MARK, rowClass, type GoFn, type RowMenuFn } from "./SidebarParts";
import { Section } from "./SidebarSection";
import { SidebarSessionStatus, useSessionAlertState, useSessionListRow } from "./SidebarSessionStatus";

const MAIN: Route = { name: "persona" };

/** The main conversation. What waits for the owner there is said here unless it is on the screen (`seen`): there its own tray
 *  has it. A phone's column, and a drawer, lie over it. */
export const PersonaRow = memo(function PersonaRow({ active, seen, go, main, chord }: { active: boolean; seen: boolean; go: GoFn; main?: Session; /** The "Open Persona" shortcut as bound now ("": none). */ chord?: string }) {
  const session = useSessionListRow(main);
  const state = session && sessionListState(session);
  const needs = useMissionPart((mission) => mission.needs.length);
  return (
    <a href={href(MAIN)} onClick={go(MAIN)} aria-current={active ? "page" : undefined} aria-keyshortcuts={chord ? ariaKeyshortcuts(chord) : undefined} className={rowClass(active)}>
      <span className={MARK}><NavIcon name="main" /></span>
      <span className="min-w-0 flex-1 truncate">{t("sidebar.main_chat")}</span>
      {seen ? null : needs > 0 ? (
        <span data-main-needs={needs} title={needsYouCountLabel(needs)} className="flex shrink-0 items-center gap-1.5 text-label text-attention tabular-nums">
          <StatusMark state="needs_you" label={false} /><span aria-hidden>{needs}</span><span className="sr-only">{needsYouCountLabel(needs)}</span>
        </span>
      ) : state === "working" || state === "unread" ? <StatusMark state={state} /> : null}
    </a>
  );
});

/** An Agent's row and its menu: under a right click, a finger that rests on it, and behind a … at its end. That one is there while the pointer or
 *  the keyboard is at the row, while the menu is open, and on the row that is open. It lies in the place of the time, or over the end of a name
 *  that has none, so that nothing moves when it comes; a finger, which has no pointer to bring it, never sees it. */
function WithMenu({ title, active, lit, onMenu, children }: { title: string; active: boolean; lit?: boolean; onMenu: (at: MenuAt, el: HTMLElement) => void; children: (at: { near: boolean; /** What stands at the row's end gives way to the …. */ end: string }) => ReactNode }) {
  const [near, setNear] = useState(false), shown = near || active || Boolean(lit), label = t("sidebar.row_menu", { title });
  return (
    <div className="relative" {...contextMenuProps(onMenu)}
      onPointerEnter={(e) => { if (e.pointerType === "mouse") setNear(true); }} onPointerLeave={() => setNear(false)}
      onFocus={(e) => { if (e.target.matches(":focus-visible")) setNear(true); }} onBlur={(e) => { if (!e.currentTarget.contains(e.relatedTarget)) setNear(false); }}>
      {children({ near, end: shown ? "[@media(hover:hover)]:invisible" : "" })}
      {shown && <span className={cx("pointer-events-none absolute inset-y-px right-px flex items-center rounded-r-control pr-1 pl-5 [@media(hover:none)]:hidden",
        active ? "bg-linear-to-r from-transparent to-side-on to-30%" : "bg-linear-to-r from-transparent to-side-hover to-30%")}>
        <button type="button" data-row-menu aria-label={label} title={label} aria-haspopup="menu" aria-expanded={Boolean(lit)} onClick={(e) => onMenu({ anchor: e.currentTarget }, e.currentTarget)}
          className="pointer-events-auto flex size-6 items-center justify-center rounded-[6px] text-ink-3 focus-ring-inset transition-[background-color,color] duration-(--dur-touch) hover:bg-hover-2 hover:text-ink aria-expanded:bg-hover-2 aria-expanded:text-ink"><Icon name="more" size={15} /></button>
      </span>}
    </div>
  );
}

/** Which of the tasks an Agent is on, or watches over, in a word; "" where it has that task's own name. */
function taskOf(s: Session, title: string, todos: readonly Todo[]): string {
  const key = agentKey(s), watched = supervisorSessions(todos).get(key) ?? (isSupervisorRow(s, allSupervisorSessionKeys(todos)) ? s.completed_todo?.title ?? "" : undefined);
  if (watched !== undefined) return watched ? t("sidebar.supervisor_tag", { title: watched }) : t("sidebar.supervisor_mark");
  const role = memberRoles(todos).get(key), task = s.todo?.title;
  return !task || task === title && !role ? "" : role ? t("sidebar.member_tag", { title: task, role }) : t("sidebar.todo_tag", { title: task });
}

/** An Agent: whose it is, how it stands and its name, and at the end only for how long it has rested. What else there is to know is in its
 *  tip; what can be done with it is in its menu. */
export const SessionRow = memo(function SessionRow({ s: row, active, go, onMenu, lit, place, away, cut, later }: {
  s: Session;
  active: boolean;
  go: GoFn;
  onMenu: RowMenuFn;
  /** Its menu is open. */
  lit?: boolean;
  /** Where it works, in words (lib/session-place.ts). */
  place: string;
  /** Its computer is out of reach. */
  away?: boolean;
  /** So is the hub: nobody knows how it goes on there. */
  cut?: boolean;
  /** One of those a line has just opened: drawn as it comes into view. */
  later?: boolean;
}) {
  // a parent of child sessions stands as the most pressing of them does (#5120, #7944)
  const sides = useHeldSides(row.machine_id, row.session_id, Boolean(row.children?.sides));
  const s = useSessionListRow(foldedRow(row, sides && countSides(sides)));
  const tabName = useHerdrTabName(), title = sessionTitle(s, tabName);
  const alert = useSessionAlertState(s, active);
  const [state, wait] = useMissionPart(({ tasks }): [AgentLook["state"], AgentLook["wait"]] => {
    const look: AgentLook = away ? { state: "offline" } : agentLook(s, tasks.get(s.todo?.id ?? ""));
    return [look.state, look.wait];
  });
  useEffect(() => {
    if (active && sessionAbnormallyEnded(s)) markSessionAlertViewed(s);
    // eslint-disable-next-line react-hooks/exhaustive-deps -- a later end of the same Agent is looked at anew
  }, [active, s.machine_id, s.session_id, s.updated_at, s.completed_at]);
  const now = useNow(60_000, state !== "working" && state !== "needs_you"), end = rowEnd(s, { state, wait }, now);
  const task = useStore((x) => taskOf(s, title, x.todos));
  const draft = draftLine(useLeftDraft(agentKey(s))), { agent, label } = sessionAgent(s);
  const to: Route = { name: "session", mid: s.machine_id, sid: s.session_id };
  return <WithMenu title={title} active={active} lit={lit} onMenu={(at, el) => onMenu(s, el, at)}>{({ near, end: gives }) => (
    <a
      href={href(to)}
      onClick={(e) => {
        if (sessionAbnormallyEnded(s)) markSessionAlertViewed(s);
        rememberSessionRow(row);
        go(to)(e);
      }}
      aria-current={active ? "page" : undefined}
      title={[title, sessionTitleDetail(s, tabName), place, task, away || cut ? t("sidebar.offline") : rowReason(s) || (state === "waits" ? [stateName("waiting"), waitLine(wait, now)].filter(Boolean).join(" · ") : state !== "idle" && stateName(state)), draft].filter(Boolean).join("\n")}
      data-sidebar-session=""
      data-sidebar-session-key={agentKey(s)}
      className={cx(rowClass(active, { lit: lit || near, tone: end && state !== "unread" ? "text-ink-2" : "text-ink" }), "select-none [-webkit-touch-callout:none]",
        later && !active && "[content-visibility:auto] [contain-intrinsic-block-size:var(--sidebar-row)]")}
    >
      <span className={MARK}><AgentMark agent={agent} label={label} size={14} className="text-current" /></span>
      <span className="-ml-0.5 flex w-3 shrink-0 items-center justify-center"><SidebarSessionStatus session={s} look={state} away={away || cut} alert={alert} /></span>
      <span lang={hanLang(title)} className="min-w-0 flex-1 truncate">{title}</span>
      {end && <span data-row-age className={cx("shrink-0 text-label text-ink-3 tabular-nums", gives)}>{end}</span>}
    </a>
  )}</WithMenu>;
});

// Personal agents: the Lark gateway's, with a view menu (group / sort / show), a search field, pins and custom sections. The prefs
// live on the hub so iOS sees the same pins. A row's menu: pin, move to a custom section, remove a section, remove from the list.
function agentRowItems(s: AgentSession, p: AgentPrefs): MenuItem[] {
  const pinned = p.pins.includes(s.id);
  const cur = p.assign[s.id];
  return [
    { key: "pin", label: pinned ? t("sidebar.unpin") : t("sidebar.pin"), icon: "pin", onSelect: () => updateAgentPrefs((x) => togglePin(x, s.id)) },
    ...p.sections.map((sec, i) => ({ key: `sec:${sec.id}`, label: t("sidebar.move_to_group", { name: sec.name }), divider: i === 0, checked: cur === sec.id, onSelect: () => updateAgentPrefs((x) => assignSection(x, s.id, cur === sec.id ? null : sec.id)) })),
    ...(cur ? [{ key: "unsec", label: t("sidebar.remove_from_group"), onSelect: () => updateAgentPrefs((x) => assignSection(x, s.id, null)) }] : []),
    { key: "hide", label: t("lib-agents.remove"), icon: "archive", divider: true, onSelect: () => void removeAgentSession(s, personalHideDeps) },
  ];
}

// memoized: it reads the agents from their own store, so a sessions push does not reach it
export const PersonalAgents = memo(function PersonalAgents(props: { activeKey: string; go: GoFn }) {
  const { loaded, sources } = useAgentList();
  // Keep the subscription mounted while hidden so setup changes can reveal the section without a reload.
  if (!loaded || !sources?.length || sources.some((s) => !s.enabled || ["missing", "disabled", "no_accounts"].includes(s.setup ?? "") || s.accounts?.length === 0)) return null;
  return <PagedPersonalAgents {...props} />;
});

function PagedPersonalAgents({ activeKey, go }: { activeKey: string; go: GoFn }) {
  const prefs = useAgentPrefs();
  const [menu, setMenu] = useState<{ s: AgentSession; at: MenuAt } | null>(null);
  const onMenu = useCallback((s: AgentSession, at: MenuAt) => setMenu({ s, at }), []);
  const [folded, toggle] = useFolded("personal-agents", false, { holds: activeKey.startsWith("a:") });
  const page = useSyncExternalStore(personalSessions.subscribe, personalSessions.getSnapshot, personalSessions.getSnapshot);
  const going = useGoingIds();
  if (!page.loaded || !page.rows.some((s) => !going.has(s.id))) return null;
  return <>
    <Section icon="person" title={t("sidebar.personal_agents")} folded={folded} onToggle={toggle} n={page.total} label={t("sidebar.agent_count", { count: page.total })}>
      {() => <PersonalAgentList renderRow={(s) => (going.has(s.id) ? null : <AgentRow s={s} active={activeKey === `a:${s.id}`} go={go} lit={menu?.s.id === s.id} onMenu={onMenu} />)} />}
    </Section>
    {menu && <Menu anchor={menu.at.anchor ?? null} point={menu.at.point} onClose={() => setMenu(null)} align="right" width={200} items={agentRowItems(menu.s, prefs)} />}
  </>;
}

export const AgentRow = memo(function AgentRow({ s, active, go, lit, onMenu }: { s: AgentSession; active: boolean; go: GoFn; /** Its menu is open. */ lit?: boolean; onMenu: (s: AgentSession, at: MenuAt) => void }) {
  const unread = usePersonalUnread(s);
  const to: Route = { name: "agents", id: s.id }, title = s.title || t("lib-format.untitled_session");
  return <WithMenu title={title} active={active} lit={lit} onMenu={(at) => onMenu(s, at)}>{({ near, end }) => (
    <a href={href(to)} onClick={go(to)} aria-current={active ? "page" : undefined} title={`${title} · ${providerLabel(s.provider)}`}
      className={cx(rowClass(active, { lit: lit || near, tone: unread ? "text-ink" : undefined }), "select-none [-webkit-touch-callout:none]")}>
      <span className={MARK}><AgentAvatar s={s} size={16} /></span>
      <span lang={hanLang(title)} className="min-w-0 flex-1 truncate">{title}</span>
      {unread ? <span className={cx("flex shrink-0", end)}><StatusMark state="unread" /></span>
        : s.rankTimeMs > 0 && <span className={cx("shrink-0 text-label text-ink-3 tabular-nums", end)}>{ago(s.rankTimeMs)}</span>}
    </a>
  )}</WithMenu>;
});

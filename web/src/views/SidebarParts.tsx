// What the sidebar's files share: a row's look, its key and click, and its pages. It imports none of them (Sidebar, SidebarRows,
// SidebarSection, SidebarRail).
import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { t } from "../i18n";
import { connPhase } from "../lib/connection";
import { isMainSession } from "../lib/conversation-role";
import { scoped, useScope } from "../lib/current-assistant";
import { useExtensionSlot } from "../lib/extension-slots";
import { foldRows } from "../lib/folded-rows";
import { NAV_PAGES, extensionNavKey, sidebarActiveKey } from "../lib/persona-nav";
import { agentKey } from "../lib/pins";
import { navigate, type Route } from "../lib/router";
import { resolveTab } from "../lib/session-tree";
import { useStore, type State } from "../lib/store";
import type { Session } from "../lib/types";
import { cx, type MenuItem } from "../ui/atoms";
import type { IconName } from "../ui/icons";
import type { MenuAt } from "../ui/menu-model";
import { navIcon, pageRoute } from "./extensions/ExtensionNavigation";

/** A row of the column, or the button of one: lit under the pointer, a plate while what it leads to has the middle. */
export const rowClass = (active: boolean, { lit, tone = "text-ink-2", size = "text-meta max-sm:text-reading" }: { lit?: boolean; tone?: string; size?: string } = {}) =>
  cx("sidebar-row flex w-full items-center gap-2 rounded-control px-2.5 text-left focus-ring-inset transition-[background-color,box-shadow,color] duration-(--dur-touch)", size,
    active ? "sidebar-row-float text-ink" : lit ? "bg-side-hover text-ink" : cx(tone, "hover:bg-side-hover hover:text-ink focus-visible:bg-side-hover active:bg-hover-2"));
/** Where a row's mark or icon stands: the centres are one line from the head to the last row, and the dock's (dock.css). */
export const MARK = "flex w-4 shrink-0 items-center justify-center";

/** Machine rows available to resolve a `/t/…` route: the complete rows cached for that machine (exact lookups, clicked
 *  rows, or a non-paging hub), followed by summary rows not already among them, folded like `useAgentSessions`. */
function tabRows(s: Pick<State, "sessions" | "sessionSummaries">, mid: string): Session[] {
  const complete = s.sessions[mid] ?? [];
  const seen = new Set(complete.map((row) => row.session_id));
  const combined = [...complete, ...s.sessionSummaries.filter((row) => row.machine_id === mid && !seen.has(row.session_id))];
  const visible = combined.some((row) => row.hidden_by_directory) ? combined.filter((row) => !row.hidden_by_directory) : combined;
  return foldRows(visible).filter((row) => !row.assistant);
}

/** The row that is lit: whoever has the middle. A tab's page is the pane it shows. */
export function useActiveKey(route: Route): string {
  return useStore((s) => {
    if (route.name !== "tab") return sidebarActiveKey(route);
    const pane = resolveTab(tabRows(s, route.mid), route);
    return pane ? rowKey(pane) : route.sid ? rowKey({ machine_id: route.mid, session_id: route.sid }) : "";
  });
}

// One function for the component's life, so the rows given it skip a re-render (memo); a click still calls the
// latest onNavigate (the phone's drawer closing).
export function useGo(onNavigate?: () => void): GoFn {
  const latest = useRef(onNavigate);
  useLayoutEffect(() => {
    latest.current = onNavigate;
  });
  return useCallback(
    (to: Route, open?: () => boolean) => (e: React.MouseEvent) => {
      if (e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0) return;
      e.preventDefault();
      // `open`: a row that may open more than its route (Main Chat: the page its conversation kept, #13164)
      if (!open?.()) navigate(to);
      latest.current?.();
    },
    [],
  );
}

/** One of the pages in the assistant's menu ("Inbox" … "Settings", and the extensions'). `hint`: what is worth saying of it, at the end
 *  of its line. */
export type NavPage = { k: string; to: Route; icon: IconName; label: string; hint?: string };

type ScheduleModel = typeof import("../lib/schedule-tasks");
let scheduleModel: ScheduleModel | undefined;

function useActiveSchedules(): number | null {
  const [model, setModel] = useState(() => scheduleModel);
  const [active, setActive] = useState<number | null>(null);
  useEffect(() => {
    if (model) return model.followActiveSchedules(setActive);
    let mounted = true;
    // Start with the shell, so the schedule page need not mount, and keep its reader out of the app bundle.
    void import("../lib/schedule-tasks").then((loaded) => {
      scheduleModel = loaded;
      if (mounted) setModel(loaded);
    }, () => {});
    return () => { mounted = false; };
  }, [model]);
  return active;
}

/** The pages and the connection, for the sidebar, the dock and ⌘K. What needs the owner is counted on the mission rail, not on a
 *  page. */
export function useNavPages() {
  const phase = connPhase(useStore((s) => s.conn), useStore((s) => s.link));
  // the counts are the current assistant's. Numbers, not the computers: a push of a computer's load or memory leaves them
  // equal and doesn't draw the sidebar again.
  const scope = useScope();
  const online = useStore((s) => scoped(s.machines, scope).filter((m) => m.online).length);
  const total = useStore((s) => scoped(s.machines, scope).length);
  const assistant = useStore((s) => s.assistant), panes = useStore((s) => s.features.includes("terminal_panes"));
  const schedules = useActiveSchedules();
  const extensionPages = useExtensionSlot("nav_page"), extensionCards = useExtensionSlot("overview_card").length > 0;

  const page: Record<(typeof NAV_PAGES)[number], NavPage[]> = {
    inbox: [{ k: "inbox", to: { name: "inbox" }, icon: "inbox", label: t("sidebar.nav_inbox") }],
    routines: [{ k: "routines", to: { name: "routines" }, icon: "routines", label: t("sidebar.nav_routines"), hint: schedules ? t("sidebar.routines_active_count", { count: schedules }) : undefined }],
    machines: [{ k: "machines", to: { name: "machines" }, icon: "machine", label: t("sidebar.nav_machines"), hint: online < total ? `${online}/${total}` : undefined }],
    terminal: panes ? [{ k: "terminal", to: { name: "terminal" }, icon: "terminal", label: t("sidebar.nav_terminal") }] : [],
    // the extensions' cards: a page only while there are some
    home: extensionCards ? [{ k: "home", to: { name: "home" }, icon: "extension", label: t("sidebar.nav_home") }] : [],
    extensions: extensionPages.map((u) => ({ k: extensionNavKey(u.extension, u.id), to: pageRoute(u.extension, u.id), icon: navIcon(u.icon), label: u.title, hint: u.badge?.text || undefined })),
    settings: [{ k: "settings", to: { name: "settings" }, icon: "gear", label: t("sidebar.nav_settings") }],
  };
  return { phase, online, total, main: assistant?.conversations.find((c) => isMainSession(assistant, c.session_id)), pages: NAV_PAGES.flatMap((k) => page[k]) };
}

/** The pages as rows of the assistant's menu. A choice opens the page, then `onNavigate` (a drawer closes). */
export const pageItems = (pages: readonly NavPage[], activeKey: string, onNavigate?: () => void): MenuItem[] => pages.map((p) => ({
  key: p.k, label: p.label, icon: p.icon, hint: p.hint, checked: p.k === activeKey || undefined, divider: p.k === "settings", onSelect: () => { navigate(p.to); onNavigate?.(); },
}));

/** The key of an Agent's row among the rows a route can light (`useActiveKey`): sidebarActiveKey's for a session. */
export const rowKey = (s: Pick<Session, "machine_id" | "session_id">) => `s:${agentKey(s)}`;
/** A row's click: goes to `to`, unless `open` opened what the row stands for itself (true). */
export type GoFn = (to: Route, open?: () => boolean) => (e: React.MouseEvent) => void;
/** `at`: where a right click, a held finger or the menu key opened it. */
export type RowMenuFn = (s: Session, anchor: HTMLElement, at?: MenuAt) => void;

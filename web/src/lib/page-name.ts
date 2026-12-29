// What a page is called: on the browser's tab, and in a bar as the way back to it.
import { t } from "../i18n";
import { agentTitle } from "./agent-title";
import type { ChatStep } from "./entry";
import type { Panel } from "./panel";
import { peekRoom, roomName } from "./rooms";
import { routeOf, type Route } from "./router";
import type { State } from "./store";

/** An Agent's title as its row in the sidebar has it, so that several open tabs, the history and bookmarks tell them apart; ""
 *  until its row is in. */
export const paneTitle = (s: State, mid: string, sid: string, preferTab?: boolean) => agentTitle(s, mid, sid, preferTab) ?? "";

/** A page's name over the one it stands on. */
export function pageTitle(route: Route, extension?: string): string {
  switch (route.name) {
    case "profile": return t("app.title_profile");
    case "welcome": return t("app.title_welcome");
    case "inbox": return t("app.title_inbox");
    case "request": return t("app.title_request");
    case "routines": return t("app.title_routines");
    case "people": return t("app.title_people");
    case "todos": return t("app.title_todos");
    case "machines": case "machine": return t("app.title_machines");
    case "space": return route.space;
    case "settings": return t("app.title_settings");
    case "agents": return t("app.title_agents");
    case "agent-archives": return t("app.title_agent_archives");
    case "extension": return extension || t("app.title_extension");
    default: return t("app.title_home");
  }
}

export function panelLabel({ kind }: Pick<Panel, "kind">) {
  return kind === "git" ? "Git" : t(`sidepanel.${kind === "file" ? "files" : kind}`);
}

/** One of the pages that can lie on each other (lib/phone-pages.ts). */
export type Place = { route: Route } | { task: string; title?: string } | { chat: ChatStep } | { panel: Panel["kind"] | "tasks" | "sidebar" | "inspector" };

export function placeName(s: State, place: Place, preferTab?: boolean): string {
  if ("task" in place) return s.todos.find((x) => x.id === place.task)?.title.trim() || place.title || t("assistant-tasks.task_fallback");
  if ("chat" in place) {
    if (place.chat.view === "tasks") return t("rooms-tasks.tasks_in_chat");
    const room = peekRoom(place.chat.id);
    return room ? roomName(room) : t("rooms-tasks.chat");
  }
  if ("panel" in place) switch (place.panel) {
    case "tasks": return t("cockpit.palette_tasks");
    case "sidebar": return t("lib-use-shortcuts.sidebar");
    case "inspector": return t("cockpit.inspector_title");
    default: return panelLabel({ kind: place.panel });
  }
  const { route } = place;
  switch (route.name) {
    case "persona": return t("sidebar.main_chat");
    case "chat": {
      const room = peekRoom(route.id);
      return room ? roomName(room) : t("app.title_chat");
    }
    case "session": case "tab": return paneTitle(s, route.mid, route.sid ?? "", preferTab) || "Agent";
    case "agent-draft": return "Agent";
    case "terminal": return t("terminal-terminalpage.terminals");
    case "not-found": return t("app.title_not_found");
    default: return pageTitle(route);
  }
}

export const placeAt = (path: string): { route: Route } => ({ route: routeOf(path) });

import { assistantPath } from "./compatibility";
// A tiny history router: the hub serves index.html for every path that isn't a file.
import { useLayoutEffect } from "react";
import { closeLight, goBack } from "./back-close";
import { BASE, stripBase } from "./base";
import { address, changeEntry, column, entriesOver, onSidebar, openedHere, pushEntry, samePage, useEntry, withColumn } from "./entry";
import { panelHeld } from "./panel";
import { decodeURIComponentSafe } from "./uri";
import { mediaMatches, NARROW, PHONE } from "./viewport";

// Persona's main conversation is the front door (like the app, which opens on the assistant): `/` and `/persona` open it
// (so does any `/persona/<id>` link of an older version), and the extensions' cards are at `/overview`. `/extension/<id>/<ui>` is an extension's page
// (docs/extensions/extensions.md "UI slots" nav_page).
/** What the middle of an agent's page shows: its conversation, or its terminal in place. */
export type SessionView = "chat" | "term";

export type Route =
  | { name: "home" }
  | { name: "request"; id: string }
  | { name: "agent-draft"; id: string }
  // `view` is the page's `?view=chat|term`; without it the page shows what it showed last (lib/session-view.ts)
  // `at`: the message to land on (?at=<item id>, the hub's links to one message, AGENTS/protocol/deep-links.md)
  | { name: "session"; mid: string; sid: string; view?: SessionView; at?: string }
  // one tab (a slot) of a workspace; `sid` picks its pane (lib/session-tree.ts resolveTab)
  | { name: "tab"; mid: string; space: string; slot: string; sid?: string; view?: SessionView; at?: string }
  // `at`: a message to open the main conversation at (`?at=<item id>`, a search hit's, #6283): it lands on that message,
  // paging back when it is further up
  | { name: "persona"; at?: string }
  | { name: "profile" }
  // the two names, before anything else (views/names)
  | { name: "welcome" }
  // a chat shared with a colleague (lib/rooms.ts)
  | { name: "chat"; id: string }
  // everybody the owner is connected with, and the groups (views/people/PeoplePage)
  | { name: "people" }
  | { name: "routines" }
  | { name: "inbox" }
  | { name: "machines" }
  | { name: "machine"; mid: string }
  // one space of a machine by its name (lib/space-page.ts): its agents, the todos it hangs on, what can be done to it
  | { name: "space"; mid: string; space: string }
  // the terminal browser: every plain terminal of every machine; `id` is the terminal opened (an agent
  // session's id, or "pane:<pane>" for a plain shell)
  | { name: "terminal"; mid?: string; id?: string }
  | { name: "settings" }
  | { name: "agents"; id?: string }
  // the phone's "Agents" page (#1996): the sidebar's Agents block on a page of its own, next to the assistant
  // the agents archived from the Agents list (lib/agent-archives.ts), to find and restore
  | { name: "agent-archives" }
  | { name: "todos"; id?: string; view?: "external"; task?: string }
  | { name: "extension"; extension: string; ui: string }
  // an address that is no page of the app (mistyped, or left from an older version): said so, with the way to Main,
  // instead of another page drawn under the wrong address (web usability audit item 42); `path` is the address as it came
  | { name: "not-found"; path: string };

/** The main conversation's `?at=` (routePath writes it), when there. */
function personaQuery(search: string): { at?: string } {
  const at = new URLSearchParams(search).get("at");
  return at ? { at } : {};
}

/** `?view=term|chat` of an agent page's address; anything else is no choice. */
export function parseView(search: string): SessionView | undefined {
  const v = new URLSearchParams(search).get("view");
  return v === "term" || v === "chat" ? v : undefined;
}

export function parse(path: string, search = ""): Route {
  // a malformed escape must still route: parse runs outside every error boundary
  const p = path.split("/").filter(Boolean).map(decodeURIComponentSafe);
  const view = parseView(search);
  const detail = () => {
    const q = new URLSearchParams(search);
    const at = q.get("at");
    return { ...(view && { view }), ...(at && { at }) };
  };
  if (p[0] === "s" && p[1] && p[2]) return { name: "session", mid: p[1], sid: p[2], ...detail() };
  if (p[0] === "t" && p[1] && p[2] && p[3]) return { name: "tab", mid: p[1], space: p[2], slot: p[3], sid: p[4] || undefined, ...detail() };
  // an older version's conversation, new-chat and history links open the main conversation
  if (!p.length || assistantPath(p[0]) || p[0] === "history") return { name: "persona", ...personaQuery(search) };
  if (p[0] === "agent-draft" && p[1] && !p[2]) return { name: "agent-draft", id: p[1] };
  if (p[0] === "requests" && p[1]) return { name: "request", id: p[1] };
  if (p[0] === "overview") return { name: "home" };
  if (p[0] === "assistant") return { name: "profile" };
  if (p[0] === "welcome") return { name: "welcome" };
  if ((p[0] === "chat" || p[0] === "rooms") && p[1] && !p[2]) return { name: "chat", id: p[1] };
  if (p[0] === "people" && !p[1]) return { name: "people" };
  if (p[0] === "routines") return { name: "routines" };
  if (p[0] === "inbox" && !p[1]) return { name: "inbox" };
  // the delegated tasks, also under the old addresses of the removed Outbox page (/outbox/a2a, /outbox?view=a2a)
  if (p[0] === "outbox" || (p[0] === "todos" && !p[1])) {
    const q = new URLSearchParams(search);
    const task = q.get("task")?.trim();
    if (task?.startsWith("todo:") && task.length > 5) return { name: "todos", id: task.slice(5) };
    if (task || (p[0] === "outbox" ? p[1] === "a2a" || q.get("view") === "a2a" : q.get("view") === "external")) {
      return { name: "todos", view: "external", ...(task && /^xa2a_[a-zA-Z0-9_-]+$/.test(task) ? { task } : {}) };
    }
  }
  if (p[0] === "space" && p[1] && p[2]) return { name: "space", mid: p[1], space: p[2] };
  if (p[0] === "machines") return p[1] ? { name: "machine", mid: p[1] } : { name: "machines" };
  if (p[0] === "terminal") {
    if (p[1] && p[2]) return { name: "terminal", mid: p[1], id: p[2] };
    // without `view=terminals` this was the address of the History page, which is gone: it opens the main conversation
    return { name: new URLSearchParams(search).get("view") === "terminals" ? "terminal" : "persona" };
  }
  if (p[0] === "a") return { name: "agents", id: p[1] };
  // the Agents list page is gone (the sidebar's Agents block and To-dos are where Agents are managed): its old address opens To-dos
  if (p[0] === "agents") return p[1] === "archived" ? { name: "agent-archives" } : { name: "todos" };
  if (p[0] === "settings") return { name: "settings" };
  // /plugin/<id>/<ui>: the same page under its name before #1845 (bookmarks)
  if ((p[0] === "extension" || p[0] === "plugin") && p[1] && p[2]) return { name: "extension", extension: p[1], ui: p[2] };
  if (p[0] === "todos") {
    // the link's own query (#9930): reading the page's made routeAt() on a /todos?id= link open the to-do on screen
    const q = new URLSearchParams(search);
    return { name: "todos", id: p[1] || q.get("id") || undefined };
  }
  return { name: "not-found", path: search ? `${path}${search.startsWith("?") ? "" : "?"}${search}` : path };
}

/** The route a link's address opens in this app (`a.href`: absolute, under the sub-path); null for another origin. */
export function routeAt(url: string): Route | null {
  let u: URL;
  try {
    u = new URL(url, location.href);
  } catch {
    return null;
  }
  return u.origin === location.origin ? parse(stripBase(u.pathname), u.search) : null;
}

/** The address of a route as this page reaches it: under the sub-path the hub is served at (lib/base.ts), if any. */
export function href(r: Route, base = BASE): string {
  return base + routePath(r);
}

/** A route's path in the app, without the sub-path (what parse reads). */
export function routePath(r: Route): string {
  switch (r.name) {
    case "agent-draft":
      return `/agent-draft/${encodeURIComponent(r.id)}`;
    case "request":
      return `/requests/${encodeURIComponent(r.id)}`;
    case "session":
      return `/s/${encodeURIComponent(r.mid)}/${encodeURIComponent(r.sid)}${detailQuery(r)}`;
    case "tab":
      return ["/t", r.mid, r.space, r.slot, ...(r.sid ? [r.sid] : [])].map((x, i) => (i ? encodeURIComponent(x) : x)).join("/") + detailQuery(r);
    case "persona":
      return r.at ? `/?at=${encodeURIComponent(r.at)}` : "/";
    case "profile":
      return "/assistant";
    case "welcome":
      return "/welcome";
    case "chat":
      return `/chat/${encodeURIComponent(r.id)}`;
    case "people":
      return "/people";
    case "routines":
      return "/routines";
    case "inbox":
      return "/inbox";
    case "machines":
      return "/machines";
    case "machine":
      return `/machines/${encodeURIComponent(r.mid)}`;
    case "space":
      return `/space/${encodeURIComponent(r.mid)}/${encodeURIComponent(r.space)}`;
    case "terminal":
      return r.mid && r.id ? `/terminal/${encodeURIComponent(r.mid)}/${encodeURIComponent(r.id)}` : "/terminal?view=terminals";
    case "settings":
      return "/settings";
    case "agents":
      return r.id ? `/a/${encodeURIComponent(r.id)}` : "/a";
    case "agent-archives":
      return "/agents/archived";
    case "todos": {
      const q = new URLSearchParams();
      if (r.view) q.set("view", r.view);
      if (r.task) q.set("task", r.task);
      if (r.id) q.set("id", r.id);
      const s = q.toString();
      return s ? `/todos?${s}` : "/todos";
    }
    case "extension":
      return `/extension/${encodeURIComponent(r.extension)}/${encodeURIComponent(r.ui)}`;
    case "not-found":
      return r.path;
    default:
      return "/overview";
  }
}

function detailQuery({ view, at }: { view?: SessionView; at?: string }): string {
  const q = [view && `view=${view}`, at && `at=${encodeURIComponent(at)}`].filter(Boolean).join("&");
  return q ? `?${q}` : "";
}

// The address Back / Forward last landed on, until a page takes it (takeReturn) or the app navigates on: a page that
// remembers where it was scrolled puts it back only on a return, and a fresh visit starts at the top (#5133).
let returnedTo = "";
if (typeof addEventListener !== "undefined") {
  // capture: before anything draws the page that asks
  addEventListener("popstate", () => { returnedTo = location.pathname + location.search; }, true);
}

/** Whether the page now at the address was reached by Back / Forward (once: the next call says no). */
export function takeReturn(): boolean {
  const back = returnedTo !== "" && returnedTo === location.pathname + location.search;
  returnedTo = "";
  return back;
}

let opensBeside: ((r: Route) => boolean) | undefined;
/** The shell's say on a route that is no page of its own (a task, the list of them): true, it opened it, and the address stays. A
 *  new window, and a load at that address, still have the route itself. */
export function onOpenBeside(open: (r: Route) => boolean): () => void {
  opensBeside = open;
  return () => { if (opensBeside === open) opensBeside = undefined; };
}

/** The route at a path in the app, with its query. */
export const routeOf = (address: string): Route => {
  const [path, ...query] = address.split("?");
  return parse(path!, query.join("?"));
};

/** Which page a route is, whatever view of it or place in it the address names. */
export function pageKey(r: Route): string {
  return (r.name === "session" || r.name === "tab") && r.sid ? `${r.mid}/${r.sid}` : r.name === "persona" ? r.name : routePath(r);
}
export const isConversation = (r: Route) => r.name === "persona" || r.name === "session" || r.name === "tab" || r.name === "chat";

/** A page a phone starts on from outside (a notification, a link) gets Main under it: the bar's Back, the browser's and the
 *  swipe from the edge then lead there. A task's address and the task list's open beside Main by themselves. */
export function putMainUnder() {
  const route = routeOf(address()), url = location.href;
  if (history.state || route.name === "persona" || route.name === "todos" && !route.view) return;
  history.replaceState(null, "", href({ name: "persona" }));
  history.pushState(openedHere(true), "", url);
}

/** Whether the file or the Git that stands in the column stays there as `to` is gone to: a place in the page showing now, while there is
 *  room for both. */
const keepsPanel = (to: Route) => pageKey(routeOf(address())) === pageKey(to) && !mediaMatches(NARROW);

/** What a new entry says that is opened from the page showing now. The same page at another place in it keeps its column. Main
 *  starts from the list and an Agent from its own task; every other page leaves the column as it stands. */
function entryFor(to: Route): Record<string, unknown> {
  const from = routeOf(address()), { task, inspector, chat, panel } = column();
  if (pageKey(from) === pageKey(to)) return { ...samePage(), ...withColumn({ task, ...(inspector && { inspector }), ...(chat && { chat }), ...(keepsPanel(to) && { panel }) }) };
  return { ...openedHere(from.name === "persona"), ...(!isConversation(to) && withColumn({ task })) };
}

/** `r` as a string is a path in the app ("/settings?tab=…"), without the sub-path. `state` goes with the new entry
 *  (history.state), so Back / Forward to it bring it back and other ways to the same page do not have it. */
export function navigate(r: Route | string, replace = false, state: Record<string, unknown> | null = null) {
  const route = typeof r === "string" ? routeOf(r) : r;
  const to = typeof r === "string" ? BASE + r : href(r), same = to === location.pathname + location.search;
  if (!replace) {
    if (opensBeside?.(route)) return;
    // the page showing now, asked for again, is there as it came: the phone's sidebar goes, and the steps taken in the column
    if (same) return void ((onSidebar() || column().over) && !panelHeld(() => navigate(r, replace, state)) && goBack(entriesOver()));
    if (!keepsPanel(route) && panelHeld(() => navigate(r, replace, state))) return;
    if (mediaMatches(PHONE)) closeLight();
  }
  returnedTo = "";
  // the query is part of the address (/s/…?view=term): the same page with another view is somewhere else
  if (replace) changeEntry(state ? { ...(history.state as Record<string, unknown> | null), ...state } : history.state, to);
  else pushEntry({ ...entryFor(route), ...state }, to);
}

/** The route shows this agent's chat: its own address (/s/…) or its tab's (/t/…/<sid>). */
export function showsSession(r: Route, mid: string, sid: string): boolean {
  return (r.name === "session" || r.name === "tab") && r.mid === mid && r.sid === sid;
}

/** An address of a page that is gone: the Outbox and the Agents list (To-dos now), the History page (Main now) and a
 *  session opened inside it (`work`: its own page now). */
function obsolete(route: Route, path: string, query: string): boolean {
  switch (route.name) {
    case "todos": return path.startsWith("/outbox") || path.startsWith("/agents");
    case "persona": return path.startsWith("/terminal");
    case "session": case "tab": return new URLSearchParams(query).has("work");
    default: return false;
  }
}

export function useRoute(): Route {
  // the query is part of the route (/todos?id=…): a change to it alone must draw again too
  useEntry();
  const at = location.pathname + location.search;
  const [path, ...query] = at.split("?");
  const local = stripBase(path!), search = query.join("?");
  const route = parse(local, search);
  // Render the destination immediately and replace only the obsolete history entry.
  const legacy = obsolete(route, local, search) ? href(route) : "";
  useLayoutEffect(() => {
    if (legacy && at === location.pathname + location.search) history.replaceState(history.state, "", legacy);
  }, [at, legacy]);
  return route;
}

/** A click a link may take over; ⌘ and the middle button open it in a new tab. */
const plainClick = (e: React.MouseEvent) => !(e.metaKey || e.ctrlKey || e.shiftKey || e.button !== 0);

// <a> that navigates in-app on a plain click and still opens a new tab with ⌘ / middle click.
export function onLinkClick(e: React.MouseEvent, to: Route, state: Record<string, unknown> | null = null) {
  if (!plainClick(e)) return;
  e.preventDefault();
  navigate(to, false, state);
}

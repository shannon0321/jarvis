// Which row of the sidebar a route lights, the pages of the assistant's menu, and where a page goes when another assistant becomes
// the current one. Pure, so it is tested without a DOM.
import type { Route } from "./router";

/** The row (or the page of the assistant's menu) a route selects: always that of who has the middle, wherever it was opened from.
 *  Persona's main conversation is one row, under `/` and `/persona` alike. */
export function sidebarActiveKey(r: Route): string {
  switch (r.name) {
    case "session":
      return `s:${r.mid}/${r.sid}`;
    case "persona":
      return "persona";
    case "chat":
      return `c:${r.id}`;
    case "space":
      return `space:${r.mid}/${r.space}`;
    case "machine":
      return "machines";
    case "agents":
      return r.id ? `a:${r.id}` : "agents";
    case "extension":
      return extensionNavKey(r.extension, r.ui);
    default:
      return r.name;
  }
}

/** An extension's page in that menu (docs/extensions/extensions.md "UI slots" nav_page). */
export const extensionNavKey = (extension: string, ui: string) => `p:${extension}/${ui}`;

/** The pages of the assistant's menu, in its order. The extensions' own (nav_page) stand together. */
export const NAV_PAGES = ["inbox", "routines", "machines", "terminal", "home", "extensions", "settings"] as const;

/**
 * Where the page goes when another assistant becomes the current one (the sidebar's switcher): a page about one thing
 * of the assistant left behind (an agent, a computer, a to-do, a chat with a colleague) goes
 * to that thing's list, which now shows the new assistant's; an agent goes to the new assistant's
 * main conversation. null: the page stays (a list, Settings), and shows the new assistant's by itself.
 */
export function routeAfterSwitch(route: Route): Route | null {
  switch (route.name) {
    case "session":
    case "tab":
    case "space":
    case "request":
    case "chat":
      return { name: "persona" };
    case "machine":
      return { name: "machines" };
    case "todos":
      return route.id ? { name: "todos" } : null;
    case "agents":
      return route.id ? { name: "agents" } : null;
    default:
      return null;
  }
}

/**
 * Whether the page at route opens again when another assistant becomes current, or a kept pick that left the roster
 * goes back to the default: a page that stays (routeAfterSwitch null) and reads the assistant's things itself, once,
 * through the routes that name the pick (lib/manager-choice.ts managerHeaderFor): the assistant's profile,
 * Scheduled tasks and the welcome page's form. Opened again, it reads the new one's and nothing it shows or sends is the
 * last one's. The other pages that stay follow the pick by themselves: the assistant page and the lists filtered from
 * the store (the Overview, Agents, computers, the Inbox, To-dos and their projects), and Settings' editors, which pick
 * their own target; the rest are no assistant's (Messages, the terminals, an extension's page).
 */
export function reopensOnSwitch(route: Route): boolean {
  return route.name === "profile" || route.name === "routines" || route.name === "welcome";
}

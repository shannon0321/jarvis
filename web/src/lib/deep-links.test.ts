// The route table every client follows (AGENTS/protocol/deep-links.md, #9926): the shared cases of
// spec/fixtures/deep-links/cases.json read the same here as on the iPhone (HubPageLinkTests) and Android. The web is one
// hub's page, so it reads the cases whose only paired hub is its own (that hub's addresses are its origins).
import { describe, expect, it } from "vitest";
import fixture from "../../../spec/fixtures/deep-links/cases.json";
import { appPage, appPath, DEEP_SETTINGS_TABS, pageOfPath, pagePath } from "./deep-links";
import { linkRoute, type LinkRoute } from "./links";
import { parse as parseRoute } from "./router";

interface Hub {
  id: string;
  addresses: string[];
}
interface ParseCase {
  name: string;
  url: string;
  hubs: string[];
  page: Record<string, string> | null;
  reason?: string;
}
const hubs = fixture.hubs as Record<string, Hub>;
const cases = fixture.parse as ParseCase[];

/** The shared table still names pages this web app no longer has (the knowledge base, Inbox, the Settings categories it dropped):
 *  such a link opens nothing here, or Settings' root. */
const hasPage = (page: Record<string, string> | null) =>
  !page || (!page.page.startsWith("knowledge") && !page.page.startsWith("inbox") && (page.page !== "settings" || !page.tab || page.tab in DEEP_SETTINGS_TABS));

/** A page as the fixture writes it, without the values the web does not carry in a link it opens (an Agent's `view`, a
 *  computer's `range`: the pages read those from the address bar themselves). */
function kept(page: Record<string, string> | null): Record<string, string> | null {
  if (!page) return null;
  const { view: _view, range: _range, ...rest } = page;
  void _view;
  void _range;
  return rest;
}

function clean(o: Record<string, string | undefined>): Record<string, string> {
  return Object.fromEntries(Object.entries(o).filter(([, v]) => v !== undefined)) as Record<string, string>;
}

/** The page a link this page opens goes to, as the fixture writes a page. */
function pageOfRoute(r: LinkRoute): Record<string, string> | null {
  switch (r.kind) {
    case "agent":
      return clean({ page: "session", machine: r.mid, session: r.sid, at: r.at });
    case "conversation":
      return clean({ page: "conversation", id: r.sid, machine: r.mid, manager: r.manager });
    case "task":
      return { page: "todo", id: r.id };
    case "page": {
      const [p, q = ""] = r.path.split("?");
      return pageOfPath(p!, q ? `?${q}` : "") as Record<string, string> | null;
    }
    default:
      return null;
  }
}

/** What this page opens for a link when `hub` is the hub it is served by, as the fixture writes a page: an app link as
 *  lib/links.ts reads it when opened (appPath → appPage), a web link as linkRoute opens it. */
function opened(url: string, hub: Hub): Record<string, string> | null {
  let u: URL;
  try {
    u = new URL(url);
  } catch {
    return null;
  }
  const app = appPage(u);
  if (app) return { ...app.page, ...(app.hub ? { hub: app.hub } : {}) } as Record<string, string>;
  // each address is an origin, and the sub-path the hub is served at (lib/base.ts) is its path
  for (const a of hub.addresses) {
    const base = new URL(a);
    const found = pageOfRoute(linkRoute(url, false, [base.origin], base.pathname.replace(/\/$/, "")));
    if (found) return { ...found, hub: hub.id };
  }
  return null;
}

describe("deep links: pages and paths", () => {
  it("opens supported single-hub links and round-trips the shared routes", () => {
    expect(fixture.version).toBe(1);
    expect(cases.length).toBeGreaterThan(60);
    const rejected: string[] = [];
    const reasons: string[] = [];
    for (const c of cases) {
      if (!hasPage(c.page)) continue;
      if (c.hubs.length === 1) {
        const actual = opened(c.url, hubs[c.hubs[0]!]!);
        expect(kept(actual), c.name).toEqual(kept(c.page));
        if (!actual) rejected.push(c.name);
        if (c.reason !== undefined) reasons.push(c.name);
      }
      if (!c.page) continue;
      const { hub: _hub, ...page } = c.page;
      void _hub;
      const path = pagePath(page as never);
      const [p, q = ""] = path.split("?");
      expect(pageOfPath(p!, q ? `?${q}` : ""), `${c.name}: ${path}`).toEqual(page);
      expect(parseRoute(p!, q).name, path).not.toBe("not-found");
    }
    expect(rejected).toEqual(reasons);
  });

  it("opens an app link as the path of the page it names, or nothing", () => {
    expect(appPath("persona://open/machines?token=x")).toBe("/machines");
    expect(appPath("persona://open/inbox/i-1?manager=m2&token=x")).toBeNull();
    expect(appPath("persona://kb/docs/a/b")).toBeNull();
    expect(appPath("persona://settings/extensions/gh")).toBe("/settings");
    expect(appPath("persona://open/settings?tab=models&purpose=supervise")).toBe("/settings?tab=models&purpose=supervise");
    expect(appPath("persona://open?route=%2Fpersona%2Fc-1")).toBe("/persona/c-1");
    expect(appPath("persona://task/t-1")).toBe("/todos/t-1");
    expect(appPath("persona://session/m/s?at=x")).toBe("/s/m/s?at=x");
    for (const none of ["persona://open//evil.example/x", "persona://open/admin", "persona://open?route=https%3A%2F%2Fevil.example", "persona://pair?url=x"]) {
      expect(appPath(none), none).toBeNull();
    }
  });

  it("opens a Settings category the web no longer has as the Settings root", () => {
    expect(pageOfPath("/settings", "tab=labs")).toEqual({ page: "settings" });
    expect(appPage(new URL("persona://open/settings?tab=labs&enabled=1&token=x"))?.page).toEqual({ page: "settings" });
    expect(appPath("persona://open/settings?tab=labs&enabled=1&token=x")).toBe("/settings");
  });

  it("names the categories Settings has", () => {
    expect(Object.keys(DEEP_SETTINGS_TABS)).toEqual(["general", "notifications", "models", "devices"]);
  });
});

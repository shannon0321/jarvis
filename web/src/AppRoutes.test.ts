// @vitest-environment jsdom
import { expect, it, vi } from "vitest";
import { preloadPages } from "./lib/lazy-page";
import { startupMatcher } from "./i18n/startup-keys";
import startup from "./i18n/startup-namespaces.json";

const loaded = vi.hoisted(() => new Map<string, unknown>());
vi.mock("./lib/lazy-page", async (original) => {
  const mod = await original<typeof import("./lib/lazy-page")>();
  const lazyPage: typeof mod.lazyPage = (load, options) => mod.lazyPage(async () => {
    const component = await load();
    for (const route of options?.routes ?? []) loaded.set(route, component);
    return component;
  }, options);
  return { ...mod, lazyPage };
});

it("resolves secondary pages on link intent and keeps their copy off the first screen", async () => {
  vi.stubGlobal("matchMedia", () => ({ matches: false, addEventListener() {}, removeEventListener() {} }));
  await import("./App");
  const inStartup = startupMatcher(startup);
  for (const key of ["sidebar.nav_inbox", "cockpit.done_today", "cockpit.zone_active"]) {
    expect(inStartup(key), key).toBe(true);
  }
  for (const key of ["request-page.title", "inbox.title", "decisions.batch", "task-wait.last_contact",
    "assistant-finishedtaskrows.empty"]) {
    expect(inStartup(key), key).toBe(false);
  }
  expect(startup).toContain("app");
  expect(startup).not.toContain("agents-archives");
  expect(startup).not.toContain("request-page");
  const stop = preloadPages({ document, requestIdleCallback: () => 1, cancelIdleCallback: () => {} });
  try {
    for (const [route, path, resolve] of [
      ["agent-archives", "/agents/archived", async () => (await import("./views/agents/AgentArchives")).AgentArchives],
      ["request", "/requests/example", async () => (await import("./views/RequestPage")).RequestPage],
      ["inbox", "/inbox", async () => (await import("./views/inbox/InboxPage")).InboxPage],
    ] as const) {
      expect(loaded.has(route), route).toBe(false);
      const anchor = document.createElement("a");
      anchor.href = path;
      document.body.append(anchor);
      anchor.dispatchEvent(new Event("focusin", { bubbles: true }));
      await vi.dynamicImportSettled();
      anchor.remove();
      expect(loaded.get(route), route).toBe(await resolve());
    }
  } finally {
    stop();
    vi.unstubAllGlobals();
  }
}, 120_000); // it loads the whole app from its sources, which takes its time beside other suites

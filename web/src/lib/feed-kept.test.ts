// @vitest-environment jsdom
// Main's words are drawn from the page this browser kept of it before the hub answers. What the feed put between them comes from there too,
// or they would be pushed away as it arrives.
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { FeedItem, TaskPlan } from "./feed";
import type { Item } from "./types";

const sid = "main-demo";
const line = (id: string, patch: Partial<FeedItem> = {}): FeedItem => ({ id, conversation: sid, at: "2026-11-10T08:05:00Z", kind: "notice", body: { text: id }, ...patch });
const items: Item[] = [{ id: "one", seq: 1, role: "user", kind: "text", text: "Hello", ts: "2026-11-10T08:00:00Z" }];
const plan: TaskPlan = { id: "plan-demo", conversation: sid, state: "started", tasks: [{ title: "Check the log", prompt: "Read it", machine: "example", cwd: "/work" }] };
let asked: string[], answer: () => Response;

/** The page as a reload finds it: every module new, what the browser kept still there. */
async function load() {
  vi.resetModules();
  const { feedCacheScope, writeFeedCache } = await import("./feed-cache");
  return { ...(await import("./feed")), keep: (feed?: FeedItem[]) => writeFeedCache(feedCacheScope(), { machineID: "machine-demo", sessionID: sid, items, hasMore: false, feed }) };
}

beforeEach(async () => {
  localStorage.clear();
  localStorage.setItem("persona.token", "jd_example_credential");
  asked = [];
  answer = () => Response.json({ items: [], next_cursor: "" });
  vi.stubGlobal("fetch", vi.fn(async (url: string) => {
    if (!url.includes("/feed")) return Response.json({});
    asked.push(url);
    return answer();
  }));
});
afterEach(() => vi.unstubAllGlobals());

it("is there before the hub was asked, and what the hub says of the same line takes its place", async () => {
  (await load()).keep([line("kept"), line("told", { body: { text: "an older word" } })]);
  const page = await load();
  expect(page.getFeedState().feeds[sid]?.map(({ id }) => id)).toEqual(["kept", "told"]);
  expect(asked).toEqual([]);
  answer = () => Response.json({ items: [line("kept"), line("told")], next_cursor: "" });
  await page.loadFeed(sid);
  expect(page.getFeedState().feeds[sid]).toEqual([line("kept"), line("told")]);
});

it("stays as the page first looks who is signed in, and goes with the sign-in", async () => {
  (await load()).keep([line("kept")]);
  const page = await load(), { credentialOwner, setToken } = await import("./api");
  credentialOwner();
  expect(page.getFeedState().feeds[sid]).toEqual([line("kept")]);
  setToken("jd_another_account");
  expect(page.getFeedState().feeds[sid]).toBeUndefined();
  setToken("jd_example_credential");
  expect(page.getFeedState().feeds[sid]).toBeUndefined();
});

it("is not there without a kept page, so that the words can wait for it", async () => {
  expect((await load()).getFeedState().feeds[sid]).toBeUndefined();
});

it("keeps what the chat draws, a plan as it is by now and of a long instruction the beginning", async () => {
  const page = await load(), told = "Read the whole of it. ".repeat(400);
  answer = () => Response.json({ items: [line("drawn"), line("retired", { kind: "report" }), line("handed-out", { kind: "plan", ref: plan.id, body: {} })], plans: { [plan.id]: { ...plan, tasks: [{ ...plan.tasks[0], prompt: told }] } }, next_cursor: "" });
  await page.loadFeed(sid);
  const kept = page.feedToKeep(sid)!;
  expect(kept.map(({ id }) => id)).toEqual(["drawn", "handed-out"]);
  const [task] = (kept[1].body?.plan as TaskPlan).tasks;
  expect(task.title).toBe("Check the log");
  expect(told.startsWith(task.prompt) && task.prompt.length < 500).toBe(true);
  // and it comes through the browser's storage whole
  expect(page.keep(kept)).toBe(true);
  expect((await load()).getFeedState().feeds[sid]).toEqual(JSON.parse(JSON.stringify(kept)));
});

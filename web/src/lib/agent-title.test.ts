// One name for an Agent on every surface: the title of its row in the sidebar, and once that row is gone the one its task kept.
import { expect, it } from "vitest";
import { agentTitle } from "./agent-title";
import { sessionTitle } from "./format";
import type { Todo } from "./todos";
import type { Session } from "./types";

const row = (id: string, title: string, patch: Partial<Session> = {}): Session => ({ machine_id: "box", session_id: id, title, cwd: "/code/collector", status: "idle", ...patch });
const task = (id: string, title: string): Todo => ({ id: "t", title: "Ship it", created_at: "", updated_at: "", agents: [{ machine_id: "box", session_id: id, linked_at: "", title }] });
const store = (parts: { sessions?: Session[]; listed?: Session[]; todos?: Todo[] }) => ({ sessions: { box: parts.sessions ?? [] }, sessionSummaries: parts.listed ?? [], taskRows: {}, todos: parts.todos ?? [] });

it("is what the sidebar's row says, though a chat that was closed since has an older title", () => {
  const listed = row("a", "协作 1 · 只看服务端");
  expect(agentTitle(store({ sessions: [row("a", "Assigned scope")], listed: [listed] }), "box", "a")).toBe(sessionTitle(listed));
  expect(agentTitle(store({ sessions: [row("a", "Assigned scope")] }), "box", "a")).toBe("Assigned scope");
  // by the id alone, as a call or a link names it
  expect(agentTitle(store({ listed: [listed] }), undefined, "a")).toBe("协作 1 · 只看服务端");
});

it("follows the sidebar's setting for the names of terminal tabs", () => {
  const listed = row("a", "Fix the build", { slot_id: "w1:t1", slot_name: "Build", space_kind: "herdr" });
  expect([false, true].map((tabs) => agentTitle(store({ listed: [listed] }), "box", "a", tabs))).toEqual(["Fix the build", "Build"]);
});

it("falls back as the sidebar does for one with no title yet, and to its task's record for one that was archived", () => {
  expect(agentTitle(store({ listed: [row("a", "")] }), "box", "a")).toBe("collector");
  expect(agentTitle(store({ todos: [task("a", ""), task("a", "Collector retries")] }), "box", "a")).toBe("Collector retries");
  expect(agentTitle(store({ todos: [task("a", "")] }), "box", "a")).toBeUndefined();
  expect(agentTitle(store({}), "box", "nobody")).toBeUndefined();
});

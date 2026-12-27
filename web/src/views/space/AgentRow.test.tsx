import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import type { Session } from "../../lib/types";
import { AgentRow } from "./AgentRow";

const session = (o: Partial<Session> = {}): Session => ({ machine_id: "mac", session_id: "s1", title: "Fix the build", cwd: "/code", status: "idle", state: "unread", ...o });

it("labels the tab and a non-default agent", () => {
  const row = (over: Partial<Session>) => renderToStaticMarkup(<AgentRow s={session(over)} />);
  expect(row({ slot_name: "2", agent: "codex" })).toContain("#2 · Codex");
  expect(row({ slot_name: "widget", agent: "claude" })).toContain(">widget<");
  expect(row({ agent: "agy", agent_label: "Antigravity" })).toContain(">Antigravity<");
  expect(row({ agent: "dsh", agent_label: "DSH" })).toContain(">DSH<");
});

it("shows an Agent's title and nothing of what it said", () => {
  const html = renderToStaticMarkup(<AgentRow s={session({ last_text: "Fixed the build step.", work: { phase: "done", line: "The build is green" } })} />);
  expect(html).toContain("Fix the build");
  for (const said of ["Fixed the build step.", "The build is green"]) expect(html).not.toContain(said);
  expect(html).not.toContain("data-row-reason");
});

it("says why it stopped, in words", () => {
  const html = renderToStaticMarkup(<AgentRow s={session({ turn_error: 'API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}' })} />);
  expect(html).toMatch(/data-row-reason[^>]*>模型服务太忙，过载了</);
});

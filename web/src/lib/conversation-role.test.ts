// @vitest-environment jsdom
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { setToken } from "./api";
import { conversationRole, isAgentRole, mainConversation, type ConversationRole } from "./conversation-role";
import { feedCacheScope, writeFeedCache } from "./feed-cache";
import type { Todo } from "./todos";
import type { AssistantInfo, Session } from "./types";

const info = (over: Partial<AssistantInfo> = {}) => ({ machine_id: "box", main: "main", conversations: [], ...over }) as AssistantInfo;
const row = (over: Partial<Session> = {}) => over as Session;
const led = { id: "todo_review", title: "Review", agents: [{ machine_id: "box", session_id: "lead", source: "leader", linked_at: "2026-01-02T03:04:05Z" }] } as unknown as Todo;

beforeEach(() => { localStorage.clear(); setToken("tok"); });
afterEach(() => localStorage.clear());

const cacheMain = () => writeFeedCache(feedCacheScope(), { machineID: "box", sessionID: "main", hasMore: false,
  items: [{ id: "u1", seq: 1, role: "user", kind: "text", text: "Hello" }] });

describe("what a conversation is", () => {
  it.each<[string, AssistantInfo | null, string, Session | undefined, ConversationRole]>([
    ["the hub's Main, whatever its row says", info(), "main", row({ assistant: false }), "main"],
    ["the hub's Main before its row is in", info(), "main", undefined, "main"],
    ["a former Main", info(), "old", row({ assistant: true }), "assistant"],
    ["a Persona conversation while nothing names Main", null, "main", row({ assistant: true }), "persona"],
    ["a supervisor by its own row", info(), "x", row({ todo_role: "leader" }), "supervisor"],
    ["a supervisor only its to-do names", info(), "lead", undefined, "supervisor"],
    ["an Agent", info(), "worker", row({}), "agent"],
    ["an Agent before Main is named", null, "worker", row({ assistant: false }), "agent"],
    ["a session nobody lists", info(), "worker", undefined, "agent"],
    ["nothing known yet", null, "worker", undefined, "unresolved"],
  ])("%s", (_, assistant, sid, session, role) => {
    expect(conversationRole({ assistant, todos: [led] }, "box", sid, session)).toBe(role);
  });

  it("takes Main from this browser's cached page until the hub answers", () => {
    cacheMain();
    expect(mainConversation(null)).toEqual({ mid: "box", sid: "main" });
    expect(conversationRole({ assistant: null, todos: [] }, "box", "main", undefined)).toBe("main");
    // the hub's answer replaces it, also when it names no Main at all
    expect(conversationRole({ assistant: info({ main: "next" }), todos: [] }, "box", "main", row({ assistant: true }))).toBe("assistant");
    expect(mainConversation(info({ main: undefined }))).toBeUndefined();
  });

  it("tells Main from a session of the same id on another computer", () => {
    const apart = info({ machine_id: "other", main_machine_id: "box" });
    expect(conversationRole({ assistant: apart, todos: [] }, "box", "main", undefined)).toBe("main");
    expect(conversationRole({ assistant: apart, todos: [] }, "other", "main", undefined)).toBe("agent");
  });

  it("counts every conversation that is not Persona's as an Agent's", () => {
    const agents: Record<ConversationRole, boolean> = { main: false, assistant: false, persona: false, supervisor: true, agent: true, unresolved: true };
    for (const [role, agent] of Object.entries(agents)) expect(isAgentRole(role as ConversationRole)).toBe(agent);
  });
});

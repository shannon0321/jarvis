// @vitest-environment jsdom
import { afterEach, beforeEach, expect, it } from "vitest";
import { setToken } from "./api";
import { clearAssistantSnapshot, readAssistantSnapshot, writeAssistantSnapshot } from "./assistant-snapshot";
import { clearConversationDeletions, rememberConversationDeleted } from "./conversation-deleted";
import { feedCacheScope, fingerprint, scopedKey } from "./feed-cache";

const row = { machine_id: "mac", session_id: "chat", title: "Example", cwd: "", status: "idle" };
const assistant = { machine_id: "mac", main: "chat", main_background_folded: false, conversations: [row] };

function persist(assistant: unknown, manager = "assistant") {
  const key = scopedKey(feedCacheScope(), `assistant-view:${fingerprint("assistant")}`);
  if (!key) throw new Error("Missing fixture storage key");
  localStorage.setItem(key, JSON.stringify({ version: 1, manager, assistant }));
}

beforeEach(() => {
  localStorage.clear();
  setToken("test-credential");
});
afterEach(() => {
  clearConversationDeletions();
  localStorage.clear();
});

it("restores complete snapshots with their explicit false values and clears them", () => {
  writeAssistantSnapshot("assistant", "assistant", assistant);
  expect(readAssistantSnapshot("assistant")).toEqual({ manager: "assistant", assistant });
  clearAssistantSnapshot("assistant");
  expect(readAssistantSnapshot("assistant")).toBeNull();
});

it("restores sparse legacy rows and filters deletions after validating them", () => {
  persist({ ...assistant, conversations: [
    { machine_id: "mac", session_id: "old", started_by_jarvis: true },
    row,
  ] });
  rememberConversationDeleted("mac", "chat");
  expect(readAssistantSnapshot("assistant")?.assistant.conversations).toMatchObject([{
    machine_id: "mac", session_id: "old", title: "", cwd: "", status: "", started_by_persona: true,
  }]);
});

it("discards malformed snapshots and snapshots owned by a different manager", () => {
  for (const malformed of [
    { ...assistant, main_background_folded: "false" },
    { ...assistant, notes: ["notes"] },
    { ...assistant, conversations: [row, { ...row, queued: false }] },
    { ...assistant, conversations: [{ session_id: "chat" }] },
  ]) {
    persist(malformed);
    expect(readAssistantSnapshot("assistant")).toBeNull();
  }
  persist(assistant, "other");
  expect(readAssistantSnapshot("assistant")).toBeNull();
});

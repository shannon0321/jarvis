import { expect, it } from "vitest";
import { codexActivity, interruptNotice, isTransparentAnswer, itemFacets, runtimeRestartPresentation } from "./turn-upcast";
import type { Item } from "./types";

const notice: Item = { id: "notice", seq: 1, role: "system", kind: "notice" };

it("passes structured facets through even when legacy fields imply different meanings", () => {
  const facets = { input: { via: "steer" }, progress: { phase: "status" }, notice: { code: "future_notice", severity: "info" } };
  const item = { ...notice, text: "An agent started and updated a document.", queued: true, narration: true, facets };
  expect(itemFacets(item)).toBe(facets);
  expect(isTransparentAnswer({ ...item, role: "assistant", kind: "text" })).toBe(false);
  expect(isTransparentAnswer({ ...item, facets: { progress: { phase: "commentary" } }, narration: false })).toBe(true);
});

it("replays a v1 transcript with no facets from its structured fields only", () => {
  const input: Item = { ...notice, role: "user", kind: "text", queued: true };
  expect(itemFacets(input)).toEqual({});
  expect(isTransparentAnswer({ ...input, role: "assistant", kind: "text", narration: true })).toBe(true);
  // Notice prose that reads like a question, a child launch or a document change is not an interaction, a subagent or an artifact.
  for (const text of ["Allow this deployment?", "Agent reviewer completed", "Created document notes.md", "请求已完成，批准吗？"]) { // i18n-ignore: legacy notice prose
    expect(itemFacets({ ...notice, text })).toEqual({});
  }
  expect(itemFacets({ ...notice, role: "assistant", kind: "thinking", text: "Context summary" })).toEqual({});
});

it("treats restart and interrupt prose as compatibility markers only without facets", () => {
  const restart = { ...notice, text: "The agent server restarted and stopped its background tasks" };
  expect(runtimeRestartPresentation(restart)).toBe("hide");
  expect(runtimeRestartPresentation({ ...restart, facets: {} })).toBeUndefined();
  expect(runtimeRestartPresentation({ ...restart, facets: { notice: { code: "unknown_event", severity: "info" } } })).toBeUndefined();
  expect(runtimeRestartPresentation({ ...restart, facets: { notice: { code: "server_restart", severity: "warning" } } })).toBe("show");

  const interrupted = { ...notice, text: "已中断" };
  expect(interruptNotice(interrupted)).toBe(true);
  expect(interruptNotice({ ...notice, text: "连接中断后已重新连上" })).toBe(false); // i18n-ignore: ordinary notice prose
  expect(interruptNotice({ ...interrupted, facets: {} })).toBe(false);
  expect(interruptNotice({ ...notice, facets: { notice: { code: "interrupted", severity: "info" } } })).toBe(true);
});

it("maps legacy tool outcomes and preserves unknown values as open facet statuses", () => {
  const command: Item = { ...notice, role: "assistant", kind: "tool_use", tool_name: "Bash" };
  const result: Item = { ...command, role: "user", kind: "tool_result" };
  expect(itemFacets(command).tool?.status).toBe("running");
  expect(itemFacets({ ...result, is_error: true, outcome: { status: "timed_out" } }).tool?.status).toBe("interrupted");
  expect(itemFacets({ ...result, outcome: { status: "future_status" } }).tool?.status).toBe("future_status");
});

it("uses the structured child relation and decodes only usable identifiers from legacy launch receipts", () => {
  const use: Item = {
    ...notice, role: "assistant", kind: "tool_use", tool_name: "spawn_agent",
    tool_input: { event: "started", agent_thread_id: "legacy-child", message: "Verify the release" },
    facets: { subagent: { id: "modern-child", name: "review", relation: "result", status: "completed" } },
  };
  expect(codexActivity(use, undefined)).toEqual({
    thread: "modern-child", event: "completed", taskName: "review", prompt: "Verify the release",
  });
  const legacyLaunch = { ...use, tool_input: undefined, facets: undefined };
  const result: Item = { ...notice, role: "user", kind: "tool_result" };
  expect(codexActivity(legacyLaunch, { ...result, text: '{"agent_id":42,"agent_thread_id":"v1-child","task_name":"/workspace/review"}' }))
    .toMatchObject({ thread: "v1-child", taskName: "review", event: "started" });
  expect(codexActivity(legacyLaunch, { ...result, text: '{"agent_id":42}' })).toBeUndefined();
  expect(codexActivity(legacyLaunch, { ...result, text: "No child was started" })).toBeUndefined();
});

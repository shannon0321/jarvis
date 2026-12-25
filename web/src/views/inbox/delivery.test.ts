import { describe, expect, it } from "vitest";
import type { InboxDeliverySummary, InboxViewItem } from "../../lib/types";
import { canSendToMain, isSending, outcomeOf, previewRest, refTarget, retryRunOf } from "./delivery";

const item = (over: Partial<InboxViewItem>): InboxViewItem => ({ id: "http:a", source: "demo", title: "t", preview: "p",
  started_at: "2026-12-10T04:00:00Z", updated_at: "2026-12-10T04:00:00Z", ...over });
const delivery = (over: Partial<InboxDeliverySummary>): InboxDeliverySummary => ({ rule_id: "builtin/owner-send", item_id: "http:a",
  version: "v1", state: "delivered", not_before: "2026-12-10T04:00:00Z", created_at: "2026-12-10T04:00:00Z", ...over });
const now = Date.parse("2026-12-10T04:00:00Z");

describe("the outcome line", () => {
  it("is what wants the owner first, then what is under way, then who dealt with it, then what was done", () => {
    const failed = delivery({ rule_id: "r2", state: "failed", run_id: "run-2" });
    const running = delivery({ rule_id: "r1", state: "running" });
    const done = delivery({ rule_id: "r0" });
    const all = [running, failed, done];
    expect(outcomeOf(item({ deliveries: all }), "open", now)).toEqual({ kind: "failed", delivery: failed });
    expect(outcomeOf(item({ deliveries: [done, running] }), "open", now)).toEqual({ kind: "running", delivery: running });
    expect(outcomeOf(item({ deliveries: [done], handled_by: "owner" }), "handled", now)).toEqual({ kind: "triage", delivery: done });
    expect(outcomeOf(item({ deliveries: [done] }), "handled", now)).toEqual({ kind: "delivered", delivery: done });
    expect(outcomeOf(item({ triage_note: "n" }), "open", now)).toBeNull();
    expect(outcomeOf(item({ todo_id: "todo_1" }), "open", now)).toEqual({ kind: "links" });
    expect(outcomeOf(item({ deliveries: [delivery({ reason: "gate_retiered" })] }), "open", now)).toBeNull();
    expect(retryRunOf(item({ deliveries: all }))).toBe("run-2");
  });

  it("waits for a later time, and goes when it is due", () => {
    const later = delivery({ state: "pending", not_before: "2026-12-10T05:00:00Z" });
    expect(outcomeOf(item({ deliveries: [later] }), "open", now)?.kind).toBe("waiting");
    expect(isSending(later, now)).toBe(false);
    expect(isSending(later, now + 3_595_000)).toBe(true);
  });
});

describe("Send to Main", () => {
  it("is offered until the version has gone there, is on its way or waits for a retry", () => {
    expect(canSendToMain(item({}))).toBe(true);
    expect(canSendToMain(item({ deliveries: [delivery({ rule_id: "alerts" })] }))).toBe(true);
    expect(canSendToMain(item({ deliveries: [delivery({ state: "skipped", reason: "quota" })] }))).toBe(true);
    for (const state of ["pending", "running", "delivered", "failed", "uncertain"] as const) {
      expect(canSendToMain(item({ deliveries: [delivery({ rule_id: "builtin/deliver-to-main", state })] }))).toBe(false);
    }
  });
});

it("says of a preview only what the title does not", () => {
  expect(previewRest("OK", "OK")).toBe("");
  expect(previewRest("Build failed", "Build failed Step test exited 1")).toBe("Step test exited 1");
  expect(previewRest("A very long first li…", "A very long first line and more")).toBe("…ne and more");
  expect(previewRest("Release", "Please confirm the release")).toBe("Please confirm the release");
  expect(previewRest("", "text")).toBe("text");
});

it("reads where a delivery went", () => {
  expect(refTarget("session:m1/s/1")).toEqual({ route: { name: "session", mid: "m1", sid: "s/1" } });
  expect(refTarget("todo:todo_1")).toEqual({ route: { name: "todos", id: "todo_1" } });
  expect(refTarget("https://example.com/1")).toEqual({ url: "https://example.com/1" });
  for (const ref of [undefined, "", "decision:d1", "javascript:alert(1)"]) expect(refTarget(ref)).toBeNull();
});

import { describe, expect, it } from "vitest";
import { waitSource, waitStart } from "./task-wait";
import { taskWait } from "./task-wait-info";
import type { ParkEvidence, TaskReview } from "./supervision";
import type { Todo } from "./todos";
import { todoView } from "../test-support/todo-view";

const now = Date.parse("2026-11-17T12:00:00Z");
const iso = (hoursAgo: number) => new Date(now - hoursAgo * 3_600_000).toISOString();
const receipt = (hoursAgo: number) => ({
  channel: "Email", url: "https://example.test/messages/7", sender: "Example sender", sent_at: iso(hoursAgo),
  request: "Please confirm the schedule", status: "sent",
});
const evidence = (hoursAgo: number): ParkEvidence => ({ kind: "person_reply", target: "Schedule owner", wake: "The owner replies in the thread", contact: receipt(hoursAgo), recorded_by: "recording-conversation" });
const make = (id: string, hoursAgo?: number): Todo => {
  const e = hoursAgo === undefined ? undefined : evidence(hoursAgo);
  return {
    id, title: `Example schedule ${id}`, origin: "main", view: todoView("someone_else"), created_at: iso(240), updated_at: iso(0),
    supervision: {
      supervisor: "main", state: "parked",
      parked: { reason: "Waiting for the schedule owner", until: iso(-24), waiting_on: "someone_else", count: 1, evidence: e },
      reviews: e ? [{ at: iso(hoursAgo! - 1), verdict: "parked", parks: 1, evidence: e }] : [],
    },
  };
};
const review = (e: ParkEvidence, at: number, parks: number): TaskReview => ({ at: iso(at), verdict: "parked", parks, evidence: e });
const prURL = "https://github.com/example/demo/pull/7";

describe("recorded external wait information", () => {
  it("uses the actual request time and marks the reply overdue at exactly 24 hours", () => {
    const todo = make("recorded", 24);
    const before = JSON.stringify(todo);
    expect(taskWait(todo, now - 1)?.overdue).toBe(false);
    expect(taskWait(todo, now)).toMatchObject({ kind: "person_reply", target: "Schedule owner", since: Date.parse(iso(24)), sinceRequest: true,
      contact: { sender: "Example sender", channel: "Email", sent_at: iso(24) }, wake: "The owner replies in the thread", overdue: true });
    expect(JSON.stringify(todo)).toBe(before);
  });

  it("keeps the first request across re-parks and newer confirmed reminders", () => {
    const todo = make("repark", 25);
    const first = evidence(100), last = evidence(25);
    last.contact!.url = "https://example.test/messages/8";
    last.recorded_by = "another-conversation";
    todo.supervision!.parked!.count = 2;
    todo.supervision!.parked!.evidence = last;
    todo.supervision!.reviews = [review(first, 99, 1), review(last, 24, 2)];
    expect(waitStart(todo, now)).toEqual({ at: Date.parse(iso(100)), request: true });
    expect(taskWait(todo, now)?.contact?.url).toBe(last.contact!.url);
    expect(taskWait(todo, now)?.overdue).toBe(true);
    // A recently sent reminder postpones overdue status, but does not reset the original age.
    last.contact!.sent_at = iso(1);
    expect(waitStart(todo, now).at).toBe(Date.parse(iso(100)));
    expect(taskWait(todo, now)?.overdue).toBe(false);
  });

  it("stops a wait streak when an Agent turn reset the park count", () => {
    const todo = make("new-turn", 2), first = evidence(100), last = evidence(2);
    todo.supervision!.reviews = [review(first, 99, 1), review(last, 1, 1)];
    expect(waitStart(todo, now).at).toBe(Date.parse(iso(2)));
  });

  it("keeps a review wait's start when only the PR query, fragment or trailing slash changes", () => {
    const todo = make("same-review", 25);
    const first: ParkEvidence = { ...evidence(100), kind: "merge_review", ready: true, url: `${prURL}?from=review#note` };
    const last: ParkEvidence = { ...evidence(25), kind: "merge_review", ready: true, url: `${prURL}/` };
    todo.supervision!.parked!.count = 2;
    todo.supervision!.parked!.evidence = last;
    todo.supervision!.reviews = [review(first, 99, 1), review(last, 24, 2)];
    expect(waitStart(todo, now).at).toBe(Date.parse(iso(100)));
  });

  it.each(["target", "channel", "object", "verdict"])("does not carry an age across a changed %s", (change) => {
    const todo = make("changed", 2), first = evidence(100), last = evidence(2);
    if (change === "target") first.target = "Another owner";
    if (change === "channel") first.contact!.channel = "Chat";
    if (change === "object") {
      first.kind = last.kind = "merge_review";
      first.ready = last.ready = true;
      first.url = "https://github.com/example/demo/pull/6";
      last.url = prURL;
    }
    todo.supervision!.parked!.count = 2;
    todo.supervision!.parked!.evidence = last;
    todo.supervision!.reviews = [change === "verdict" ? { at: iso(99), verdict: "rework" } : review(first, 99, 1), review(last, 1, 2)];
    expect(waitStart(todo, now).at).toBe(Date.parse(iso(2)));
  });

  it("uses a recorded park time for non-contact waits, not the task creation date", () => {
    const todo = make("event");
    const e: ParkEvidence = { kind: "external_event", target: "Published version", url: "https://example.test/releases/7", wake: "Version 7 is published" };
    todo.supervision!.parked!.evidence = e;
    todo.supervision!.reviews = [review(e, 30, 1)];
    expect(taskWait(todo, now)).toMatchObject({ kind: "external_event", since: Date.parse(iso(30)), sinceRequest: false, contact: undefined, overdue: false });
  });

  it("leaves a park without evidence to its gate, and times it by its recorded history alone", () => {
    const todo = make("bare");
    expect(taskWait(todo, now)).toBeUndefined();
    expect(waitStart(todo, now)).toEqual({ at: undefined, request: false });
    todo.supervision!.reviews = [{ at: iso(18), verdict: "parked", reason: todo.supervision!.parked!.reason, waiting_on: "someone_else", parks: 1 }];
    expect(waitStart(todo, now)).toEqual({ at: Date.parse(iso(18)), request: false });
  });

  it.each([undefined, "", "javascript:alert(1)"])("shows no source for a park's missing or unsafe evidence URL: %s", (url) => {
    const todo = make("missing-source");
    todo.supervision!.parked!.evidence = { kind: "external_event", target: "Published version", url, wake: "The version changes" };
    expect(taskWait(todo, now)?.sources).toEqual([]);
  });

  it.each(["draft", "failed", "unknown", "future", "bad-time", "bad-url", "missing-sender", "missing-request", "missing-channel"])("does not report a %s contact as a confirmed request", (bad) => {
    const todo = make(bad, 48), c = todo.supervision!.parked!.evidence!.contact!;
    if (["draft", "failed", "unknown"].includes(bad)) c.status = bad;
    if (bad === "future") c.sent_at = iso(-1);
    if (bad === "bad-time") c.sent_at = "not-a-date";
    if (bad === "bad-url") c.url = "javascript:alert(1)";
    if (bad === "missing-sender") c.sender = "";
    if (bad === "missing-request") c.request = "";
    if (bad === "missing-channel") c.channel = "";
    const wait = taskWait(todo, now);
    expect(wait?.contact).toBeUndefined();
    expect(wait?.overdue).toBe(false);
    expect(waitStart(todo, now).request).toBe(false);
  });

  it.each(["not-ready", "missing-object", "not-a-review"])("does not turn %s review evidence into a contact or overdue wait", (bad) => {
    const todo = make("invalid-review", 96);
    const e: ParkEvidence = { ...evidence(96), kind: "merge_review", ready: true, url: prURL };
    if (bad === "not-ready") e.ready = false;
    if (bad === "missing-object") e.url = undefined;
    if (bad === "not-a-review") e.url = "https://example.test/releases/7";
    todo.supervision!.parked!.evidence = e;
    expect(taskWait(todo, now)).toMatchObject({ contact: undefined, overdue: false });
  });

  it("uses the exact 72-hour deadline for a ready review, including a decorated URL", () => {
    const todo = make("review-link", 72);
    const e: ParkEvidence = { ...evidence(72), kind: "merge_review", ready: true, url: prURL };
    todo.supervision!.parked!.evidence = e;
    expect(taskWait(todo, now - 1)?.overdue).toBe(false);
    expect(taskWait(todo, now)).toMatchObject({ contact: { status: "sent" }, overdue: true });
    e.url = `${prURL}?from=review#comment`;
    expect(taskWait(todo, now)).toMatchObject({ contact: { status: "sent" }, overdue: true });
  });

  it("recognizes a merge request with a fragment", () => {
    const todo = make("review-link", 96);
    todo.supervision!.parked!.evidence = { ...evidence(96), kind: "merge_review", ready: true, url: "https://example.test/team/demo/-/merge_requests/7#note" };
    expect(taskWait(todo, now)).toMatchObject({ contact: { status: "sent" }, overdue: true });
  });

  it("marks a fallback date due without inventing a contact", () => {
    const todo = make("date");
    todo.supervision!.parked!.until = iso(0);
    todo.supervision!.parked!.evidence = { kind: "date", target: "Scheduled opening", wake: "The opening date arrives" };
    expect(taskWait(todo, now - 1)?.overdue).toBe(false);
    expect(taskWait(todo, now)).toMatchObject({ kind: "date", overdue: true });
  });

  it("says nothing for completed work, a review or a decision", () => {
    const todo = make("done", 48);
    expect(taskWait({ ...todo, done_at: iso(0) }, now)).toBeUndefined();
    expect(taskWait({ ...todo, supervision: { ...todo.supervision!, state: "pending_review" } }, now)).toBeUndefined();
    expect(taskWait({ ...todo, id: "todo_od_1", ask: { outcome: "decide", verdict: "Choose a date", asked_at: iso(1) } }, now)).toBeUndefined();
  });

  it.each(["javascript:alert(1)", "data:text/html,example", "https://user:secret@example.test/thread/1", "https://example.test/", "not a URL"])("does not expose an unsafe or unrecorded source %s", (url) => {
    expect(waitSource(url)).toBeUndefined();
  });
});

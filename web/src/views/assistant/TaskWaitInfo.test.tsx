// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterAll, afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { formatDate, initI18n, t } from "../../i18n";
import { stateName } from "../../lib/state-labels";
import { reset } from "../../lib/store";
import { todoLook, TODO_STATUS_INFO, type Todo } from "../../lib/todos";
import { todoView } from "../../test-support/todo-view";
import { TaskWaitInfo } from "./TaskWaitInfo";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const NOW = new Date("2026-11-17T12:00:00Z").getTime();
const contact = { channel: "Email", url: "https://example.test/thread/7", sender: "Riley", sent_at: "2026-11-15T08:00:00Z", request: "Please confirm the revised date", status: "sent" };
// a park checked next a day from now: one long past its check would float into Needs you (lib/todo-place.ts nudge)
const makeTodo = (evidence?: Record<string, unknown>, more: Record<string, unknown> = {}): Todo => ({
  id: "wait-1", title: "Example rollout", created_at: "2026-11-01T00:00:00Z", updated_at: "2026-11-17T11:00:00Z", view: todoView("someone_else"),
  supervision: { supervisor: "conversation-1", state: "parked", parked: { reason: "Waiting on the external team", until: "2026-11-18T12:00:00Z", waiting_on: "someone_else", count: 1, evidence } },
  ...more,
} as Todo);

let host: HTMLDivElement;
let root: Root;
let fetchMock: ReturnType<typeof vi.fn>;
const render = async (todo: Todo) => act(async () => { root.render(<TaskWaitInfo todo={todo} />); });
const text = (selector: string) => host.querySelector<HTMLElement>(selector)?.textContent ?? "";

beforeAll(async () => { await initI18n("en"); });
afterAll(async () => { await initI18n("zh-Hans"); });

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["Date"] });
  vi.setSystemTime(NOW);
  fetchMock = vi.fn();
  vi.stubGlobal("fetch", fetchMock);
  host = document.createElement("div"); document.body.append(host); root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove(); reset(); vi.useRealTimers(); vi.unstubAllGlobals(); vi.restoreAllMocks();
});

describe("task wait information", () => {
  it("calls a confirmed handoff a wait and names the receiving to-do in the detail", async () => {
    const at = new Date(NOW - 61 * 60_000).toISOString();
    const until = new Date(NOW + 60 * 60_000).toISOString();
    const check = "Check the sign-in screen";
    const todo = makeTodo(undefined, {
      id: "candidate", title: "candidate", origin: "conversation-1", updated_at: at,
      supervision: { supervisor: "conversation-1", state: "parked",
        reviews: [{ at, verdict: "parked", waiting_on: "todo_handoff", parks: 1, reason: check }],
        parked: { reason: check, until, waiting_on: "todo_handoff", count: 1,
          handoff: { todo_id: "shared-verification", title: "Release verification", check } },
      },
    });
    // a handoff park waits on its prerequisite to-do, outside it (Pillar 4): Waiting on external, not Paused
    expect(todoLook(todo, "follow_up").label).toBe(stateName("waiting"));
    expect(todoLook(todo, "needs_you").label).toBe(TODO_STATUS_INFO.needs_you.label);
    await render(todo);
    expect(text("[data-wait-target]")).toBe("Release verification");
    expect(text("[data-wait-wake]")).toBe(check);
    expect(host.textContent).toContain(t("task-wait.handoff_deadline", { time: formatDate(until, { dateStyle: "medium", timeStyle: "short" }) }));
    expect(host.querySelector("[data-wait-contact-missing]")).toBeNull();
  });

  it("shows the recorded person request, sender, age, wake and source without substituting the recorder", async () => {
    let tick: (() => void) | undefined;
    vi.spyOn(globalThis, "setInterval").mockImplementation((callback) => { tick = callback as () => void; return {} as ReturnType<typeof setInterval>; });
    const todo = makeTodo({ kind: "person_reply", target: "Design team", wake: "They confirm a date", contact, recorded_by: "recorder-not-sender", url: "https://example.test/evidence/7" });
    await render(todo);
    const info = host.querySelector<HTMLElement>('[data-task-wait-info="wait-1"]')!;
    expect(info.dataset.waitKind).toBe("person_reply");
    expect(text("[data-wait-target]")).toContain("Design team");
    expect(text("[data-wait-age]")).toContain("2 days");
    expect(text("[data-wait-contact]")).toContain("Riley");
    expect(text("[data-wait-request]")).toContain(contact.request);
    expect(text("[data-wait-wake]")).toContain("They confirm a date");
    expect([...host.querySelectorAll<HTMLAnchorElement>("[data-wait-source]")].map(a => a.href)).toEqual(["https://example.test/evidence/7"]);
    expect(text("[data-wait-source]")).toBe("Open source");
    expect(info.querySelector<HTMLAnchorElement>("[data-wait-source]")?.title).toBe("https://example.test/evidence/7");
    expect(fetchMock).not.toHaveBeenCalled();
    expect(info.textContent).not.toContain("recorder-not-sender");
    expect(info.dataset.waitOverdue).toBe("true");
    expect(host.querySelector("[data-wait-due]")).not.toBeNull();
    vi.setSystemTime(NOW + 21 * 3600_000);
    await act(async () => tick?.());
    expect(text("[data-wait-age]")).toContain("3 days");
  });

  it("shows a ready review source, while unknown and unsafe URLs are never linked", async () => {
    const review = makeTodo({ kind: "merge_review", target: "Example PR", wake: "Review is approved", ready: true, url: "https://example.test/review/8", contact: { ...contact, url: "javascript:alert(1)" } });
    await render(review);
    expect(host.querySelector('[data-wait-kind="merge_review"]')).not.toBeNull();
    expect(host.querySelector('[data-wait-contact]')).toBeNull();
    expect(host.querySelectorAll("a[href^='javascript:']")).toHaveLength(0);
    expect(host.querySelectorAll("a[href='https://example.test/review/8']")).toHaveLength(1);
    expect(text("[data-wait-wake]")).toContain("Review is approved");
    await render(makeTodo({ kind: "date", target: "Release window", wake: "The date arrives", until: "2026-11-18T00:00:00Z", url: "https://example.test/calendar/3", recorded_by: "Supervisor" }));
    expect(host.querySelector('[data-wait-kind="date"]')).not.toBeNull();
    expect(host.querySelector('[data-wait-contact-missing]')).toBeNull();
    expect([...host.querySelectorAll<HTMLAnchorElement>("[data-wait-source]")].map(a => a.href)).toEqual(["https://example.test/calendar/3"]);
    await render(makeTodo({ kind: "external_event", target: "Deployment", wake: "Health check passes", url: "javascript:alert(1)" }));
    expect(host.querySelector('[data-wait-contact-missing]')).toBeNull();
    expect(host.querySelectorAll("[data-wait-source]")).toHaveLength(0);
    expect(host.textContent).not.toContain("Source 1");
  });

  it("shows an external event's target, source and wake once, with no fallback time or provenance note", async () => {
    // The recorded target may describe a prompt to the owner in free text: it is shown as written, never read as a sent
    // request or as an owner decision.
    const todo = makeTodo({ kind: "external_event", target: "Read-only permission prompt already sent", wake: "The connector's preflight passes",
      url: "https://example.test/connector/permissions/4", recorded_by: "Supervisor" });
    todo.supervision!.parked!.waiting_on = "external_event";
    todo.supervision!.parked!.until = "2026-11-16T12:00:00Z"; // a day past
    await render(todo);
    const info = host.querySelector<HTMLElement>('[data-task-wait-info="wait-1"]')!;
    expect(info.dataset.waitKind).toBe("external_event");
    expect(text("[data-wait-target]")).toBe(`${t("task-wait.kind_external_event")}${t("task-wait.target", { target: "Read-only permission prompt already sent" })}`);
    expect([...host.querySelectorAll<HTMLAnchorElement>("[data-wait-source]")].map(a => a.href)).toEqual(["https://example.test/connector/permissions/4"]);
    expect(text("[data-wait-source]")).toBe(t("task-wait.source_link"));
    expect(text("[data-wait-wake]")).toContain("The connector's preflight passes");
    // its fallback time has passed: it says to follow up, not when Persona would look again
    expect(host.querySelector("[data-wait-due]")).not.toBeNull();
    expect(host.querySelector("[data-wait-recheck]")).toBeNull();
    expect(info.textContent).not.toContain("Supervisor");
    for (const sel of ["[data-wait-contact]", "[data-wait-request]", "[data-testid='wait-reminder']"]) expect(host.querySelector(sel)).toBeNull();
  });

  it("says one sentence once, drops a link back to the to-do itself and says when it is looked at again", async () => {
    const said = "Main or the owner confirms the go-live";
    const todo = makeTodo({ kind: "external_event", target: said, wake: said, url: "https://hub.example.test/todos/wait-1" }, {});
    const nextCheck = new Date(NOW);
    nextCheck.setDate(nextCheck.getDate() + 1);
    todo.supervision!.parked = { ...todo.supervision!.parked!, reason: said, until: nextCheck.toISOString() };
    await render(todo);
    const info = host.querySelector<HTMLElement>('[data-task-wait-info="wait-1"]')!;
    expect(info.textContent!.split(said)).toHaveLength(2);
    expect(host.querySelector("[data-wait-wake]")).toBeNull();
    expect(host.querySelector("[data-wait-reason]")).toBeNull();
    expect(host.querySelectorAll("[data-wait-source]")).toHaveLength(0);
    expect(info.textContent).not.toContain("hub.example.test");
    expect(text("[data-wait-recheck]")).toBe(t("task-wait.recheck_tomorrow"));
  });

  it("never says that a request or evidence is missing", async () => {
    for (const evidence of [
      { kind: "person_reply", target: "Design team", wake: "They reply" },
      { kind: "merge_review", target: "Review team", wake: "Approval and merge", ready: true, url: "https://github.com/example/demo/pull/7" },
    ]) {
      await render(makeTodo(evidence));
      expect(host.querySelector("[data-wait-contact]")).toBeNull();
      expect(host.querySelector("details")).toBeNull();
    }
  });

  it("shows one source when the request receipt is the PR page", async () => {
    const url = "https://github.com/example/demo/pull/7";
    await render(makeTodo({ kind: "merge_review", target: "Review team", wake: "Review and merge", ready: true, url, contact: { ...contact, url } }));
    expect(host.querySelectorAll(`a[href="${url}"]`)).toHaveLength(1);
    expect(text("[data-wait-contact]")).toContain("Riley");
    expect(host.querySelector("[data-wait-contact-missing]")).toBeNull();
  });

  it.each([
    ["https://github.com/example/demo/pull/73", "PR #73"],
    ["https://github.com/example/demo/issues/912", "issue #912"],
    ["https://github.com/example/demo/issues/912#issuecomment-42", "Comment on #912"],
    ["https://github.com/example/demo/pull/73#discussion_r42", "Comment on #73"],
    ["https://github.com/example/demo/pull/73#pullrequestreview-42", "Comment on #73"],
    ["https://github.com/example/demo/pull/73/files#r42", "Comment on #73"],
    ["https://github.com.example.test/example/demo/pull/73", "Open source"],
  ])("names the GitHub source %s rather than numbering it", async (url, label) => {
    await render(makeTodo({ kind: "external_event", target: "A review", wake: "A response arrives", url }));
    const source = host.querySelector<HTMLAnchorElement>("[data-wait-source]")!;
    expect(source.textContent).toBe(label);
    expect(source.href).toBe(url);
    expect(source.title).toBe(url);
    expect(fetchMock).not.toHaveBeenCalled();
  });

  it("names the issue comment in Simplified Chinese", async () => {
    await initI18n("zh-Hans");
    try {
      await render(makeTodo({ kind: "external_event", target: "A reply", wake: "A response arrives",
        url: "https://github.com/example/demo/issues/912#issuecomment-42" }));
      expect(text("[data-wait-source]")).toBe("#912 \u4e0b\u7684\u7559\u8a00");
    } finally {
      await initI18n("en");
    }
  });

  it.each(["applink.feishu.cn", "applink.larksuite.com"])("names the matching recorded Lark topic on %s, never an unrelated topic", async (host) => {
    const url = `https://${host}/client/thread/open?open_chat_id=oc_example_group&open_thread_id=omt_example_topic`;
    const todo = makeTodo({ kind: "external_event", target: "Support team", wake: "The topic changes", url }, {
      thread: { channel: "feishu", chat_id: "oc_example_group", thread_id: "omt_example_topic", title: "Release questions" },
    });
    await render(todo);
    expect(text("[data-wait-source]")).toBe("Release questions");
    todo.thread = { ...todo.thread!, thread_id: "omt_another_topic", title: "Unrelated topic" };
    await render(todo);
    expect(text("[data-wait-source]")).toBe("Lark conversation");
    expect(text("[data-wait-source]")).not.toContain("Unrelated");
    todo.thread = { ...todo.thread!, thread_id: "omt_example_topic", chat_id: "oc_another_group" };
    await render(todo);
    expect(text("[data-wait-source]")).toBe("Lark conversation");
  });

  it("keeps a recorded Lark group name in the contact link without duplicating the receipt", async () => {
    const url = "https://applink.feishu.cn/client/chat/open?open_chat_id=oc_example_group";
    const todo = makeTodo({ kind: "person_reply", target: "Support team", wake: "They reply", url,
      contact: { ...contact, url, channel: "Release support group" } });
    await render(todo);
    expect(text("[data-wait-contact]")).toContain("Release support group");
    expect(host.querySelectorAll(`a[href="${url}"]`)).toHaveLength(1);
    expect(host.textContent).not.toContain("Source 1");
  });

  it.each([undefined, "", "not a URL"])("omits an absent or unsafe source without an ordinal placeholder: %s", async (url) => {
    await render(makeTodo({ kind: "external_event", target: "A version", wake: "Version changes", url }));
    expect(host.querySelectorAll("[data-wait-source]")).toHaveLength(0);
    expect(host.textContent).not.toContain("Source 1");
  });

  it("lets waiting text select its task row while contact links remain separate", async () => {
    const select = vi.fn();
    const todo = makeTodo({ kind: "person_reply", target: "Design team", wake: "They reply", contact });
    await act(async () => root.render(<div onClick={select}><TaskWaitInfo todo={todo} /></div>));
    await act(async () => host.querySelector<HTMLElement>("[data-wait-target]")!.click());
    expect(select).toHaveBeenCalledTimes(1);
    const link = host.querySelector<HTMLAnchorElement>("[data-wait-contact]")!;
    link.addEventListener("click", (event) => event.preventDefault(), { once: true });
    await act(async () => link.click());
    expect(select).toHaveBeenCalledTimes(1);
    expect(fetchMock).not.toHaveBeenCalled();
  });
});

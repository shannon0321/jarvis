// @vitest-environment jsdom
// The mission rail over the real store: what became of a piece of work moves its line and nothing else, and it asks nothing
// itself (DecisionDock.test.tsx has the questions). The hub is faked; the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});

import { t } from "../../i18n";
import { resetCachedDecisions } from "../../lib/decisions";
import { getState, refresh, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import { MissionProvider } from "./mission-context";
import { MissionRail } from "./MissionRail";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("the rail beside the main conversation", () => {
  const at = "2026-11-10T08:00:00Z";
  const revision = "2026-11-10T08:00:01.123456Z";
  const personal: Todo = {
    id: "errand", title: "Pick up the parcel", manager: "example", created_at: at, updated_at: revision, remind_at: at, agents: [],
    view: {
      phase: "todo", section: "todo", reason: "rest", rank: 0, next_actor: "owner", action_policy_version: 1,
      attention: { reason: "unassigned", state: "actionable", revision, primary_action_id: "complete" },
      actions: [{ id: "complete", kind: "complete_plain_todo", requires_confirm: true }],
    },
  };
  let host: HTMLDivElement;
  let root: Root;
  let todos: Todo[];
  let answer: () => Response;
  const button = (scope: Element, text: string) => [...scope.querySelectorAll("button")].find((b) => b.textContent === text)!;
  const click = (button: HTMLButtonElement) => act(async () => button.click());

  beforeEach(() => {
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
    resetCachedDecisions();
    vi.stubGlobal("fetch", async (url: string, init?: RequestInit) => {
      const path = new URL(url, location.href).pathname;
      if (init?.method && init.method !== "GET") return answer();
      return Response.json(path.endsWith("/todos") ? { todos } : path.endsWith("/assistant") ? { main: "main", conversations: [] } : path.endsWith("/decisions") ? { decisions: [] } : {});
    });
  });
  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.unstubAllGlobals();
  });

  async function openRail() {
    await refresh();
    await act(async () => root.render(<MissionProvider><MissionRail /></MissionProvider>));
    await act(async () => vi.dynamicImportSettled());
  }

  it("finishes a reminder straight into today's, never through what is in progress, and says no time it took", async () => {
    const memo = { ...personal, title: "Keep the receipt", created_at: "2026-11-07T08:00:00Z", remind_at: null, view: { ...personal.view!, attention: undefined } };
    const work = { ...personal, id: "work", title: "Ship it", remind_at: undefined, origin: "main", agents: [{ machine_id: "mac", session_id: "s1", linked_at: at }],
      view: { phase: "working", section: "working", reason: "agent_running", rank: 0, since: at, next_actor: "system", action_policy_version: 1 } } as Todo;
    todos = [memo, work];
    const zone = (id: string) => host.querySelector(`[data-rail-zone="${id}"]`);
    const heading = (id: string) => zone(id)?.querySelector("h2")?.textContent;
    await openRail();
    const before = heading("active");
    expect(zone("reminders")?.textContent).toContain(memo.title);
    const done = new Date().toISOString();
    answer = () => Response.json({ todo: { ...memo, updated_at: done, done_at: done, view: undefined } });
    await click(button([...host.querySelectorAll("li")].find((li) => li.textContent?.includes(memo.title))!, t("assistant-tasks.personal_complete")));
    expect(getState().todos.find((todo) => todo.id === memo.id)?.done_at).toBe(done);
    expect([heading("active"), zone("active")?.textContent?.includes(memo.title)]).toEqual([before, false]);
    expect(zone("reminders")).toBeNull();
    expect(zone("done")).not.toBeNull();
    expect(host.textContent).not.toContain("用时");
  });
});

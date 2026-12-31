// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { initI18n } from "../i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const apiMock = vi.fn();
const navigateMock = vi.fn();
const openTaskMock = vi.fn();
const openPanelMock = vi.fn();
const copyTextMock = vi.fn().mockResolvedValue(true);
const toastMock = vi.fn();

let storeState: Record<string, unknown> = {};
const storeListeners = new Set<() => void>();
function emitStore(patch: Record<string, unknown>) {
  storeState = { ...storeState, ...patch };
  storeListeners.forEach((l) => l());
}

vi.mock("../lib/api", () => ({
  api: (...args: unknown[]) => apiMock(...args),
  enc: encodeURIComponent,
  errorText: (e: unknown) => (e instanceof Error ? e.message : String(e)),
  ApiError: class ApiError extends Error {
    status: number;
    constructor(status: number, message: string) {
      super(message);
      this.status = status;
    }
  },
  onCredentialChange: () => () => {},
  credentialOwner: () => "test-owner",
  getToken: () => "tok",
}));

vi.mock("../lib/store", () => ({
  useStore: (selector: (s: Record<string, unknown>) => unknown) => {
    const [, setTick] = React.useState(0);
    React.useEffect(() => {
      const l = () => setTick((n) => n + 1);
      storeListeners.add(l);
      return () => {
        storeListeners.delete(l);
      };
    }, []);
    return selector(storeState);
  },
  getState: () => storeState,
  getSession: (mid: string, sid: string) =>
    ((storeState.sessions as Record<string, Session[]>)?.[mid] ?? []).find((s) => s.session_id === sid),
  taskSessionLookup: () => () => undefined,
  hubHas: () => false,
  larkOn: () => false,
  onHubEvent: () => () => {},
  dropSession: () => {},
  upsertSession: () => {},
  refresh: () => Promise.resolve(),
  todosPushed: () => {},
}));

vi.mock("../lib/handoff", async () => {
  const actual = await vi.importActual<typeof import("../lib/handoff")>("../lib/handoff");
  return {
    ...actual,
    openTask: (...args: unknown[]) => openTaskMock(...args),
  };
});

vi.mock("../lib/router", async () => ({ ...await vi.importActual<typeof import("../lib/router")>("../lib/router"), navigate: (...args: unknown[]) => navigateMock(...args) }));

vi.mock("../lib/panel", () => ({
  openPanel: (...args: unknown[]) => openPanelMock(...args),
  closePanel: () => {},
}));

vi.mock("../lib/toast", async () => {
  const actual = await vi.importActual<typeof import("../lib/toast")>("../lib/toast");
  return {
    ...actual,
    toast: (...args: unknown[]) => toastMock(...args),
  };
});

vi.mock("./atoms", async () => {
  const actual = await vi.importActual<typeof import("./atoms")>("./atoms");
  return {
    ...actual,
    copyText: (...args: unknown[]) => copyTextMock(...args),
    toast: (...args: unknown[]) => toastMock(...args),
  };
});

import React from "react";
import { getKnownArchivedSessions, noteArchivedList } from "../lib/agent-archives";
import { FOCUS_DECISION_EVENT, type FocusDecisionDetail } from "../lib/entity-reference-live";
import { resetCachedDecisions } from "../lib/decisions";
import { EMPTY_MISSION, MissionContext, missionStore } from "../lib/mission-store";
import type { Todo } from "../lib/todos";
import { todoView } from "../test-support/todo-view";
import { forgetMarkdown } from "./markdown-cache";
import { Markdown } from "./Markdown";
import { Answer } from "../views/chat/Answer";
import type { Session } from "../lib/types";

function makeSession(overrides: Partial<Session> & { machine_id: string; session_id: string }): Session {
  return {
    title: "Worker session",
    cwd: "/repo",
    assistant: false,
    started_by_persona: true,
    pending_interactions: 0,
    seen_at: "",
    state: "working",
    state_since: "",
    status: "working",
    updated_at: "2026-12-17T08:00:00Z",
    ...overrides,
  };
}

let host: HTMLDivElement;
let root: Root;

async function flush() {
  for (let i = 0; i < 6; i++) {
    await act(async () => {
      await Promise.resolve();
      await vi.dynamicImportSettled();
    });
  }
}

beforeEach(async () => {
  await initI18n("zh-Hans");
  forgetMarkdown();
  resetCachedDecisions();
  noteArchivedList([]);
  apiMock.mockReset();
  navigateMock.mockReset();
  openTaskMock.mockReset();
  openPanelMock.mockReset();
  copyTextMock.mockReset();
  toastMock.mockReset();
  storeListeners.clear();
  storeState = {
    todos: [
      {
        id: "todo_1312a951a1ad634d",
        title: "Initial closed title",
        done_at: "2026-12-17T06:00:00Z",
        created_at: "2026-12-17T05:00:00Z",
        updated_at: "2026-12-17T06:00:00Z",
        agents: [{ machine_id: "box-a", session_id: "agy-550e8400-e29b-41d4-a716-446655440000", linked_at: "2026-12-17T05:00:00Z" }],
      },
    ],
    todosLoaded: true,
    sessions: {
      "box-a": [
        makeSession({
          machine_id: "box-a",
          session_id: "agy-550e8400-e29b-41d4-a716-446655440000",
          title: "Primary worker",
          state: "working",
          status: "working",
        }),
        makeSession({
          machine_id: "box-a",
          session_id: "deadbeef-1111-2222-3333-444444444444",
          title: "Hex matched worker",
          state: "idle",
          status: "idle",
        }),
      ],
    },
    sessionSummaries: [],
    taskRows: {},
    sessionCounts: null,
    features: [],
    machines: [{ id: "box-a", name: "Workbox", online: true }],
    loaded: true,
  };
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("EntityReference & Markdown AST integration", () => {
  it("renders raw labels on internal task links as the same live chip as a bare ID", () => {
    const id = "todo_abcdef0123456789";
    const path = `/todos/${id}`;
    const query = `/todos?id=${id}`;
    const external = `https://example.com${path}`;
    const md = [
      `\`${id}\``,
      `[\`${id}\`](${path})`,
      `[${id}](${path})`,
      `[\`${id}\`](${query})`,
      `[${id}](${query})`,
      `[${id}](${location.origin}${path})`,
      `[View audit](${path})`,
      `[Review details](${query})`,
      `[\`${id}\`](${external})`,
      `[\`todo_1312a951a1ad634d\`](${path})`,
    ].join("\n\n");
    const child: Todo = {
      id, title: "Review the audit", part_of: "todo_1312a951a1ad634d",
      created_at: "2026-12-17T08:00:00Z", updated_at: "2026-12-17T08:00:00Z",
      view: todoView("agent_running"),
    };
    const existing = storeState.todos as unknown[];
    const mission = missionStore({ ...EMPTY_MISSION, fresh: [], online: true, known: true, reading: false, hold: () => {} });
    act(() => root.render(
      <MissionContext.Provider value={mission}><Markdown text={md} mid="box-a" entityRefs /></MissionContext.Provider>,
    ));
    const paragraphs = [...host.querySelectorAll("p")];
    expect(paragraphs.slice(6).map((p) => {
      const link = p.querySelector("a");
      return [link?.textContent, link?.getAttribute("href"), p.querySelector("[data-entity-ref]")];
    })).toEqual([
      ["View audit", path, null],
      ["Review details", query, null],
      [id, external, null],
      ["todo_1312a951a1ad634d", path, null],
    ]);

    const taskLink = paragraphs[1].querySelector("a")!;
    expect(taskLink.getAttribute("href")).toBe(path);
    act(() => taskLink.click());
    expect(openTaskMock).toHaveBeenCalledWith(id);

    act(() => emitStore({ todos: [...existing, child] }));
    const chips = [...host.querySelectorAll("[data-entity-ref=todo]")];
    expect(chips).toHaveLength(6);
    expect(chips.map((chip) => ({
      title: chip.querySelector("[data-entity-label=title]")?.textContent,
      mark: chip.querySelector("[data-mark]")?.getAttribute("data-mark"),
      href: chip.querySelector("a")?.getAttribute("href"),
    }))).toEqual([query, path, path, query, query, path].map((href) => ({ title: child.title, mark: "live", href })));

    act(() => emitStore({
      todos: [...existing, { ...child, title: "Audit reviewed", done_at: child.updated_at, view: todoView("completed") }],
    }));
    expect(chips.map((chip) => ({
      title: chip.querySelector("[data-entity-label=title]")?.textContent,
      mark: chip.querySelector("[data-mark]")?.getAttribute("data-mark"),
    }))).toEqual(Array(6).fill({ title: "Audit reviewed", mark: "done" }));
    expect(apiMock).not.toHaveBeenCalled();
  });

  it("keeps entity references disabled outside main chat and separates markdown-cache keys", () => {
    const md = "See `todo_1312a951a1ad634d` and [`todo_1312a951a1ad634d`](/todos/todo_1312a951a1ad634d).";
    act(() => root.render(<Markdown text={md} />));
    expect(host.querySelector("[data-entity-ref]")).toBeNull();

    // Same markdown with entityRefs=true must NOT reuse the cached unlinked tree.
    act(() => root.render(<Markdown text={md} entityRefs />));
    expect(host.querySelectorAll('[data-entity-ref="todo"]')).toHaveLength(2);
    expect(apiMock).not.toHaveBeenCalled();

    // Answer without entityRefs keeps references disabled; with entityRefs enables them.
    act(() => root.render(<Answer item={{ id: "i1", seq: 1, kind: "text", role: "assistant", text: md }} mid="box-a" sid="s1" />));
    expect(host.querySelector("[data-entity-ref]")).toBeNull();

    act(() => root.render(<Answer item={{ id: "i1", seq: 1, kind: "text", role: "assistant", text: md }} mid="box-a" sid="s1" entityRefs />));
    expect(host.querySelectorAll('[data-entity-ref="todo"]')).toHaveLength(2);
  });

  it("renders inline code, bold, and tables while exempting fenced code, existing links, git SHAs, and streaming tails", () => {
    const md = [
      "查看 `todo_1312a951`、**todo_1312a951a1ad634d** 和 Agent `deadbeef`，不要链接 commit `aeeb2fc1`。",
      "",
      "[已有链接](https://example.com/todos/todo_1312a951a1ad634d)",
      "",
      "```",
      "todo_1312a951a1ad634d",
      "agy-550e8400-e29b-41d4-a716-446655440000",
      "```",
      "",
      "| 任务 | Agent | Commit |",
      "| --- | --- | --- |",
      "| `todo_1312a951` | `deadbeef` | `deadbeef` |",
    ].join("\n");

    act(() => root.render(<Markdown text={md} entityRefs />));

    const refs = [...host.querySelectorAll<HTMLElement>("[data-entity-ref]")].map((el) => [
      el.dataset.entityRef,
      el.dataset.entityRaw,
    ]);
    expect(refs).toEqual([
      ["todo", "todo_1312a951"],
      ["todo", "todo_1312a951a1ad634d"],
      ["agent", "deadbeef"],
      ["todo", "todo_1312a951"],
      ["agent", "deadbeef"],
    ]);
    // Inside fenced <pre>, zero entity refs.
    expect(host.querySelector("pre [data-entity-ref]")).toBeNull();
    // Commit cell under `Commit` column was exempted.
    const cells = [...host.querySelectorAll("td")];
    expect(cells[2]?.querySelector("[data-entity-ref]")).toBeNull();

    // Streaming partial tail must not link trailing open ID while earlier closed ID stays linked.
    act(() => root.render(<Markdown text="已完成 `todo_1312a951a1ad634d`，正在写 todo_1312a951" streaming entityRefs />));
    const streamingRefs = [...host.querySelectorAll<HTMLElement>("[data-entity-ref]")].map((el) => el.dataset.entityRaw);
    expect(streamingRefs).toEqual(["todo_1312a951a1ad634d"]);
  });

  it("displays resolved titles in chips, truncates long titles compactly, keeps full IDs in hover/focus tooltips, and updates live from Store", () => {
    act(() => root.render(<Markdown text="查看 `todo_1312a951a1ad634d` 和 `agy-550e8400-e29b-41d4-a716-446655440000`。" entityRefs />));

    const todoWrap = host.querySelector<HTMLElement>('[data-entity-ref="todo"]')!;
    const agentWrap = host.querySelector<HTMLElement>('[data-entity-ref="agent"]')!;
    expect(todoWrap.querySelector('[data-entity-label="title"]')?.textContent).toBe("Initial closed title");
    expect(agentWrap.querySelector('[data-entity-label="title"]')?.textContent).toBe("Primary worker");
    expect(agentWrap.querySelector('[data-entity-dot="working"]')?.className).toContain("bg-status-working");

    act(() => {
      todoWrap.dispatchEvent(new MouseEvent("mouseover", { bubbles: true }));
    });
    expect(document.querySelector("[data-entity-tooltip-title]")?.textContent).toBe("Initial closed title");
    expect(document.querySelector("[data-entity-tooltip-id]")?.textContent).toBe("todo_1312a951a1ad634d");
    expect(document.querySelector("[data-entity-tooltip-machine]")?.textContent).toBe("Workbox");

    // Mutate Store title to a very long title -> chip truncates compactly while tooltip shows full title and full ID.
    const longTitle = "这是一个非常长的用于验证内联实体引用芯片自动截断效果的待办任务标题名称";
    act(() => {
      emitStore({
        todos: [
          {
            id: "todo_1312a951a1ad634d",
            title: longTitle,
            done_at: null,
            created_at: "2026-12-17T05:00:00Z",
            updated_at: "2026-12-17T09:00:00Z",
          },
        ],
      });
    });
    const truncated = todoWrap.querySelector('[data-entity-label="title"]')?.textContent ?? "";
    expect(truncated.endsWith("…")).toBe(true);
    expect(truncated.length).toBeLessThan(longTitle.length);
    expect(document.querySelector("[data-entity-tooltip-title]")?.textContent).toBe(longTitle);
    expect(document.querySelector("[data-entity-tooltip-id]")?.textContent).toBe("todo_1312a951a1ad634d");
  });

  it("opens closed Todo straight in its window, omits copy buttons across entity kinds, and preserves selection, Ctrl/⌘ click, and ordinary inline code copy", async () => {
    act(() =>
      root.render(
        <Markdown
          text="查看 `todo_1312a951`、`agy-550e8400-e29b-41d4-a716-446655440000`、`odc_a1b2c3d4e5f6`、`plan_010203040506` 与普通代码 `ordinary_code`。"
          entityRefs
        />,
      ),
    );
    const todoWrap = host.querySelector<HTMLElement>('[data-entity-ref="todo"]')!;
    const link = host.querySelector<HTMLAnchorElement>('[data-entity-ref="todo"] a')!;
    expect(link.getAttribute("href")).toBe("/todos?id=todo_1312a951a1ad634d");

    // No entity reference renders a copy icon button (idle or hovered); resolved entities show titles while unresolved fall back to raw IDs.
    expect(host.querySelectorAll("[data-entity-ref]")).toHaveLength(4);
    expect(host.querySelector("[data-entity-ref-copy]")).toBeNull();
    expect(host.querySelector(".entity-ref-copy")).toBeNull();
    expect(host.querySelector("[data-entity-ref] button")).toBeNull();
    expect(host.querySelector("p")?.textContent).toBe(
      "查看 Initial closed title、Primary worker、odc_a1b2c3d4e5f6、plan_010203040506 与普通代码 ordinary_code。",
    );

    // Hovering an entity reference shows the portaled tooltip with full ID, zero copy buttons and zero inline buttons.
    act(() => {
      todoWrap.dispatchEvent(new MouseEvent("mouseover", { bubbles: true }));
    });
    expect(host.querySelector("[data-entity-ref] button")).toBeNull();
    expect(document.querySelector("[data-entity-ref-tooltip]")).not.toBeNull();
    expect(document.querySelector("[data-entity-tooltip-id]")?.textContent).toBe("todo_1312a951a1ad634d");
    expect(document.querySelector("[data-entity-ref-copy], .entity-ref-copy")).toBeNull();
    expect(openTaskMock).not.toHaveBeenCalled();

    // Ordinary non-entity inline code keeps its click-to-copy behavior intact.
    const plainCode = host.querySelector<HTMLElement>("code[data-copy-code]")!;
    expect(plainCode.textContent).toBe("ordinary_code");
    act(() => {
      plainCode.click();
    });
    expect(copyTextMock).toHaveBeenCalledWith("ordinary_code");
    expect(openTaskMock).not.toHaveBeenCalled();

    // Selecting text suppresses navigation on click (preserves native browser copy).
    const selSpy = vi.spyOn(window, "getSelection").mockReturnValue({ toString: () => "todo_1312" } as Selection);
    act(() => {
      link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
    });
    expect(openTaskMock).not.toHaveBeenCalled();
    selSpy.mockRestore();

    // Ctrl/⌘ click leaves browser native new-tab behavior intact (no preventDefault, no window).
    const modEvent = new MouseEvent("click", { bubbles: true, cancelable: true, metaKey: true });
    act(() => {
      link.dispatchEvent(modEvent);
    });
    expect(modEvent.defaultPrevented).toBe(false);
    expect(openTaskMock).not.toHaveBeenCalled();

    // Plain click opens the task's window directly (even for closed/done Todo).
    act(() => {
      link.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true }));
    });
    await flush();
    expect(openTaskMock).toHaveBeenCalledWith("todo_1312a951a1ad634d");
    expect(apiMock).not.toHaveBeenCalled();
  });

  it("renders bare 8-hex unlinked when no real session matches, and upgrades live when session arrives", () => {
    act(() => root.render(<Markdown text="Agent `f00dbabe` 正在运行" entityRefs />));
    expect(host.querySelector("[data-entity-ref]")).toBeNull();
    expect(host.querySelector("code[data-copy-code]")?.textContent).toBe("f00dbabe");

    act(() => {
      emitStore({
        sessions: {
          "box-a": [
            ...(storeState.sessions as Record<string, Session[]>)["box-a"]!,
            makeSession({ machine_id: "box-a", session_id: "f00dbabe-1111-2222-3333-444444444444", title: "Arrived later" }),
          ],
        },
      });
    });
    expect(host.querySelector('[data-entity-ref="agent"]')).not.toBeNull();
  });

  it("lazily invokes P1 on click for archived and ambiguous/incomplete agents without auto-restoring archives", async () => {
    act(() => root.render(<Markdown text="查看 `agy-99887766` 和 `codex-55667788`。" entityRefs />));
    expect(apiMock).not.toHaveBeenCalled();

    // 1) Archived session unique hit: keeps archived without calling /unarchive.
    apiMock.mockResolvedValueOnce({
      results: [
        {
          kind: "agent",
          raw: "agy-99887766",
          status: "unique",
          complete: true,
          match: {
            kind: "agent",
            id: "agy-99887766-1111-2222-3333-444444444444",
            machine_id: "box-a",
            machine_name: "Workbox",
            title: "Archived worker",
            status: "offline",
            archived: true,
            offline: true,
          },
        },
      ],
    });
    const links = host.querySelectorAll<HTMLAnchorElement>('[data-entity-ref="agent"] a');
    act(() => {
      links[0]!.click();
    });
    await flush();
    expect(apiMock).toHaveBeenCalledWith(
      "/assistant/references/resolve",
      expect.objectContaining({
        method: "POST",
        json: { items: [{ kind: "agent", raw: "agy-99887766" }] },
      }),
    );
    expect(apiMock.mock.calls.some(([p]) => String(p).includes("unarchive"))).toBe(false);
    expect(getKnownArchivedSessions().some((s) => s.session_id === "agy-99887766-1111-2222-3333-444444444444" && s.archived)).toBe(true);
    expect(navigateMock).toHaveBeenCalledWith({
      name: "session",
      mid: "box-a",
      sid: "agy-99887766-1111-2222-3333-444444444444",
    });

    // 2) Incomplete-coverage single candidate returns ambiguous -> pops candidate picker with warning banner.
    apiMock.mockResolvedValueOnce({
      results: [
        {
          kind: "agent",
          raw: "codex-55667788",
          status: "ambiguous",
          complete: false,
          candidates: [
            {
              kind: "agent",
              id: "codex-55667788-aaaa-bbbb-cccc-ddddeeeeffff",
              machine_id: "box-a",
              machine_name: "Workbox",
              title: "Partial hit worker",
              status: "idle",
            },
          ],
        },
      ],
    });
    act(() => {
      links[1]!.click();
    });
    await flush();
    expect(document.querySelector("[data-entity-ref-picker]")).not.toBeNull();
    expect(document.querySelector("[data-entity-ref-incomplete]")).not.toBeNull();

    const pickBtn = document.querySelector<HTMLButtonElement>('[data-entity-candidate="codex-55667788-aaaa-bbbb-cccc-ddddeeeeffff"]')!;
    act(() => {
      pickBtn.click();
    });
    await flush();
    expect(navigateMock).toHaveBeenLastCalledWith({
      name: "session",
      mid: "box-a",
      sid: "codex-55667788-aaaa-bbbb-cccc-ddddeeeeffff",
    });
  });

  it("locates active decision in tray or fetches historical GET /decisions/{id}, and locates or opens plan tasks", async () => {
    act(() => root.render(<Markdown text="决策 `odc_a1b2c3d4e5f6` 和计划 `plan_010203040506`。" entityRefs />));

    // Active tray handles decision event first without network call.
    const onFocus = (e: Event) => {
      const detail = (e as CustomEvent<FocusDecisionDetail>).detail;
      if (detail.id === "odc_a1b2c3d4e5f6") detail.handled = true;
    };
    window.addEventListener(FOCUS_DECISION_EVENT, onFocus);
    const decLink = host.querySelector<HTMLAnchorElement>('[data-entity-ref="decision"] a')!;
    act(() => {
      decLink.click();
    });
    await flush();
    expect(apiMock).not.toHaveBeenCalled();
    window.removeEventListener(FOCUS_DECISION_EVENT, onFocus);

    // Historical decision not in tray -> lazily fetches GET /decisions/{id} and opens read-only card dialog.
    apiMock.mockResolvedValueOnce({
      id: "odc_a1b2c3d4e5f6",
      source: "ci.radar",
      dedupe_key: "k1",
      state_hash: "h1",
      state: "completed",
      todo_id: "todo_1312a951a1ad634d",
      action_id: "ok",
      card: { title: "Historical approval card", actions: [{ id: "ok", label: "Approve", on_pick: "relay_main" }] },
      created_at: "2026-12-15T08:00:00Z",
      updated_at: "2026-12-15T09:00:00Z",
    });
    act(() => {
      decLink.click();
    });
    await flush();
    expect(apiMock).toHaveBeenCalledWith("/decisions/odc_a1b2c3d4e5f6", expect.anything());
    expect(document.querySelector('[data-entity-ref-decision="odc_a1b2c3d4e5f6"]')).not.toBeNull();

    // Plan not mounted in DOM -> lazily calls P1 and lists associated todos; clicking opens Todo detail.
    apiMock.mockResolvedValueOnce({
      results: [
        {
          kind: "plan",
          raw: "plan_010203040506",
          status: "unique",
          complete: true,
          match: {
            kind: "plan",
            id: "plan_010203040506",
            title: "Ship feature",
            status: "started",
            todo_ids: ["todo_1312a951a1ad634d"],
          },
        },
      ],
    });
    const planLink = host.querySelector<HTMLAnchorElement>('[data-entity-ref="plan"] a')!;
    act(() => {
      planLink.click();
    });
    await flush();
    const planTodoBtn = document.querySelector<HTMLButtonElement>('[data-entity-plan-todo="todo_1312a951a1ad634d"]')!;
    expect(planTodoBtn).not.toBeNull();
    act(() => {
      planTodoBtn.click();
    });
    await flush();
    expect(openTaskMock).toHaveBeenCalledWith("todo_1312a951a1ad634d");
  });
});

// @vitest-environment jsdom
// Who is on a task, as one tree: whoever checks it, by what that came to; under it the Agent that does the work, by what it runs on, and
// under each the ones it brought in, by their names. Every fact is said once. The store is real, the hub faked, the data made up.
import { readFileSync } from "node:fs";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { initI18n, t } from "../../i18n";
import { getCockpit, setWhole } from "../../lib/cockpit";
import { clock } from "../../lib/format";
import { stateName } from "../../lib/state-labels";
import { applyMachine, getState, putTodo, reset, upsertSession } from "../../lib/store";
import type { TodoSupervisionLog, TodoVerdict } from "../../lib/todo-view-wire";
import type { Todo, TodoAgent } from "../../lib/todos";
import type { Session } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "./mission-context";
import { TaskPage } from "./TaskBrief";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = (minutes: number) => new Date(Date.now() - minutes * 60_000).toISOString();
const agent = (id: string, patch: Partial<TodoAgent> = {}) => ({ machine_id: "box", session_id: id, linked_at: at(100), title: "", ...patch }) as TodoAgent;
const helper = (id: string, minutes: number, patch: Partial<TodoAgent> = {}) => agent(id, { source: "spawned", via: "box/work", linked_at: at(minutes), ...patch });
const session = (id: string, patch: Partial<Session> = {}) => ({ machine_id: "box", session_id: id, title: id, cwd: "/w", state: "working", status: "working", model: "claude-opus-5-6", updated_at: at(1), ...patch }) as Session;
const main = { kind: "persona" as const, conversation: { conversation_id: "main", is_main: true } };
const lead = { kind: "run" as const, run: { machine_id: "box", session_id: "lead" } };
const said = (kind: string, minutes: number, patch: Partial<TodoVerdict> = {}) => ({ at: at(minutes), kind, by: main, ...patch }) as TodoVerdict;
const task = (patch: Partial<Todo> = {}): Todo => ({ id: "t", title: "Export the bills", origin: "main", created_at: at(200), updated_at: at(1), view: todoView("agent_running"), agents: [agent("work")],
  supervision: { supervisor: "main", done_when: ["It ships"] }, supervision_log: { log: [] }, ...patch }) as Todo;

let host: HTMLDivElement, root: Root;
const settle = async () => { for (let i = 0; i < 3; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
async function open(todo: Todo, sessions: Session[] = [], others: Todo[] = [], away: string[] = []) {
  if (away.length) todo = { ...todo, agents: todo.agents!.map((a) => ({ ...a, machine_id: away[0] })) };
  Object.assign(getState(), { assistant: { machine_id: "box", main: "main", conversations: [] }, todos: [todo, ...others], todosLoaded: true, todosSupported: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "box", name: "Build box", online: true }, { id: "mac", name: "MacBook", online: true }, { id: "off", name: "Far box", online: false }], sessions: Object.fromEntries(["box", "mac", "off"].map((mid) => [mid, sessions.filter((s) => s.machine_id === mid)])), interactions: [] });
  await act(async () => root.render(<MissionProvider><TaskPage key={todo.id} id={todo.id} title="" /></MissionProvider>));
  await settle();
}
const q = <T extends HTMLElement = HTMLElement>(sel: string) => host.querySelector<T>(sel);
const text = (el: Element | null | undefined, part: string) => el?.querySelector(`[data-${part}]`)?.textContent ?? "";
const rows = (list = "task-people") => [...host.querySelectorAll<HTMLElement>(`[data-${list}] [data-agent-row]`)];
const facts = (el: Element) => [...el.querySelectorAll("[data-agent-runs] > span")].map((line) => line.textContent).join(" · ");
const tree = () => rows().map((el) => [el.style.getPropertyValue("--depth"), el.querySelector<HTMLElement>("[data-mark]")?.dataset.mark, facts(el) || text(el, "agent-name"), text(el, "agent-step")]);
const line = () => q<HTMLButtonElement>("[data-supervisor]")!;
const first = () => [text(line(), "flip-title"), text(line(), "verdict-meta")];
const expandLog = () => click(q('[data-testid="todo-supervision-log"] [data-detail-fold]'));
const click = async (el: Element | null | undefined) => { await act(async () => (el as HTMLElement).click()); await settle(); };
/** The dots of a fold: whose they are by their key's start, else the only ones there are. */
const fold = (key = "x:") => q<HTMLButtonElement>(`[data-fold-dots^="${key}"]`)!;
const drawn = (el: HTMLElement) => [...el.querySelectorAll<HTMLElement>("[data-state]")].map((dot) => dot.dataset.state);

beforeEach(() => {
  // only the calendar is fixed, at midday: a time a few minutes ahead reads without a date
  vi.useFakeTimers({ toFake: ["Date"], now: new Date(2026, 10, 28, 12) });
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/repositories") ? { schema_version: 1, manager: "assistant", todo_id: "t", revision: 1, repositories: [] } : {})));
  history.replaceState(null, "", "/");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  for (const name of getCockpit().whole) setWhole(name, false);
  host.remove();
  reset();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("the tree", () => {
  it("says of the one that does the work what it runs on, never its role, that it works, or its live activity, and gives it its distinct name", async () => {
    const tip = () => rows()[0].title.split("\n");
    await open(task(), [session("work", { title: "Export the bills", cwd: "/home/u/.herdr/worktrees/persona/task-todo-0123456789abcdef", repo_root: "/home/u/code/persona", branch: "task/todo_0123456789abcdef", effort: "max", activity: "Run the export tests" })]);
    expect(tree()).toEqual([["1", "live", `Build box · persona · Opus 5.6 · ${t("lib-session-actions.effort_max")}`, ""]]);
    expect(tip()).toEqual(["Export the bills", "~/code/persona", "~/.herdr/worktrees/persona/task-todo-0123456789abcdef"]);
    expect(rows()[0].querySelector("[data-agent-mark]")!.getAttribute("data-agent-mark")).toBe("claude");
    // what is not known is left out with its dot, and a distinct name also appears on the row
    await open(task({ agents: [agent("plain")] }), [session("plain", { title: "Exporter", model: undefined, cwd: "/code/app", branch: "zones" })]);
    expect(text(rows()[0], "agent-name")).toBe("Exporter");
    expect([tree(), tip()]).toEqual([[["1", "live", "Build box · app", ""]], ["Exporter", "/code/app", "zones"]]);
    // one whose row is gone has what the task kept of it
    await open(task({ done_at: at(1), view: todoView("completed"), agents: [agent("work", { title: "Exporter", agent: "codex", cwd: "/code/app", released_at: at(1) })] }));
    expect([tree(), rows()[0].querySelector("[data-agent-mark]")!.getAttribute("data-agent-mark")]).toEqual([[["1", "done", "Build box · app", ""]], "codex"]);
  });

  it("keeps what the Agent runs on steady without showing live activity or background work as its turn moves", async () => {
    const goes = async (patch: Partial<Session>) => { await act(async () => { upsertSession(session("work", { updated_at: new Date(Date.now() + ++later).toISOString(), ...patch })); }); await settle(); return tree()[0].slice(1); };
    let later = 0;
    await open(task(), [session("work")]);
    expect(tree()[0][3]).toBe("");
    expect(await goes({ activity: "go test" })).toEqual(["live", "Build box · w · Opus 5.6", ""]);
    expect(await goes({ activity: undefined, state: "idle", status: "idle", background_working: true, background_tasks_count: 1 })).toEqual(["live", "Build box · w · Opus 5.6", ""]);
    expect(await goes({ state: "working", status: "working", activity: "git push" })).toEqual(["live", "Build box · w · Opus 5.6", ""]);
    // a stop is not believed at once: while its task is under way, so is whoever has it alone
    expect(await goes({ state: "idle", status: "idle", background_working: false, background_tasks_count: 0 })).toEqual(["live", "Build box · w · Opus 5.6", ""]);
    // its task waits: so does it, and the line of the wait stands on the task
    await act(async () => { putTodo({ ...task(), updated_at: new Date(Date.now() + ++later).toISOString(), view: todoView("check_ahead", { wait: { kind: "check", who: "main", until: at(-20) } }) }); });
    await settle();
    expect(tree()[0].slice(1)).toEqual(["waits", "Build box · w · Opus 5.6", ""]);
  });

  it("has each under whoever brought it in, those at work first and the rest behind dots, with static folder · model · effort", async () => {
    await open(task({ agents: [helper("tests", 30), agent("work"), helper("pictures", 50, { machine_id: "mac" }), helper("deep", 20, { via: "box/tests" })] }), [
      session("work", { title: "Export the bills" }), session("tests", { title: "协作 2 · Tests of the server", activity: "go test" }),
      session("pictures", { machine_id: "mac", title: "协作 1 · Every picture", state: "idle", status: "idle", model: "glm-4.6", cwd: "/w" }), session("deep", { title: "协作 3", cwd: "/v" })]);
    // Running helpers (`tests`, `deep`) stay in sight; the waiting one (`pictures`) is a dot on its owner's line. All show
    // static metadata only (never `go test`)
    const running = [
      ["1", "live", "Build box · w · Opus 5.6", ""],
      ["2", "live", "Tests of the server", "w · Opus 5.6"],
      ["3", "live", t("cockpit.role_collaborator_n", { number: 3 }), "v · Opus 5.6"],
    ];
    expect([tree(), drawn(fold())]).toEqual([running, ["agent"]]);
    await click(fold());
    expect(tree()).toEqual([...running, ["2", "agent", "Every picture", expect.stringMatching(/^MacBook · w · GLM.4\.6$/i)]]);
    expect(rows()[1].title.split("\n")).toEqual(["Tests of the server", "Build box · w · Opus 5.6", "/w"]);
  });

  it("tells several that do the work apart by their names, each with its part and all it runs on", async () => {
    await open(task({ agents: [agent("a", { assignment: { title: "Server side" } }), agent("b", { assignment: { title: "Web side", state: "done" } })] }), [session("a", { title: "Server side" }), session("b", { title: "Pages" })]);
    expect(rows().map((row) => text(row, "agent-name"))).toEqual(["Server side", "Pages"]);
    expect(tree()).toEqual([["1", "live", "Build box · w · Opus 5.6", ""], ["1", "done", "Build box · w · Opus 5.6", `Web side · ${t("cockpit.turn_handed_in")}`]]);
  });

  it("folds those that are through with it, the last first, each with its time alone, and brings a helper in under nobody that left", async () => {
    await open(task({ agents: [agent("work"), helper("old", 90, { title: "First walk", released_at: at(40) }), helper("bare", 80, { released_at: at(20) }), helper("orphan", 60, { via: "box/old", title: "Still here" })] }),
      [session("work"), session("orphan", { title: "协作 3 · Still here", state: "idle", status: "idle" })]);
    expect(tree()).toEqual([["1", "live", "Build box · w · Opus 5.6", ""]]);
    const words = `${t("cockpit.fold_more", { count: 3 })} · ${t("cockpit.finished")} 2 · ${t("cockpit.turn_finished")} 1`;
    expect([drawn(fold()), fold().getAttribute("aria-expanded"), fold().getAttribute("aria-label"), fold().title]).toEqual([["done", "done", "agent"], "false", words, words]);
    await click(fold());
    expect(tree()[1]).toEqual(["2", "agent", "Still here", "w · Opus 5.6"]);
    expect(rows().filter((el) => el.querySelector("time")).map((el) => [text(el, "agent-name"), el.querySelector("time")!.textContent])).toEqual([[t("cockpit.role_collaborator_n", { number: 2 }), clock(at(20))], ["First walk", clock(at(40))]]);
  });

  it("ends each trunk at its own last child and keeps the distinct supervising task in Details", async () => {
    const last = () => [...host.querySelectorAll<HTMLElement>("[data-task-team] .ut-u[data-up][data-last]")].map((el) => el.dataset.flip);
    const ended = () => click(fold("x:root:"));
    await open(task({ agents: [agent("a"), agent("b"), helper("h", 10, { via: "box/a" })] }), [session("a"), session("b"), session("h")]);
    expect(last()).toEqual(["collab:t:box/h", "worker:box/b"]);
    await open(task({ agents: [agent("work"), agent("old", { released_at: at(5) })] }), [session("work")]);
    await ended();
    expect(last()).toEqual(["worker:box/old"]);
    await ended();
    const boss = task({ id: "boss", agents: [agent("boss", { source: "leader" })] });
    await open(task({ agents: [agent("a"), agent("b"), helper("h", 10, { via: "box/a" }), agent("old", { released_at: at(5) })], supervision: { supervisor: "box/boss", done_when: ["x"] } }),
      [session("a"), session("b"), session("h")], [boss]);
    expect(last()).toEqual(["collab:t:box/h", "worker:box/b"]);
    await ended();
    expect([last(), rows("task-ended").length]).toEqual([["collab:t:box/h", "worker:box/old"], 1]);
    await click(q("[data-testid=todo-record] button"));
    expect(q("[data-open-todo=boss]")!.textContent).toContain(boss.title);
  });

  it("says when it handed in, that it is out of reach, and why one did not start", async () => {
    const [handed, reach] = [t("cockpit.turn_handed_in"), stateName("offline")];
    await open(task({ supervision: { supervisor: "main", state: "pending_review", pending_since: at(7) } }), [session("work", { state: "idle", status: "idle" })]);
    expect(tree()[0].slice(1)).toEqual(["done", "Build box · w · Opus 5.6", `${handed} · ${clock(at(7))}`]);
    await open(task({ agents: [agent("work"), helper("no", 10, { start_error: "No such launcher" })] }), [session("work", { state: "offline", status: "offline" })]);
    expect(tree()).toEqual([["1", "away", "Build box · w · Opus 5.6", reach], ["2", "failed", t("cockpit.role_collaborator_n", { number: 1 }), "No such launcher"]]);
    // its computer is, whatever it did last
    await open(task(), [session("work", { machine_id: "off", activity: "go test" })], [], ["off"]);
    expect(tree()[0].slice(1)).toEqual(["away", "Far box · w · Opus 5.6", t("sidebar.offline")]);
  });

  it("shows one that writes at work, whoever's move it is", async () => {
    await open(task({ supervision: { supervisor: "main", state: "parked", parked: { reason: "Approval", until: at(-60), waiting_on: "external_event" } } as Todo["supervision"], view: todoView("parked") }), [session("work", { activity: "Reading" })]);
    expect([tree()[0].slice(1), host.querySelectorAll("[data-spinner]").length]).toEqual([["live", "Build box · w · Opus 5.6", ""], 1]);
  });

  it("keeps the root when no supervisor is named and shows who checks a goal's parts", async () => {
    await open(task({ supervision: undefined, supervision_log: undefined }), [session("work")]);
    expect([line().dataset.supervisor, tree()[0][0]]).toEqual(["", "1"]);
    const part = task({ id: "part", title: "Its part", part_of: "t", supervision_log: undefined });
    await open(task({ agents: [] }), [session("work")], [{ ...part, supervision: undefined } as Todo]);
    expect(first()).toEqual(["Persona", t("cockpit.role_supervisor")]);
    await open(task({ agents: [] }), [session("work")], [part]);
    expect(first()).toEqual(["Persona", t("todos.verdict_parts", { count: 1 })]);
    await open(task({ agents: [], supervision_log: { verdict: said("rework", 9, { round: 1, says: "It is too big" }), log: [] } }), [session("work")], [part]);
    expect(first()).toEqual(["Persona", t("todos.verdict_parts", { count: 1 })]);
  });
});

it("turns the heading and the worker while they do the work, then shows who checks it", async () => {
  const turning = () => [...host.querySelectorAll("[data-spinner]")].map((el) => {
    const row = el.closest<HTMLElement>("[data-task-heading], [data-supervisor], [data-agent-row]")!;
    return row.dataset.supervisor ?? row.dataset.agentRow ?? "heading";
  });
  const looked = (state: "" | "pending_review") => ({ supervisor: "main", state, run_started_at: at(1) }) as Todo["supervision"];
  await open(task({ supervision: looked("") }), [session("work")]);
  expect([turning(), first()]).toEqual([["heading", "box/work"], ["Persona", t("todos.verdict_now")]]);
  await open(task({ supervision: looked("pending_review") }), [session("work")]);
  expect(turning()).toEqual(["main"]);
});

describe("its first line", () => {
  it.each([
    ["steer", "First the header"], ["rework", "No picture at 390"], ["closed", "Another task did it"],
  ])("keeps %s wording in the log, out of the supervisor name", async (kind, says) => {
    const verdict = said(kind, 5, { says });
    await open(task({ supervision_log: { verdict, log: [verdict] } }), [session("work")]);
    expect(first()[0]).toBe("Persona");
    expect(host.textContent).not.toContain(says);
    await expandLog();
    expect(q("[data-supervision-log]")!.textContent).toContain(says);
  });

  it("reports the active check, handoff and future time without a verdict", async () => {
    const next = at(-30);
    await open(task({ supervision: { supervisor: "main", next_check_at: next } }));
    expect(first()).toEqual(["Persona", [t("cockpit.role_supervisor"), t("todos.next_check", { time: clock(next) })].join(" · ")]);
    await open(task({ supervision: { supervisor: "main", state: "pending_review", next_check_at: at(10) } }));
    expect(first()[1]).toBe(t("todos.verdict_handed_in"));
    await open(task({ supervision: { supervisor: "main", state: "ready_for_main_closeout" } }));
    expect(first()[1]).toBe(t("todos.verdict_closeout"));
  });

  it("says what a wait is for, once, with the way there", async () => {
    const gate = { label: "Approval", summary: "Approve the index", actor: "Platform", link: "https://example.com/change/12", until: at(-90) };
    await open(task({ view: todoView("parked", { gate, since: at(30) }), supervision: { supervisor: "main", state: "parked", parked: { ...gate, reason: gate.summary, waiting_on: "external_event", count: 1 } } as unknown as Todo["supervision"],
      supervision_log: { verdict: said("waiting", 30, { says: gate.summary, on: gate.actor, link: gate.link, until: gate.until }), log: [] } }));
    expect(q("[data-task-evidence]")!.textContent).toContain(gate.actor);
    expect(q<HTMLAnchorElement>("[data-task-evidence] a")!.href).toBe(gate.link);
    expect(host.textContent!.split(gate.summary)).toHaveLength(2);
  });

  it.each([
    ["todo_main_acceptance", "Persona", "Checked by Persona", null],
    ["todo_scheduled_acceptance", "Nightly report audit", "Checked by Nightly report audit", "/s/example-host/scheduled-audit"],
  ])("replays the %s response into the verdict and criterion links", async (name, supervised, checked, destination) => {
    await initI18n("en");
    try {
      const samples = JSON.parse(readFileSync("../spec/fixtures/wire/todos.json", "utf8")) as
        { name: string; input: { todo: Todo; supervision: TodoSupervisionLog } }[];
      const input = samples.find((sample) => sample.name === name)!.input;
      vi.mocked(fetch).mockImplementation(async (url) =>
        Response.json(String(url).endsWith(`/todos/${input.todo.id}`) ? input : {}));
      await open({ ...input.todo, light: true });
      expect(first()).toEqual([supervised, "Accepted"]);
      await click(q("[data-testid=todo-section-criteria] button[aria-expanded]"));
      const recorder = q("[data-testid=review-recorder]")!;
      expect(recorder.textContent).toBe(checked);
      expect([line().getAttribute("href"), recorder.getAttribute("href")]).toEqual([destination, destination]);
      if (destination) {
        expect(host.textContent).not.toMatch(/Persona supervises|Checked by Persona/);
        for (const link of [line(), recorder]) {
          history.replaceState(null, "", "/");
          await click(link);
          expect(location.pathname).toBe(destination);
        }
      }
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("shows the assigned conversation before a verdict is entered", async () => {
    const conversation = { conversation_id: "schedule", is_main: false, machine_id: "box", title: "Nightly report audit" };
    await open(task({ view: todoView("agent_running", { supervising_conversation: conversation }),
      supervision: { supervisor: "schedule" }, supervision_log: { log: [] } }));
    expect([line().getAttribute("href"), first()[0]]).toEqual(["/s/box/schedule", conversation.title]);
  });

  it("links the historical reviewer while Main supervises a rehomed open task", async () => {
    const side = { conversation_id: "schedule", is_main: false, machine_id: "box", title: "Nightly report audit" };
    const verdict = said("rework", 5, { by: { kind: "persona", conversation: side } });
    await open(task({ supervision: { supervisor: "main", state: "rework" }, supervision_log: { verdict, log: [verdict] } }));
    expect(first()[0]).toBe("Persona");
    expect(line().getAttribute("href")).toBeNull();
    await expandLog();
    const review = q<HTMLAnchorElement>('a[href="/s/box/schedule"]')!;
    expect(review.textContent).toBe(t("todos.verdict_from_conversation", { title: side.title }));
    await click(review);
    expect(location.pathname).toBe("/s/box/schedule");
  });

  it("keeps the current assignment when an earlier reviewer is gone", async () => {
    const verdict = said("verified", 3, { final: true, by: { kind: "persona" } });
    const closed = { done_at: at(1), view: todoView("completed"), supervision: { supervisor: "main", state: "accepted" as const } };
    await open(task({ ...closed, supervision_log: { verdict, log: [verdict] } }));
    expect(first()[0]).toBe("Persona");
    const deleted = { ...verdict, by: { kind: "persona", conversation: { conversation_id: "gone", is_main: false } } };
    await open(task({ ...closed, supervision_log: { verdict: deleted, log: [deleted] } }));
    expect([line().dataset.supervisor, first()[0]]).toEqual(["main", "Persona"]);
    await expandLog();
    expect(q('a[href*="gone"]')).toBeNull();
    history.replaceState(null, "", "/s/box/other");
    await click(line());
    expect(location.pathname).toBe("/");
  });

  it.each([main.conversation, { conversation_id: "schedule", is_main: false, machine_id: "box", title: "Nightly report audit" }])(
    "keeps the supervisor Agent link when $conversation_id has the final acceptance", async (conversation) => {
      const verdict = said("verified", 2, { by: lead });
      await open(task({ view: todoView("finished_unseen", { supervising_conversation: conversation }),
        agents: [agent("work"), agent("lead", { source: "leader" })],
        supervision: { supervisor: "box/lead", state: "ready_for_main_closeout" }, supervision_log: { verdict, log: [verdict] } }));
      expect(line().dataset.supervisor).toBe("box/lead");
      expect(first()[1]).toBe(t(conversation.is_main ? "todos.verdict_closeout" : "todos.verdict_closeout_ready"));
      if (!conversation.is_main) {
        const closeout = q<HTMLAnchorElement>('a[href="/s/box/schedule"]')!;
        expect(closeout.textContent).toBe(t("todos.verdict_closeout_conversation", { title: "Nightly report audit" }));
        await click(closeout);
        expect(location.pathname).toBe("/s/box/schedule");
      }
      await click(line());
      expect(location.pathname).toBe("/s/box/lead");
    },
  );

  it.each(["en", "zh-Hans"] as const)("links the inherited reviewer of accepted work in %s, even without the parent row", async (lang) => {
    await initI18n(lang);
    const { cases } = JSON.parse(readFileSync("../spec/fixtures/supervision-log/cases.json", "utf8")) as
      { cases: { name: string; expected: { supervision: TodoSupervisionLog } }[] };
    const log = cases.find((c) => c.name === "accepted_by_parent_supervisor")!.expected.supervision;
    const parent = task({ id: "goal", title: "Billing", agents: [agent("lead", { source: "leader" })] });
    const child = task({ part_of: parent.id, agents: [agent("work", { source: "worker", via: parent.id, released_at: at(1) })],
      done_at: at(1), view: todoView("completed"), supervision_log: log, supervision: { supervisor: "box/lead", state: "accepted" } });
    try {
      for (const others of [[parent], []]) {
        await open(child, [], others);
        if (others.length) {
          expect(line()).toBeNull();
          expect(q("[data-task-check]")!.textContent).toBe(t("todos.verdict_accepted"));
          await expandLog();
        } else {
          expect(first()[1]).toBe(t("todos.verdict_accepted"));
        }
        expect(line().dataset.supervisor).toBe("box/lead");
        expect(q('[data-open-todo="goal"]')).toBeNull();
      }
    } finally {
      await act(async () => { await initI18n("zh-Hans"); });
    }
  });

  it("keeps the supervisor link when Main or a Hub check accepts the work", async () => {
    const supervised = { done_at: at(1), view: todoView("completed"), supervision: { supervisor: "box/lead", state: "accepted" as const } };
    for (const agents of [[agent("lead", { source: "leader", released_at: at(1) })], [agent("work", { source: "worker", via: "goal" })]]) {
      await open(task({ ...supervised, agents, supervision_log: { verdict: said("verified", 1, { by: main, final: true }), log: [] } }));
      expect([line().dataset.supervisor, first()[1]]).toEqual(["box/lead", t("todos.verdict_accepted")]);
      await open(task({ ...supervised, agents, supervision_log: { verdict: said("verified", 1, { by: { kind: "hub" }, final: true }), log: [] } }));
      expect([line().dataset.supervisor, first()[1]]).toEqual(["box/lead", t("todos.verdict_by_hub")]);
    }
  });

  it("keeps the assigned agent above the work when Main reviewed it", async () => {
    const verdict = said("rework", 30, { round: 1 });
    await open(task({ agents: [agent("work"), agent("lead", { source: "leader" })],
      supervision: { supervisor: "box/lead", state: "rework", round: 1 }, supervision_log: { verdict, log: [verdict] } }),
      [session("work"), session("lead", { title: "Review bills" })]);
    expect([line().dataset.supervisor, first()[0]]).toEqual(["box/lead", "Review bills"]);
    await expandLog();
    expect(q("[data-supervision-log]")!.textContent).toContain(t("todos.verdict_from_conversation", { title: "Persona" }));
  });
});

describe("one supervisor root per assignment", () => {
  const goal = task({ id: "goal", title: "Release", agents: [] });
  const worker = task({ part_of: goal.id, agents: [agent("work")], supervision_log: { log: [] } });
  const staff = [session("work", { title: "Polish the page", cwd: "/code/site", effort: "xhigh" }), session("lead", { title: "Release review" })];
  const supervisor = agent("lead", { source: "leader", title: "Release review" });
  const delegated = { ...goal, agents: [supervisor] };
  const byAgent = { ...worker, supervision: { supervisor: "box/lead" } };

  it.each(["en", "zh-Hans"] as const)("keeps the parent tree, then opens a shared Main task at the worker in %s", async (language) => {
    await initI18n(language);
    try {
      const next = at(-15);
      const child = { ...worker, supervision: { supervisor: "main", next_check_at: next } };
      await open(goal, staff, [child]);
      expect(line().dataset.supervisor).toBe("main");
      expect(q('[data-flip="t"]')?.dataset.up).toBe("root");
      expect(q(".ut-root-stem")).not.toBeNull();
      await open(child, staff, [goal]);
      expect(q(".ut-root-wrap, .ut-root-stem, [data-up=root]")).toBeNull();
      expect(text(rows()[0], "agent-name")).toBe("Polish the page");
      expect([...rows()[0].querySelectorAll("[data-agent-runs] > span")].map((s) => s.textContent))
        .toEqual(["Build box · site", `Opus 5.6 · ${t("chat-modelpill.effort_xhigh_short")}`]);
      const summary = q("[data-testid=todo-supervision-log] button")!;
      expect(summary.textContent).toContain(language === "en" ? "Next check" : "下次检查");
      expect(summary.textContent).toContain(clock(next));
      await click(summary);
      expect(line().textContent).toBe(t("todos.supervisor_chat", { name: "Persona" }));
      history.replaceState(null, "", "/s/box/work");
      await click(line());
      expect(location.pathname).toBe("/");
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("keeps a dedicated session reachable below the checklist, with helpers on the worker and its own live check", async () => {
    const child = { ...byAgent, agents: [agent("work", { source: "worker", via: goal.id }), helper("test", 1)],
      supervision: { ...byAgent.supervision, run_started_at: at(1) } };
    await open(child, [...staff, session("test")], [delegated]);
    expect(q(".ut-root-wrap")).toBeNull();
    expect(q("[data-task-check]")!.textContent).toBe(t("todos.checking_by", { name: "Release review" }));
    expect(q('[data-flip="collab:t:box/test"]')?.dataset).toMatchObject({ up: "worker:box/work", d: "1" });
    expect(q('[data-flip="worker:box/work"] .ut-child-stem')).not.toBeNull();
    await expandLog();
    await click(line());
    expect(location.pathname).toBe("/s/box/lead");
  });

  it("branches peers from the task, their helpers from each worker, and folds earlier workers at the task heading", async () => {
    await open({ ...worker, agents: [agent("work"), agent("other"), helper("test", 2), helper("proof", 1, { via: "box/other" }), agent("old", { released_at: at(4) })] },
      [...staff, session("other"), session("test"), session("proof")], [goal]);
    expect([...host.querySelectorAll<HTMLElement>(".ut-worker")].map((n) => n.dataset.up)).toEqual(["task-heading", "task-heading"]);
    expect([...host.querySelectorAll<HTMLElement>('[data-flip^="collab:"]')].map((n) => n.dataset.up)).toEqual(["worker:box/work", "worker:box/other"]);
    const button = q("[data-task-heading] [data-fold-dots]")!;
    await click(button);
    expect(q("[data-task-ended] [data-last]")?.dataset.up).toBe("task-heading");
    await click(button);
    expect(q("[data-task-ended]")).toBeNull();
  });

  it("uses the direct parent and current session identity across handoffs in both directions", async () => {
    await open(worker, staff, [goal]);
    const handoff = async (todo: Todo, minutes: number) => {
      await act(async () => { putTodo({ ...todo, updated_at: at(-minutes) }); });
      await settle();
      return q(".ut-root-row")?.dataset.supervisor;
    };
    expect(q(".ut-root-row")).toBeNull();
    expect(await handoff(byAgent, 1)).toBe("box/lead");
    expect(await handoff(delegated, 2)).toBeUndefined();
    expect(await handoff(worker, 3)).toBe("main");
    expect(await handoff(goal, 4)).toBeUndefined();
  });

  it("keeps an independent root for a missing parent, same title on another computer, or a via link alone", async () => {
    await open(byAgent, staff);
    expect(line().dataset.supervisor).toBe("box/lead");
    await open(byAgent, staff, [{ ...delegated, agents: [{ ...supervisor, machine_id: "mac" }] }]);
    expect(line().dataset.supervisor).toBe("box/lead");
    await open({ ...byAgent, part_of: undefined, agents: [agent("work", { source: "worker", via: goal.id })] }, staff, [delegated]);
    expect(line().dataset.supervisor).toBe("box/lead");
    expect(q(".ut-worker")?.dataset.up).toBe("root");
  });
});

describe("the same assignment at either end of a parent link", () => {
  const grouping = task({ id: "plan", agents: [], supervision: undefined });
  const part = task({ part_of: grouping.id, agents: [agent("work", { source: "worker", via: grouping.id })] });
  const review = { supervisor: "box/lead" };
  const delegated = { ...grouping, agents: [agent("lead", { source: "leader" })] };
  const sessions = [session("work", { title: "Export" }), session("lead", { title: "Release review" })];

  it("resolves a grouping parent with no ledger identically on its own page and both worker pages", async () => {
    const sibling = { ...part, id: "sibling" };
    await open(grouping, sessions, [part, sibling]);
    expect(line().dataset.supervisor).toBe("main");
    for (const child of [part, sibling]) {
      await open(child, sessions, [grouping, child === sibling ? part : sibling]);
      expect(line()).toBeNull();
      await expandLog();
      expect(line().dataset.supervisor).toBe("main");
    }
  });

  it("keeps the supervising agent and a distinct accepting conversation through closeout", async () => {
    const accepting = { conversation_id: "side", machine_id: "box", is_main: false, title: "Final checks" };
    const child = { ...part, supervision: { ...review, state: "ready_for_main_closeout" as const },
      view: todoView("finished_unseen", { supervising_conversation: accepting }) };
    await open(child, sessions, [delegated]);
    expect(line()).toBeNull();
    await expandLog();
    expect(line().dataset.supervisor).toBe("box/lead");
    expect(q('a[href="/s/box/side"]')?.textContent).toContain("Final checks");
    await open(child, sessions, [task({ id: "plan", agents: [] })]);
    expect(line().dataset.supervisor).toBe("box/lead");
  });

  it("inherits a topic's supervisor from its goal and marks an explicitly different topic", async () => {
    const topic = { ...grouping, id: "topic", part_of: "plan" };
    const child = { ...part, part_of: topic.id, supervision: review };
    await open(child, sessions, [topic, delegated]);
    expect(line()).toBeNull();
    await expandLog();
    expect(line().dataset.supervisor).toBe("box/lead");
    await open(delegated, sessions, [{ ...topic, supervision: { supervisor: "main" } }, { ...part, part_of: topic.id }]);
    expect(q("[data-group-node] .ut-exception")?.textContent).toContain("Persona");
    expect(q('[data-flip="t"] .ut-exception')).toBeNull();
  });

  it("gives a pending check the live mark and retains a worker title matching its assignment", async () => {
    await open({ ...part, agents: [agent("work", { assignment: { title: "Export" } })],
      supervision: { ...review, state: "pending_review", run_started_at: at(1) } }, sessions, [delegated]);
    expect(q("[data-task-heading] [data-spinner]")).not.toBeNull();
    expect(text(rows()[0], "agent-name")).toBe("Export");
    await act(async () => applyMachine({ id: "box", name: "Build box", online: false }));
    await settle();
    expect(q("[data-task-heading] [data-mark]")?.dataset.mark).toBe("away");
    expect(q("[data-task-heading] [data-spinner]")).toBeNull();
  });

  it("keeps an untitled chat without an address informational", async () => {
    const view = todoView("agent_running", { supervising_conversation: { is_main: false, conversation_id: "other" } });
    await open({ ...part, view, supervision: { supervisor: "other" } }, sessions, [{ ...grouping, view }]);
    await expandLog();
    expect(q('[data-testid="todo-supervision-log"] [data-supervisor]')).toBeNull();
    expect(q('[data-testid="todo-supervision-log"]')!.textContent).toContain(t("cockpit.role_supervisor"));
  });

  it("shows the gate's schedule once and omits an expired next check", async () => {
    for (const until of [at(-15), at(10)]) {
      await open(task({ view: todoView("parked", { gate: { label: "Approval", until } }),
        supervision: { supervisor: "main", state: "parked", next_check_at: until } }));
      expect(first()[1]).not.toContain(clock(until));
      expect(q("[data-task-evidence]")!.textContent!.includes(clock(until))).toBe(Date.parse(until) > Date.now());
    }
  });
});

it("keeps helpers of a released peer separate and follows a released intermediary to its worker", async () => {
  const peers = [agent("work"), agent("other"), helper("bridge", 3, { released_at: at(2) }), helper("leaf", 1, { via: "box/bridge" })];
  const parentOfLeaf = () => q('[data-flip="collab:t:box/leaf"]')?.dataset.up;
  await open(task({ agents: peers }), [session("work"), session("other"), session("leaf")]);
  expect(parentOfLeaf()).toBe("worker:box/work");
  await open(task({ agents: [agent("work", { released_at: at(1) }), ...peers.slice(1)] }), [session("other"), session("leaf")]);
  expect(parentOfLeaf()).toBe("root");
});

it("keeps a scheduled check visible when an overdue contact takes the wait line", async () => {
  const until = at(-15);
  const contact = { channel: "Email", sender: "Riley", sent_at: at(26 * 60), request: "Confirm the date", status: "sent", url: "https://example.test/thread/7" };
  await open(task({ view: todoView("parked", { gate: { label: "Approval", until } }),
    supervision: { supervisor: "main", state: "parked", next_check_at: until, parked: {
      reason: "Waiting on a reply", until, waiting_on: "someone_else", count: 1,
      evidence: { kind: "person_reply", target: "Design", wake: "Date confirmed", contact },
    } } }));
  expect(q("[data-wait-due]")).not.toBeNull();
  expect(q("[data-wait-recheck]")).toBeNull();
  expect(first()[1]).toContain(clock(until));
});

it("keeps the full model and effort on worker and helper rows with a long model name", async () => {
  const model = "example-" + "longmodel".repeat(24);
  const staff = [session("work", { model, effort: "xhigh" }), session("helper", { model, effort: "xhigh" })];
  await open(task({ agents: [agent("work"), helper("helper", 2)] }), staff);
  const words = `${model} · ${t("chat-modelpill.effort_xhigh_short")}`;
  expect(rows()[0].querySelector("[data-agent-runs] > :last-child")!.textContent).toBe(words);
  expect(text(rows()[1], "agent-step")).toContain(words);
});

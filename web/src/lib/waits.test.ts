// What stopped work waits for, in one line (lib/waits.ts), and that no page draws one mark and says another: a task's mark, word
// and line come together from lib/mission.ts taskLook, over every case of the view and of the cockpit's day. The data is made up.
import { beforeAll, describe, expect, it } from "vitest";
import replay from "../../../spec/fixtures/waits/agy_schedule.json";
import views from "../../../spec/fixtures/todo-view/todo_view.json";
import { initI18n, t } from "../i18n";
import { cockpitFixture } from "../test-support/cockpit-fixture";
import { agentLook } from "./agent-look";
import { closedWord, rowAlone, taskLook, type MissionRow, type TaskLook } from "./mission";
import { stateName } from "./state-labels";
import type { TodoWait } from "./todo-view-wire";
import { makeSessionLookup, type Todo } from "./todos";
import type { Session } from "./types";
import { usageLimitClock } from "./usage-limit";
import { doing } from "./background-work";
import { moves, waitEnd, waitLine, waitOf } from "./waits";

const NOW = Date.parse("2026-12-25T12:00:00Z");
const at = (minutes: number) => new Date(NOW + minutes * 60_000).toISOString();
const clock = (iso: string) => usageLimitClock(iso, NOW);

beforeAll(async () => {
  await initI18n("zh-Hans");
});

describe("the line of a wait", () => {
  const line = (wait: Partial<TodoWait>) => waitLine(wait as TodoWait, NOW);

  it.each<[Partial<TodoWait>, string]>([
    [{ kind: "outside", who: "审批人", what: "审批", until: at(175) }, `等审批人审批 · ${clock(at(175))} 再看`],
    [{ kind: "outside", who: "平台组", what: "平台组审批" }, "等平台组审批"],
    [{ kind: "outside", what: "等 CI 跑完。" }, "等CI 跑完"],
    [{ kind: "outside" }, "等外面的结果"],
    [{ kind: "task", what: "① Build" }, "等 ① 做完"],
    [{ kind: "task", what: "① Build", more: 2 }, "等 ① 等 3 项做完"],
    [{ kind: "task" }, "排队开工"],
    [{ kind: "model", until: at(240) }, `额度用完 · ${clock(at(240))} 恢复`],
    [{ kind: "agent", who: "Reviewer" }, "等「Reviewer」回话"],
    [{ kind: "command", what: "gh run watch", since: at(-3) }, "等后台命令 gh run watch · 3 分钟"],
    [{ kind: "command", what: "等 PR #7 的检查跑完" }, "等 PR #7 的检查跑完"],
    [{ kind: "timer", until: at(1), since: at(-1) }, `定时器 · ${clock(at(1))} 再看`],
    [{ kind: "check", who: "main", until: at(175) }, `主对话 ${clock(at(175))} 再看`],
    [{ kind: "check", who: "supervisor" }, "等督办来看"],
    // a kind a newer manager names says at least whom it waits for
    [{ kind: "approval" as TodoWait["kind"], what: "法务" }, "等法务"],
    // self-standing status labels render verbatim without a doubled "等" prefix
    [{ kind: "outside", what: "已过审待发版" }, "已过审待发版"],
    [{ kind: "outside", what: "排队合车发版中", since: at(-10) }, "排队合车发版中 · 10 分钟"],
    [{ kind: "outside", what: "待合并发布。" }, "待合并发布"],
    [{ kind: "outside", what: "正在灰发" }, "正在灰发"],
    [{ kind: "outside", what: "发版审批中" }, "发版审批中"],
    [{ kind: "outside", what: "等 已过审待发版" }, "已过审待发版"],
    [{ kind: "outside", what: "Queued for release" }, "Queued for release"],
    [{ kind: "outside", what: "In line for deploy" }, "In line for deploy"],
    // noun targets keep their leading "等"
    [{ kind: "outside", what: "CI" }, "等CI"],
    [{ kind: "outside", what: "PR #7" }, "等PR #7"],
  ])("%o", (wait, want) => expect(line(wait)).toBe(want));

  it("renders English self-standing outside statuses verbatim while keeping noun targets prefixed", async () => {
    await initI18n("en");
    try {
      expect(line({ kind: "outside", what: "Queued for release" })).toBe("Queued for release");
      expect(line({ kind: "outside", what: "Approved for train 105" })).toBe("Approved for train 105");
      expect(line({ kind: "outside", what: "Ready to deploy" })).toBe("Ready to deploy");
      expect(line({ kind: "outside", what: "Pending release window" })).toBe("Pending release window");
      expect(line({ kind: "outside", what: "Scheduled for 18:00" })).toBe("Scheduled for 18:00");
      expect(line({ kind: "outside", what: "Holding for freeze" })).toBe("Holding for freeze");
      expect(line({ kind: "outside", what: "In line for release" })).toBe("In line for release");
      expect(line({ kind: "outside", what: "CI" })).toBe("Waits for CI");
      expect(line({ kind: "outside", what: "PR #7" })).toBe("Waits for PR #7");
      expect(line({ kind: "outside", who: "Release desk", what: "Release desk approval" })).toBe("Waits for Release desk approval");
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("says for how long only from a minute on, and no time that is long past", () => {
    expect(line({ kind: "command", what: "sleep 300", since: at(-0.5) })).toBe("等后台命令 sleep 300");
    expect(waitEnd({ kind: "timer", until: at(-4) } as TodoWait, NOW)).not.toBe("");
    expect(waitEnd({ kind: "timer", until: at(-6) } as TodoWait, NOW)).toBe("");
    expect(waitLine(undefined, NOW)).toBe("");
    expect(waitLine({ kind: "outside", what: "CI" } as TodoWait, NOW, t("cockpit.nudge"))).toBe(`等CI · ${t("cockpit.nudge")}`);
  });
});

describe("what an Agent waits for, and whether its own work goes on", () => {
  const row = (patch: Partial<Session>) => ({ machine_id: "m", session_id: "s", status: "idle", state: "idle", ...patch }) as Session;

  it("is the row's word, else read off the fields of a manager of before, one object for one row", () => {
    const wait = { kind: "timer" } as TodoWait;
    expect(waitOf(row({ wait }))).toBe(wait);
    const old = row({ state: "working", status: "working", background_waiting: true, state_since: at(-2), background: [{ id: "b", kind: "shell", command: "until ok\ndo sleep 1; done" }] as Session["background"] });
    expect(waitOf(old)).toEqual({ kind: "command", what: "until ok", more: 0, since: at(-2) });
    expect(waitOf(old)).toBe(waitOf(old));
    const limit = row({ state: "unread", turn_error: "limit", turn_error_kind: "usage_limit", turn_error_resets_at: new Date(Date.now() + 3600_000).toISOString() });
    expect(waitOf(limit)?.kind).toBe("model");
    expect(waitOf(limit)).toBe(waitOf(limit));
    // a manager of now that says nothing waits for nothing, whatever still runs
    expect(waitOf(row({ background_working: true, background_waiting: true }))).toBeUndefined();
    expect(waitOf(row({}))).toBeUndefined();
  });

  it("goes on by what moves, and says it", () => {
    expect([moves(row({ background_working: true })), moves(row({ background_working: true, background_waiting: true })), moves(row({})), moves(undefined)]).toEqual([true, false, false, false]);
    const tests = row({ background_working: true, background: [{ id: "b", kind: "shell", description: "make test", started_at: at(-6) }] as Session["background"] });
    expect(doing(tests, undefined, NOW)).toBe("后台在跑 make test · 6 分钟");
    expect(doing(row({ state: "working", status: "working", activity: "go test", activity_at: at(-3) }), "go test", NOW)).toBe("go test · 3 分钟");
    expect(doing(row({ background_working: true, running_subagents: 3, waiting: true }), undefined, NOW)).toBe("3 个子 Agent 在做");
    expect(doing(row({}), undefined, NOW)).toBe("");
  });
});

/** The word and the mark are one answer: each mark has its own words, and 进行中 stands by the blue dot alone. */
function pair(row: MissionRow, { state, word }: TaskLook) {
  expect(word === t("cockpit.zone_active")).toBe(state === "live");
  const words: Record<TaskLook["state"], string[]> = {
    needs: [stateName("needs_you")], live: [t("cockpit.zone_active")], waits: [stateName("waiting"), t("cockpit.reminders")], away: [t("sidebar.offline")],
    handed: [t("assistant-tasks.review_pending"), t("cockpit.with_main")], failed: [row.label], done: [closedWord(row)], undone: [closedWord(row)],
  };
  expect(words[state]).toContain(word);
}

describe("mark and word", () => {
  it.each(views.cases.map((c) => [c.name, c] as const))("are a pair in the view's case %s", (_, c) => {
    const now = Date.parse(c.input.now);
    const todo = { ...c.input.todo, view: c.expected.view } as unknown as Todo;
    const row = rowAlone(todo, makeSessionLookup(c.input.sessions as unknown as Session[]), now);
    for (const online of [true, false]) pair(row, taskLook(row, online));
  });

  it("are a pair for every task of the cockpit's day", () => {
    const data = cockpitFixture(NOW), lookup = makeSessionLookup(data.sessions);
    expect(data.todos.length).toBeGreaterThan(20);
    for (const todo of data.todos) {
      const row = rowAlone(todo, lookup, NOW);
      pair(row, taskLook(row, true));
    }
  });
});

// The web's step of spec/fixtures/waits/agy_schedule.json (AGENTS/fixtures/waits.md): the same words on the task, its page's line, and
// the Agent's row.
it("says 等待中 and 定时器, with when it looks again, of an Agent that called schedule", () => {
  const now = Date.parse(replay.now), session = replay.session as unknown as Session;
  const todo = { ...replay.todo, view: replay.view } as unknown as Todo;
  const row = rowAlone(todo, makeSessionLookup([session]), now);
  const line = `定时器 · ${usageLimitClock(replay.view.wait.until, now)} 再看`;
  expect(taskLook(row, true)).toEqual({ state: "waits", word: "等待中", why: line });
  expect(agentLook(session, row)).toEqual({ state: "waits", wait: replay.session.wait });
  expect(waitLine(waitOf(session), now)).toBe(line);
});

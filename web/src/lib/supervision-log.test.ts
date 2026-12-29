// One ledger, from the manager's store to the words on the page: the manager's own test holds the verdicts of these cases to their
// ledgers (server/internal/assistant/supervision/log_test.go), this one the words to the verdicts.
import { readFileSync } from "node:fs";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import { initI18n, t } from "../i18n";
import { calledFor, logLines, verdictLine, verdictWords } from "./supervision-log";
import type { TodoRunRef, TodoSupervisionLog, TodoVerdict } from "./todo-view-wire";

type Words = { standing?: string; log: string[] };
const { cases } = JSON.parse(readFileSync(new URL("../../../spec/fixtures/supervision-log/cases.json", import.meta.url), "utf8")) as
  { cases: { name: string; expected: { supervision: TodoSupervisionLog; words: Record<string, Words> } }[] };
const nameOf = (to: TodoRunRef | undefined) => to?.session_id;

describe.each(["en", "zh-Hans"])("%s", (language) => {
  beforeEach(() => initI18n(language));
  afterEach(() => initI18n("zh-Hans"));

  it.each(cases)("$name", ({ expected: { supervision: { verdict, log }, words } }) => {
    const said: Words = {
      ...(verdict && { standing: verdictLine(verdict, verdictWords(verdict, nameOf)) }),
      log: logLines(log, nameOf).map(({ word, says, to }) => `${word}｜${says}${to ? ` → ${to}` : ""}`),
    };
    expect(said).toEqual(words[language]);
    expect(JSON.stringify(said)).not.toMatch(/Please resume|Option A|All three items/);
  });
});

it("a line stands for each of the verdicts it folds, and one this page does not know is in none", () => {
  const at = (minute: number, patch: Partial<TodoVerdict>): TodoVerdict => ({ at: `2026-12-01T10:0${minute}:00Z`, kind: "heartbeat", by: { kind: "persona" }, ...patch });
  const log = [at(5, {}), at(4, { says: "It goes on" }), at(3, { kind: "a_later_kind" }), at(2, { kind: "steer", says: "Asked for the picture" }), at(1, { kind: "steer", says: "Asked for the numbers" }), at(0, {})];
  expect(logLines(log, () => undefined).map(({ kind, verdicts }) => [kind, verdicts.map((v) => v.at.slice(15, 16))]))
    .toEqual([["heartbeat", ["5", "4"]], ["steer", ["2"]], ["steer", ["1"]], ["heartbeat", ["0"]]]);
});

it("says what was wrong where the ledger does, and only that something was where it does not", () => {
  expect(calledFor(["worker_fault", "worker_offline"])).toBe(t("todos.fault_offline"));
  expect(calledFor(["worker_fault", "a_later_fault", "check_due"])).toBe(`${t("todos.run_signal_fault")} · ${t("todos.run_signal_scheduled")}`);
  expect(calledFor(undefined)).toBe("");
});

it("keeps identical instructions and checks separate across supervisor changes", () => {
  const runs = ["one", "two"].map((machine_id) => ({ kind: "run" as const, run: { machine_id, session_id: "lead" } }));
  const chats = ["main", "other"].map((conversation_id) => ({ kind: "persona" as const, conversation: { conversation_id, is_main: conversation_id === "main" } }));
  for (const kind of ["heartbeat", "steer"] as const) {
    const log = [...runs, ...chats].map((by, i) => ({ at: `2026-12-01T10:0${i}:00Z`, by, kind, says: "Continue" }));
    expect(logLines(log, nameOf).map((line) => line.verdicts)).toEqual(log.map((v) => [v]));
  }
});

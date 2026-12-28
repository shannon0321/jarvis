import { readFileSync } from "node:fs";
import { describe, expect, it } from "vitest";
import { STOPPED_REPORT } from "../test-support/supervision-report-fixture";
import { chatLines } from "./chat-lines";
import { formatPersonaEnvelope, isWorkerSuperviseDigest } from "./injected";
import { isReportTemplateLine, supervisionReport } from "./supervision-report";
import type { Item } from "./types";

const report = formatPersonaEnvelope({
  v: 1, id: "example-envelope", channel: "supervision", kind: "supervise", level: "triage", todo_ids: ["todo_example", "todo_review"],
}, "📋 Supervision: 2 of the tasks you handed out need you\n" +
  "(This is a supervision message from Persona, not a message from the user.)\n" +
  "<persona-supervision level=\"triage\" />\n" +
  "1. Task “Verify the release” (todo_example, signal=accepted): All checks passed.\n" +
  "2. Task “Review the patch” (todo_review, signal=review)\n   The worker needs a review.\n" +
  "How to handle these signals:\nInternal instructions");

it("extracts the task title, durable link, status and summary without exposing internal instructions", () => {
  expect(supervisionReport(report)).toEqual([
    { todo: "todo_example", title: "Verify the release", state: "accepted", summary: "All checks passed." },
    { todo: "todo_review", title: "Review the patch", state: "review", summary: "The worker needs a review." },
  ]);
});

it("uses the worker envelope even if the heading changes and ignores quoted digests", () => {
  const digest = formatPersonaEnvelope({
    v: 1, id: "worker", channel: "supervision", kind: "worker_supervise", todo_ids: ["todo_example"],
  }, "The task needs attention.");
  const quote = '<persona-context kind="message-source">{"author":"user"}</persona-context>\n' + digest;
  expect(isWorkerSuperviseDigest(digest)).toBe(true);
  expect(supervisionReport(digest)).toEqual([{ todo: "todo_example" }]);
  expect(isWorkerSuperviseDigest(quote)).toBe(false);
  expect(supervisionReport(quote)).toEqual([]);
  expect(isWorkerSuperviseDigest("Persona · supervision: 2 things I plan to do")).toBe(false);
  expect(isWorkerSuperviseDigest("Persona · supervision: 2 of the worker tasks you handed out with task_plan need you. This message is not from the user.")).toBe(true);
});

it("puts the worker's question ahead of template wording and exposes evidence separately", () => {
  const notice = formatPersonaEnvelope({ v: 1, id: "example", channel: "supervision", kind: "supervise", todo_ids: ["todo_example"] },
    "1. Task “Verify the release” (todo_example, signal=report): the Agent is reporting to you on its own initiative: needs your call; on fixture session_id=internal\n" +
    "   It said:\n     Can this wait until the next window?\n   Evidence it gave:\n   - Evidence example\n" +
    "   Acceptance criteria: not recorded\nHow to handle this signal:\nInternal instructions");
  expect(supervisionReport(notice)).toEqual([{
    todo: "todo_example", title: "Verify the release", state: "report_question",
    summary: "Can this wait until the next window?", evidence: ["Evidence example"],
  }]);
});

it("previews the worker's words when its report and last reply are merged", () => {
  const notice = formatPersonaEnvelope({ v: 1, id: "example", channel: "supervision", kind: "supervise", todo_ids: ["todo_example"] },
    "1. Task “Verify the release” (todo_example, signal=worker_stopped): the worker reported completion; on fixture session_id=internal\n" +
    "   Its report and last reply, merged:\n     ## Release check\n     Both builds passed.\nHow to handle this signal:\nInternal instructions");
  expect(supervisionReport(notice)).toMatchObject([{ title: "Verify the release", summary: "## Release check\nBoth builds passed." }]);
});

it("keeps Main's tools and normal reply outside the legacy supervision disclosure", () => {
  const items: Item[] = [
    { id: "report", seq: 1, role: "user", kind: "text", text: report, turn_visibility: "archived" },
    { id: "read", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "tool", tool_name: "Read" },
    { id: "result", seq: 3, role: "user", kind: "tool_result", tool_use_id: "tool", text: "Verified" },
    { id: "answer", seq: 4, role: "assistant", kind: "text", text: "I reviewed the report." },
  ];
  const lines = chatLines(items, { live: true, role: "main" });
  expect(lines).toHaveLength(1);
  expect(lines[0]).toMatchObject({ kind: "segment", live: true, seg: {
    user: { source: { kind: "supervision" } },
    answer: { text: "I reviewed the report." },
    steps: expect.arrayContaining([expect.objectContaining({ kind: "tool", id: "read" })]),
  } });
});

it("uses explicit supervision provenance for a plain report without treating quoted text as a report", () => {
  expect(supervisionReport("Checks passed", { kind: "supervision" })).toHaveLength(1);
  expect(supervisionReport("Checks passed", { kind: "conversation" })).toEqual([]);
  expect(supervisionReport(report, { kind: "conversation" })).toEqual([]);
  expect(supervisionReport("Checks passed")).toEqual([]);
});

it("uses the transcript item's origin before selecting the worker digest layout", () => {
  const text = "Persona · supervision: 1 of your to-do's tasks need you. This message is not from the user.";
  const old: Item = { id: "digest", seq: 1, role: "user", kind: "text", text, turn_visibility: "archived" };
  const reply: Item = { id: "reply", seq: 2, role: "assistant", kind: "text", text: "Checked the task." };
  const opts = { role: "agent" } as const;
  expect(chatLines([old, reply], opts)[0].kind).toBe("segment");
  const typed = { ...old, facets: { input: { via: "typed" } } };
  expect(isWorkerSuperviseDigest(typed)).toBe(false);
  const supervisor = { ...old, facets: { input: { via: "relay" } }, source: { kind: "supervision" } };
  expect(chatLines([supervisor, reply], opts)[0].kind).toBe("supervision");
  const worker = {
    ...supervisor,
    text: formatPersonaEnvelope({ v: 1, id: "digest", channel: "supervision", kind: "worker_supervise" }, "Check the task."),
  };
  expect(isWorkerSuperviseDigest({ ...typed, text: worker.text })).toBe(false);
  expect(chatLines([worker, reply], opts)[0].kind).toBe("segment");
});

const supervise = (body: string, ids = ["todo_example"]) =>
  formatPersonaEnvelope({ v: 1, id: "example", channel: "supervision", kind: "supervise", todo_ids: ids }, body);
/** The server's own sample of a message, and what is read out of it. */
const sample = (name: string) => readFileSync(new URL(`../../../server/internal/assistant/testdata/prompts/${name}.golden`, import.meta.url), "utf8");
const golden = (name: string) => supervisionReport(sample(name));
const PROTOCOL = /Cut to fit|spec_rev|Evidence ref|independent checks|Recheck missing|Needs verification|How to handle|source=|session_id|persona-|supervision message from|omitted \d+ chars|\(\+\d+ more\)|What the Agent said/u;

describe("the lines a report carries for the model that reads it", () => {
  it("keeps only the Agent's words, its evidence and the state of each criterion of a stop cut to fit", () => {
    const [entry, ...rest] = supervisionReport(STOPPED_REPORT);
    expect(rest).toEqual([]);
    expect(entry).toEqual({
      todo: "todo_oncall", title: "Ask both on-call rotations", state: "worker_stopped",
      summary: "1) The ticket is open and both engineers have joined.\n2) The feedback group is still closed to us; nothing was sent there.",
      criteria: [{ number: 1, state: "met", claimed: true }, { number: 2, state: "met", claimed: true }],
      evidence: ["ticket=1001, chat=group_a … =engineer.b, card=message_1", "Feedback group: not joined (2300 … ary=engineer.c", "ticket create (rc=0 … read back: four questions, no private data."],
      moreEvidence: 1,
    });
    expect(JSON.stringify(entry)).not.toMatch(PROTOCOL);
  });

  it("tells a criterion somebody checked from the Agent's own word, in the facts and in the older list", () => {
    const facts = supervise("1. Task “Ship” (todo_example, signal=review): awaiting review\n" +
      "   spec_rev=1. Evidence ref: todo_get(id=\"todo_example\", criterion=N).\n" +
      "   #1 [met] source=supervisor:main observation=met subject_fingerprint=\"a\" verifier=review policy=p at=1 ttl=2 expired=false\n" +
      "   #2 [met] source=agent:box/a\n   #3 [pending] source=ledger\n   #4 [not_met] source=supervisor:main\n   Needs verification: #2 #3 #4\n");
    expect(supervisionReport(facts)[0].criteria).toEqual([
      { number: 1, state: "met", claimed: false }, { number: 2, state: "met", claimed: true },
      { number: 3, state: "pending", claimed: false }, { number: 4, state: "not_met", claimed: false }]);
    const list = supervise("1. Task “Ship” (todo_example, signal=review): awaiting review\n   Acceptance criteria:\n" +
      "   1. [met] Merged — pull/9 (by agent:box/a)\n   2. [met] Built — green (by supervisor:main)\n   3. [pending] Deployed\n");
    expect(supervisionReport(list)[0]).toMatchObject({ summary: "awaiting review", criteria: [
      { number: 1, state: "met", claimed: true }, { number: 2, state: "met", claimed: false }, { number: 3, state: "pending", claimed: false }] });
  });

  it("leaves the Agent's own words whole, also those that read like the template or name a place", () => {
    const said = "The build passed; on the second run too.\n\n- spec_rev=2 is what I checked\n  - nested\nNeeds verification: the logo";
    const notice = supervise("1. Task “Ship” (todo_example, signal=report): the Agent is reporting to you on its own initiative: progress; on box session_id=internal\n" +
      `   It said:\n${said.split("\n").map((line) => `     ${line}`).join("\n")}\n   Needs verification: #1\n`);
    expect(supervisionReport(notice)[0]).toEqual({ todo: "todo_example", title: "Ship", state: "report", summary: said });
  });

  it("shows no address of the reply that Main is given to link to", () => {
    const place = "/s/box/agent-1?at=cci%3Astep%401%230%28a%29";
    const stop = (words: string) => supervise(`1. Task “Ship” (todo_example, signal=worker_stopped, link /todos/todo_example): the worker ended its turn; on box session_id=internal\n   ${words}\n\nHow to handle this signal:\n- act\n`);
    for (const how of [`(whole, ${place})`, `(a part, ${place}, agent_read session_id=agent-1 mode=final_reply full=true has all of it)`]) {
      expect(supervisionReport(stop(`What the Agent said last ${how}:\n   Option B it is.`))[0], how).toMatchObject({ title: "Ship", state: "worker_stopped", summary: "Option B it is." });
    }
    expect(supervisionReport(stop(`It said:\n     Checked.\n   Its worker's last reply: ${place}`))[0]).toMatchObject({ summary: "Checked." });
  });

  it("joins the lines of one piece of evidence and stops before the next signal of the same task", () => {
    const notice = supervise("1. Task “Ship” (todo_example, signals=report, worker_stopped)\n   - report: needs your call\n     It said:\n       Ship now?\n" +
      "     Evidence it gave:\n     - tests\n     18 passed\n     - build\n   - worker_stopped: the worker ended its turn; on box session_id=internal\n   What the Agent said last:\n   Ship now?\n");
    expect(supervisionReport(notice)[0]).toEqual({ todo: "todo_example", title: "Ship", state: "report_question", summary: "Ship now?", evidence: ["tests\n18 passed", "build"] });
  });

  it.each([
    ["worker_stopped", "the worker ended its turn; on box session_id=internal", undefined],
    ["worker_fault", "the worker could not continue (turn_error) (The model request failed.); on box session_id=internal", "The model request failed."],
    ["worker_fault", "the task stands still (task_stalled) (stalled: worker offline for 5m)", "stalled: worker offline for 5m"],
    ["check_due", "the check you set is due (Is the import over?); since your last look 25m ago: no transcript progress; on box session_id=internal", "Is the import over?"],
    ["check_due", "the check you set is due again, unchanged since the last 3 notices; since your last look 25m ago: 4 new transcript entries; on box session_id=internal", undefined],
    // a detail of several lines closes its bracket on the last one
    ["worker_fault", "the worker could not continue (turn_error) (The request was refused (see the notes).\n   Try again later.); on box session_id=internal", "The request was refused (see the notes)."],
    ["worker_stopped", "the worker reported completion; on box session_id=internal", undefined],
    ["ready_for_main_closeout", "checks passed, still open for Main to decide (all three hold)", "all three hold"],
    ["parent_closeout", "the child to-dos are completeAll 2 part_of child to-dos are now done.; on box session_id=internal", undefined],
    ["report", "stuck; on box session_id=internal", "stuck"],
    ["worker_input", "the worker needs input (blocked); on box session_id=internal", undefined],
    ["report", "blocked: the key is missing; on box session_id=internal", "blocked: the key is missing"],
  ])("reads out of %s only what its line does not say: %s", (signal, reason, summary) => {
    const notice = supervise(`1. Task “Ship” (todo_example, signal=${signal}): ${reason}\n   Acceptance criteria: not recorded\n\nHow to handle this signal:\n- \`${signal}\`: act.\n`);
    expect(supervisionReport(notice)).toEqual([{ todo: "todo_example", title: "Ship", state: /blocked|stuck/u.test(reason) ? "report_blocked" : signal, summary }]);
  });

  it("goes by the signal that asks for the most where a task has several, in whatever order they come", () => {
    const LINES = { check_due: "the check you set is due (Is it over?)", worker_input: "the worker needs input (blocked); on box session_id=internal", worker_fault: "the worker could not continue (turn_error) (Refused.)", worker_stopped: "the worker ended its turn" };
    const both = (...signals: (keyof typeof LINES)[]) => { const [{ state, summary }] = supervisionReport(supervise(`1. Task “Ship” (todo_example, signals=${signals.join(", ")})\n${signals.map((signal) => `   - ${signal}: ${LINES[signal]}`).join("\n")}\n`)); return [state, summary]; };
    for (const order of [["worker_stopped", "worker_input"], ["worker_input", "worker_stopped"]] as const) expect(both(...order)).toEqual(["report_blocked", undefined]);
    for (const order of [["check_due", "worker_fault"], ["worker_fault", "check_due"]] as const) expect(both(...order)).toEqual(["worker_fault", "Refused."]);
    expect(both("check_due", "worker_stopped")).toEqual(["check_due", "Is it over?"]);
    // most headings end in a link to the task, which is no signal
    const linked = supervisionReport(supervise(`1. Task “Ship” (todo_example, signal=worker_input, link https://example.com/todos/todo_example): ${LINES.worker_input}\n`));
    expect(linked).toEqual([{ todo: "todo_example", title: "Ship", state: "report_blocked" }]);
    const several = supervisionReport(supervise(`1. Task “Ship” (todo_example, signals=worker_stopped, worker_fault, link https://example.com/todos/todo_example)\n   - worker_stopped: ${LINES.worker_stopped}\n   - worker_fault: ${LINES.worker_fault}\n`));
    expect(several).toMatchObject([{ state: "worker_fault", summary: "Refused." }]);
  });

  it("reads each task of a batch by itself, and nothing from a message with no task in it", () => {
    const batch = supervise("1. Task “First” (todo_a, signal=worker_stopped): done\n   #1 [met] source=agent:box/a\n   Needs verification: #1\n\n" +
      "2. Worker to-do “Second” (todo_b, signal=worker_input): the worker needs input\n   Its evidence:\n   - log\n", ["todo_a", "todo_b"]);
    expect(supervisionReport(batch)).toEqual([
      { todo: "todo_a", title: "First", state: "worker_stopped", summary: "done", criteria: [{ number: 1, state: "met", claimed: true }] },
      { todo: "todo_b", title: "Second", state: "worker_input", evidence: ["log"] }]);
    expect(supervisionReport(supervise("Needs verification: #1\nHow to handle this signal:\n- act"))).toEqual([{ todo: "todo_example" }]);
  });

  it("tells how a closed to-do ended, as the server's own messages put it, without the call and the ids in them", () => {
    expect(golden("supervise.accepted")).toMatchObject([{ state: "accepted", summary: "督办 Agent 验收通过\nhttps://github.com/o/r/pull/9" }]);
    expect(golden("supervise.cannot")).toMatchObject([{ state: "cannot", summary: "the repository is archived" }]);
    expect(golden("supervise.cancelled")).toMatchObject([{ state: "cancelled", summary: "the repository is archived" }]);
    const ended = (text: string) => { const [{ state, summary }] = supervisionReport(supervise(`1. Task “Ship” (todo_example, signal=accepted): (${text})\n`)); return [state, summary]; };
    expect(ended('Accepted by its supervisor Agent s2; PR https://example.com/pull/9 (merged); all three hold; todo_get(id="todo_example")')).toEqual(["accepted", "督办 Agent 验收通过 · all three hold\nhttps://example.com/pull/9"]);
    expect(ended('Accepted by the hub; todo_get(id="todo_example")')).toEqual(["accepted", undefined]);
    expect(ended('Accepted by roll-up; PR https://example.com/pull/9')).toEqual(["accepted", "https://example.com/pull/9"]);
    expect(ended('Cancelled, not done; todo_get(id="todo_example")')).toEqual(["cancelled", undefined]);
    expect(ended('Accepted by its supervisor Agent s2; PR merged; verified live; todo_get(id="todo_example")')).toEqual(["accepted", "督办 Agent 验收通过 · PR merged; verified live"]);
  });

  it("reads the question a card asks, in Main's message and in a supervisor Agent's, without the card's ids", () => {
    expect(golden("supervise.worker_input").map(({ summary }) => summary)).toEqual(["Which branch should I use?",
      "Only the owner can decide whether the announcement will be public. Which audience should I prepare it for?"]);
    const lead = supervise("1. Worker to-do “Ship” (todo_example, signals=worker_stopped, worker_input)\n   - worker_stopped: the worker ended its turn\n   - worker_input: the worker needs input\n" +
      "   Questions waiting for your decision:\n   - ix_1: Which branch?\n   - ix_2: Which colour?\n   Specification updated (rev 2 → 4): Main updated this to-do's goal.\n");
    expect(supervisionReport(lead)).toEqual([{ todo: "todo_example", title: "Ship", state: "worker_input", summary: "Which branch?\nWhich colour?" }]);
  });

  it("reads the tasks a supervisor Agent starts with, whatever is said of where each stands, and takes nobody's words for it", () => {
    const role = '<persona-context kind="conversation-role">\nSupervise this to-do.\n</persona-context>\n\n', first = sample("task_supervisor_attached");
    const example = { todo: "todo_example1", title: "Example task", state: "assigned", summary: "1. The change is merged\n2. The checks pass" };
    expect(supervisionReport(role + first)).toEqual([example, { todo: "todo_example2", title: "Another task", state: "assigned" }]);
    const standing = first.replace("these to-dos:", "these to-dos. What was told before is not told again:").replace('" on box', ' of "two"" on box: its Agent reported 14:12: "done", next check 14:50');
    expect(supervisionReport(role + standing)[0]).toEqual({ ...example, title: 'Example task of "two"' });
    for (const words of [first, `<persona-context kind="message-source">{"author":"user"}</persona-context>\n${role}${first}`]) expect(supervisionReport(words), words.slice(0, 40)).toEqual([]);
  });

  it("drops protocol lines from a report that is only words, and says when it cuts a long one", () => {
    expect(supervisionReport("Checks passed\nspec_rev=0. Evidence ref: todo_get\n#1 [met] source=agent:box/a\nNeeds verification: #1", { kind: "supervision" }))
      .toEqual([{ summary: "Checks passed" }]);
    expect(supervisionReport("x".repeat(900), { kind: "supervision" })[0].summary).toBe(`${"x".repeat(800)}…`);
  });

  it("knows every heading the server's templates write", () => {
    const templates = ["assistant/supervise_block", "assistant/supervise_detail", "agents/worker_supervise_detail"].map((name) =>
      readFileSync(new URL(`../../../server/internal/prompts/${name}.md`, import.meta.url), "utf8"));
    const headings = templates.flatMap((template) => template.split("\n")).map((line) => line.trim().split("{{", 1)[0]).filter((line) => /^[A-Za-z]/u.test(line));
    expect(headings.length).toBeGreaterThan(20);
    expect(headings.filter((line) => !isReportTemplateLine(line))).toEqual([]);
  });
});

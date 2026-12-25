// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item, Session } from "../../lib/types";
import type { Segment, Step } from "../../lib/timeline-types";
import { groupHeading, type ToolStep, type WorkGroupNode, type WorkLineStyle } from "../../lib/work-groups";
import {
  ActionRow,
  argumentLines,
  DIFF_FOLD_LINES,
  DiffBlocks,
  diffStats,
  editDiffs,
  foldDiffs,
  inlineInput,
  lineDiff,
  planUpdate,
  presentAction,
  toolKindIcon,
} from "./ActionRow";
import { forgetExpanded, openExpanded } from "./expanded";
import { PlanCard } from "./PlanCard";
import { Answer } from "./Answer";
import { bubbleLines, SegmentView, UserBubble } from "./SegmentView";
import { SubagentCard } from "./SubagentCard";
import { LiveThinking } from "./ThinkingCard";
import { ThinkingRow } from "./ThinkingRow";
import { WorkGroup, WorkPending, type WorkProps } from "./WorkGroup";
import { getState, reset, upsertSession } from "../../lib/store";
import { clearLive, receiveLive } from "../../lib/live";
import { emptyTaskIndex } from "../../lib/tasks";
import { segmentIdentity, segments } from "../../lib/turn-segments";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { isolateBlock } from "../../test-support/shared-suite";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("basics", () => {
  isolateBlock();

  const T0 = Date.parse("2026-11-04T10:00:00Z");

  const at = (s: number) => new Date(T0 + s * 1000).toISOString();

  const use = (id: string, name: string, input: Record<string, unknown>, ts = 0): Item => ({ id: `${id}#0`, seq: Number(id.replace(/\D/g, "")) || 1, role: "assistant", kind: "tool_use", tool_name: name, tool_use_id: `c-${id}`, tool_input: input, ts: at(ts) });

  const res = (id: string, text = "ok", ts = 1): Item => ({ id: `${id}-r#0`, seq: 1, role: "user", kind: "tool_result", tool_use_id: `c-${id}`, text, ts: at(ts) });

  const tool = (id: string, name: string, input: Record<string, unknown>, done = true): ToolStep => ({ kind: "tool", id: `${id}#0`, use: use(id, name, input), result: done ? res(id) : undefined, images: [] });

  const props: WorkProps = { mid: "m", sid: "s", scope: "t:", expandFold: async () => {} };

  const group = (children: Step[], live: boolean): WorkGroupNode => ({ kind: "group", id: `work-${live}`, children: children.map((step) => ({ kind: "step", step })), live, startedAt: T0 });

  const inChat = (lineStyle: WorkLineStyle, line: React.ReactElement) => <ChatContext.Provider value={{ scope: "t:", tasks: emptyTaskIndex(), subagents: [], lineStyle }}>{line}</ChatContext.Provider>;
  const inAgent = (line: React.ReactElement) => inChat("agents", line);

  describe("WorkGroup", () => {
    it("its header, a subagent card's and a plan's are a finger tall on a touch screen (#1996)", () => {
      const coarse = "[@media(pointer:coarse)]:min-h-10";
      const head = renderToStaticMarkup(<WorkGroup g={group([tool("t1", "Grep", { pattern: "x" })], false)} p={props} />);
      // the margin gives back what the height adds, so the group does not move
      expect(head).toContain(`[@media(pointer:coarse)]:-my-[7.5px] ${coarse}`);
      expect(renderToStaticMarkup(<SubagentCard step={tool("a1", "Task", { description: "查", prompt: "p" })} status="completed" mid="m" />)).toContain(coarse);
      expect(renderToStaticMarkup(<PlanCard id="p" todos={[{ content: "读", status: "pending" }]} />)).toContain(coarse);
    });

    it("while live: one collapsed line, the spinner, the command it is at and the clock, with no preview", () => {
      const html = renderToStaticMarkup(inAgent(<WorkGroup g={group([tool("t1", "Bash", { command: "ls", description: "看目录" }, false)], true)} p={props} />));
      expect(html).toContain('data-work-group="live"');
      // the hover title adds how many calls ran
      expect(html).toContain('title="ls · 1 次工具调用"');
      expect(html).toContain('data-work-state="live"');
      // the spinner, then the words after it, still; that it is still going is said to a screen reader
      // only, and never as "Working…"
      expect(html).toMatch(/<span class="sr-only">进行中<\/span><span class="flex min-w-0"><span data-work-heading="true" class="min-w-0 [^"]*truncate">ls<\/span>/);
      expect(html).not.toContain("正在工作");
      // with nothing it can name it is work, still never "Working…"
      const empty = renderToStaticMarkup(<WorkGroup g={group([], true)} p={props} />);
      expect(empty).toMatch(/data-work-heading="true"[^>]*>工作过程<\/span>/);
      expect(empty).not.toContain("正在工作");
      expect(html).not.toMatch(/看目录|读取|编辑|当前步骤/);
      expect(html).toMatch(/data-work-elapsed="true" class="[^"]*font-mono text-label[^"]*tabular-nums">[\dsmh天小时分 ]+</);
      expect(html).not.toContain("data-live-preview");
      expect(html).toContain('aria-expanded="false"');
      expect(html).not.toContain("data-work-detail"); // a lazy Collapse: nothing until it opens
    });

    describe("a live line names the step it is at, in the words of that step's row", () => {
      let host: HTMLDivElement;
      let root: Root;
      const running = (id: string, name: string, input: Record<string, unknown>, ts: number): ToolStep => ({ kind: "tool", id: `${id}#0`, use: use(id, name, input, ts), images: [] });
      const ended = (step: ToolStep, ts: number): ToolStep => ({ ...step, result: res(step.id.replace("#0", ""), "ok", ts) });
      const draw = (steps: Step[], style: WorkLineStyle = "agents", live = true) => act(() => root.render(inChat(style, <WorkGroup g={group(steps, live)} p={props} />)));
      const words = () => host.querySelector("[data-work-heading]")?.textContent;
      const clock = () => host.querySelector("[data-work-elapsed]")?.textContent;
      const pass = (ms: number) => act(() => { vi.advanceTimersByTime(ms); });
      const read = (id: string, session: string, ts: number) => running(id, "mcp__persona__agent_read", { session_id: session, turns: 2 }, ts);

      beforeEach(() => {
        vi.useFakeTimers({ now: T0 + 60_000 });
        host = document.createElement("div");
        root = createRoot(host);
      });
      afterEach(() => {
        act(() => root.unmount());
        vi.useRealTimers();
        forgetExpanded();
        reset();
      });

      it("in Main its latest call: through a burst never more than two seconds behind, and nothing flashes by", () => {
        const calls: ToolStep[] = [], said: { words?: string; at: number }[] = [];
        // a call every 0.9 s for 15 s, each over before the next
        for (let ms = 0; ms < 15_000; ms += 100) {
          if (ms % 900 === 0) calls.push(ended(running(`t${calls.length + 1}`, "mcp__persona__knowledge_search", { query: `q${calls.length}` }, 60 + ms / 1000), 60.5 + ms / 1000));
          draw(calls, "assistant");
          if (words() !== said.at(-1)?.words) said.push({ words: words(), at: ms });
          // the call it names was the latest no longer than two seconds ago
          const named = Number(/q(\d+)$/.exec(words() ?? "")?.[1]);
          expect(ms - (named + 1) * 900).toBeLessThanOrEqual(2000);
          pass(100);
        }
        expect(said.length).toBeGreaterThan(5);
        said.slice(1).forEach(({ at }, i) => expect(at - said[i].at).toBeGreaterThanOrEqual(2000));
        // it stays named while Main thinks about it
        pass(30_000);
        expect(words()).toBe(`查知识库 · q${calls.length - 1}`);
        draw(calls, "assistant", false);
        expect(words()).toBe("查了知识库");
      });

      it("on an Agent's page a call that has lasted, with its own time, else the kind of work it is at and the wait so far, words and clock always together", () => {
        const test = running("t1", "Bash", { command: "npm test" }, 45);
        draw([test]);
        expect([words(), clock()]).toEqual(["npm test", "15s"]);
        pass(3000);
        draw([ended(test, 63)]);
        expect([words(), clock()]).toEqual(["npm test", "18s"]); // it ended: its own time stands, and no wait is counted beside its name
        pass(0);
        expect([words(), clock()]).toEqual(["运行了命令", "1m 3s"]);
        // quick calls are not named, a burst of them neither
        const quick = [1, 2, 3, 4, 5].map((n) => ended(running(`q${n}`, "Read", { file_path: `/w/${n}.ts` }, 63 + n), 63.5 + n));
        quick.forEach((_, i) => { draw([ended(test, 63), ...quick.slice(0, i + 1)]); pass(900); expect(words()).toMatch(/^(运行了命令|查看了文件)$/); });
        expect(words()).toBe("查看了文件");
        // one that goes on is, once it has run for a second and the kind said before it has stood for two
        const build = running("t2", "Bash", { command: "npm run build" }, 67.5);
        draw([ended(test, 63), ...quick, build]);
        pass(900);
        expect(words()).toMatch(/^(运行了命令|查看了文件)$/);
        let waited = 900;
        for (; words() !== "npm run build" && waited < 3000; waited += 100) pass(100);
        expect([words(), waited <= 2900, clock()]).toEqual(["npm run build", true, `${Math.floor(waited / 1000)}s`]);
        // it ends right after it was named: its words and its time stand for two seconds and give way together
        draw([ended(test, 63), ...quick, ended(build, 70.5)]);
        pass(1900);
        expect([words(), clock()]).toEqual(["npm run build", "3s"]);
        pass(100);
        expect([words(), clock()]).toEqual(["运行了命令", expect.stringMatching(/^1m 1\ds$/)]);
      });

      it("finished, a stretch of one command says which on an Agent's page, with that call's own time; in Main, or with a second call, the kinds of work", () => {
        const test = ended(running("t1", "Bash", { command: "cd /w/app && API_KEY=s3cr3t npm test -- --token s3cr3t 2>&1 | tail -5" }, 45), 63);
        const finished = (steps: Step[], style: WorkLineStyle) => {
          act(() => root.render(inChat(style, <WorkGroup g={{ ...group(steps, false), ms: 75_000 }} p={props} />)));
          return [words(), host.querySelector("[data-work-duration]")?.textContent];
        };
        expect(finished([test], "agents")).toEqual(["npm test", "18s"]);
        expect(host.innerHTML).not.toContain("s3cr3t");
        expect(host.querySelector("button")?.title).toBe("npm test · 1 次工具调用");
        expect(host.querySelector("[data-work-heading]")?.className).toContain("truncate");
        expect(finished([test], "assistant")).toEqual(["运行了命令", "1m 15s"]);
        expect(finished([test, ended(running("t2", "Bash", { command: "npm run build" }, 64), 70)], "agents")).toEqual(["运行了命令", "1m 15s"]);
        expect(finished([ended(running("t3", "Bash", { command: '"$TOOL" run' }, 45), 63)], "agents")).toEqual(["运行了命令", "1m 15s"]);
      });

      it("in Main an Agent or a task by its title, a command by its kind only, and the wait so far on the clock", () => {
        upsertSession({ machine_id: "m2", session_id: "worker-1", title: "修复导出", cwd: "/demo", state: "working", status: "working" } as Session);
        draw([read("t1", "worker-1", 55)], "assistant");
        expect([words(), clock()]).toEqual(["读 Agent 对话 · 修复导出", "1m"]);
        for (const [name, input] of [["Bash", { command: "cat /etc/hosts" }], ["mcp__persona__machine_exec", { machine: "m2", command: "uptime" }]] as const) {
          act(() => root.render(null));
          draw([running("c", name, input, 55)], "assistant");
          expect(words()).toBe("运行了命令");
        }
      });

      it("drawn before the title is known, the line and the row in it get it when it comes, and never show the id", () => {
        const id = "0123abcd-0000-4000-8000-000000000000";
        draw([ended(read("t1", id, 55), 56)], "assistant");
        act(() => host.querySelector<HTMLButtonElement>("[data-work-group] > button")!.click());
        const row = () => host.querySelector("[data-row-words]")?.textContent;
        expect([words(), row()]).toEqual(["读 Agent 对话", "读 Agent 对话"]);
        expect(host.querySelector("[data-work-group] > button")!.outerHTML).not.toContain(id);
        act(() => { upsertSession({ machine_id: "m2", session_id: id, title: "修复导出", cwd: "/demo", state: "working", status: "working" } as Session); vi.advanceTimersByTime(50); });
        expect([words(), row()]).toEqual(["读 Agent 对话 · 修复导出", "读 Agent 对话 · 修复导出"]);
      });

      it("an archived Agent keeps the title its task has for it", () => {
        Object.assign(getState(), { todos: [{ id: "todo_1", title: "导出", agents: [{ machine_id: "m2", session_id: "worker-9", title: "修复导出" }] }] });
        draw([read("t1", "worker-9", 55)], "assistant");
        expect(words()).toBe("读 Agent 对话 · 修复导出");
      });

      it("while the model's service is asked again it says that in plain words, and goes back to the work", () => {
        upsertSession({ machine_id: "m", session_id: "s", title: "s", cwd: "/demo", state: "working", status: "working" } as Session);
        const status = (error?: string) => act(() => receiveLive({ machine_id: "m", session_id: "s", live: { verb: "Frosting", ...(error ? { retry_error: error, retry_attempt: 2, retry_max: 10 } : {}) } }));
        draw([running("t1", "Bash", { command: "npm test" }, 45)]);
        status('API Error: 529 {"type":"error","error":{"type":"overloaded_error"}}');
        expect(words()).toMatch(/^正在重试（2\/10）· .+…$/);
        expect(host.innerHTML).not.toMatch(/API Error|overloaded_error|529/);
        status();
        expect(words()).toBe("npm test");
        act(() => root.render(<WorkPending mid="m" sid="s" since={Date.now()} />));
        status("Overloaded");
        expect(host.querySelector("[data-turn-phase-label]")?.textContent).toMatch(/^正在重试（2\/10）/);
        act(() => clearLive("m", "s"));
      });

      it("before any call it says that it goes on, to everyone", () => {
        act(() => root.render(<WorkPending mid="m" sid="s" since={Date.now()} />));
        expect(host.querySelector("[data-turn-phase-label]")?.textContent).toBe("进行中");
      });
    });

    it("with a subagent running, the live lines name it and never say Generating", () => {
      const subagents = [{ id: "a", session_id: "s@a", running: true, description: "Run the regressions", steps: 23 }];
      const session: Session = { machine_id: "m", session_id: "s", title: "s", cwd: "/demo", state: "working", status: "working", subagents, facets: { turn_phase: "responding" } };
      const host = document.createElement("div");
      const root = createRoot(host);
      const draw = (listed: boolean) => act(() => {
        upsertSession({ ...session, ...(listed ? { background: [{ id: "a", kind: "agent" }] } : {}) });
        root.render(<>
          <WorkGroup g={group([tool("a1", "Agent", { description: "Run the regressions" }, false)], true)} p={props} />
          <WorkPending mid="m" sid="s" />
        </>);
      });
      const words = "1 个子 Agent · Run the regressions · 23 步";
      try {
        draw(false);
        expect(host.querySelector("[data-work-heading]")?.textContent).toBe(words);
        expect(host.querySelector("[data-turn-phase-label]")?.textContent).toBe(words);
        expect(host.textContent).not.toContain("正在生成");
        // listed in the Background tasks panel or not, the line is one control that opens its steps
        const line = () => [...host.querySelector("[data-work-group]")!.querySelectorAll("button")];
        for (const listed of [false, true]) {
          draw(listed);
          expect(line().map((button) => button.getAttribute("aria-expanded"))).toEqual(["false"]);
          expect(line()[0].querySelectorAll(":scope > svg")).toHaveLength(1);
        }
        expect(host.querySelector("[data-work-pending] button")).not.toBeNull();
      } finally {
        act(() => root.unmount());
        reset();
      }
    });

    it("done: the mark of what it did first, what it did by kind and how long it worked, folded", () => {
      const html = renderToStaticMarkup(<WorkGroup g={{ ...group([tool("t1", "Bash", { command: "ls" }), tool("t2", "Edit", { file_path: "/a.ts" })], false), ms: 513_000 }} p={props} />);
      expect(html).toContain('title="运行了命令和修改了文件 · 2 次工具调用"');
      expect(html).toContain('data-work-state="done"');
      expect(html).toContain('data-work-lead="run"');
      expect(html).toMatch(/<span data-work-heading="true" class="min-w-0 [^"]*truncate"><span[^>]*>运行了命令和修改了文件<\/span><\/span>/);
      expect(html).toMatch(/data-work-duration="true" class="[^"]*tabular-nums">8m 33s</);
      expect(html).not.toMatch(/a\.ts|读取|编辑|最后一步|已工作/);
      expect(html).not.toContain("data-work-elapsed");
      expect(renderToStaticMarkup(<WorkGroup g={group([tool("t1", "Edit", { file_path: "/a.ts" })], false)} p={props} />)).not.toContain("data-work-duration");
      expect(html).toContain('aria-expanded="false"');
      expect(html).not.toContain("data-live-preview");
    });

    it("every nonempty live group can be manually opened and never previews tools", () => {
      const five = [1, 2, 3, 4, 5].map((n) => tool(`t${n}`, "Bash", { command: `echo ${n}` }));
      expect(renderToStaticMarkup(<WorkGroup g={group(five, true)} p={props} />)).not.toMatch(/<button[^>]*disabled=""/);
      const six = [...five, tool("t6", "Bash", { command: "echo 6" })];
      const html = renderToStaticMarkup(<WorkGroup g={group(six, true)} p={props} />);
      expect(html).not.toMatch(/^<div[^>]*><button[^>]*disabled/);
      expect(html).not.toContain("echo 1");
      expect(html).not.toContain("echo 6");
    });

    it("uses a compact borderless trigger with zero hover background fill; live, only a spinner says it works (no frame)", () => {
      const doneHtml = renderToStaticMarkup(<WorkGroup g={group([tool("t1", "Bash", { command: "ls" })], false)} p={props} />);
      expect(doneHtml).toContain("inline-flex");
      expect(doneHtml).not.toContain("hover:bg-tool-hover");

      const liveHtml = renderToStaticMarkup(<WorkGroup g={group([tool("t1", "Bash", { command: "ls" }, false)], true)} p={props} />);
      expect(liveHtml).toContain("data-spinner=");
      expect(liveHtml).not.toMatch(/laser|work-live-head/);
      expect(liveHtml).not.toContain("hover:bg-tool-hover");
    });
  });

  describe("ActionRow", () => {
    it("a command is its own line, no verb, its description the title (Codex's row)", () => {
      const p = presentAction(use("t1", "Bash", { command: "npm test", description: "跑单测" }));
      expect(p).toEqual({ param: { text: "npm test", title: "跑单测" } });
      const html = renderToStaticMarkup(<ActionRow step={tool("t1", "Bash", { command: "npm test", description: "跑单测" })} mid="m" sid="s" />);
      expect(html).toContain("py-[3px]");
      expect(html).toContain("rounded-[8px]");
      expect(html).toMatch(/data-row-words="true"[^>]*>npm test</);
      expect(html).not.toContain("运行命令");
    });

    it("one without: 运行命令 and the command on a quieter line under it", () => {
      const html = renderToStaticMarkup(<ActionRow step={tool("t1", "Bash", { command: "git status --short" })} mid="m" sid="s" />);
      expect(html).toContain(">git status --short<");
      expect(html).not.toContain("pl-[30px]");
    });

    it("a file is its name only, in mono on the verb's line, no chip around it; a long subject is cut by the row, not in its words", () => {
      const html = renderToStaticMarkup(<ActionRow step={tool("t1", "Read", { file_path: "/Users/me/code/app/src/views/Home.tsx" })} mid="m" sid="s" />);
      expect(html).toMatch(/data-row-words="true"[^>]*>读取 <span data-file-chip="true" class="font-mono[^"]*">Home.tsx<\/span><\/span>/);
      expect(html).not.toMatch(/data-file-chip="true" class="[^"]*\b(bg-|rounded|border)/);
      expect(html).not.toContain(">/Users/me/code/app/src/views/Home.tsx<");
      expect(presentAction(use("g", "Grep", { pattern: "y".repeat(100) })).param!.text).toBe("y".repeat(100));
      expect(presentAction(use("g", "Grep", { pattern: "y".repeat(100_000) })).param!.text).toHaveLength(200);
    });

    it("a replacement facet reads Update plan with progress; a delta is not a checklist snapshot", () => {
      const whole = tool("p1", "TodoWrite", { todos: [] });
      whole.result = { ...whole.result!, facets: { plan: { mode: "replace", entries: [
        { id: "1", title: "读", status: "completed" }, { id: "2", title: "写", status: "in_progress" }, { id: "3", title: "测", status: "pending" }, { id: "4", title: "弃", status: "cancelled" },
      ] } } };
      expect(planUpdate(whole)).toEqual({ verb: "更新计划", param: { text: "1/3", title: "读\n写\n测" } });
      expect(renderToStaticMarkup(<ActionRow step={whole} mid="m" sid="s" />)).toMatch(/data-row-words="true"[^>]*>更新计划 1\/3</);
      const one = tool("p2", "TaskUpdate", { taskId: "2", status: "completed" });
      one.result = { ...one.result!, facets: { plan: { mode: "merge", entries: [{ id: "2", title: "写", status: "completed" }] } } };
      expect(planUpdate(one)).toBeUndefined();
      expect(planUpdate(tool("p3", "Bash", { command: "ls" }))).toBeUndefined();
      const read = tool("p4", "TaskList", {});
      expect(planUpdate(read)).toBeUndefined();
      expect(presentAction(read.use).verb).toBe("看待办列表");
      // a list refused changed nothing: it says what it tried, with no progress of its own
      const refused = tool("p5", "TodoWrite", { todos: [] });
      refused.result = { ...refused.result!, facets: whole.result!.facets, outcome: { status: "denied" } };
      expect(planUpdate(refused)).toEqual({ verb: "更新计划" });
    });

    it("verbs follow cindy's table", () => {
      const verb = (name: string, input: Record<string, unknown> = {}) => presentAction(use("v", name, input)).verb;
      expect([verb("Edit", { file_path: "/a" }), verb("Write", { file_path: "/a" }), verb("Grep", { pattern: "x" }), verb("WebFetch", { url: "u" }), verb("mcp__github__create_issue")]).toEqual(["编辑", "创建", "搜索", "访问", "调用"]);
      expect(presentAction(use("v", "mcp__github__create_issue", {})).param!.text).toBe("GitHub · Create issue");
      expect(presentAction(use("v", "mcp__github__create_issue", { title: "Crash" })).param!.text).toBe("GitHub · Create issue · Crash");
      expect(presentAction(use("v", "mcp__persona__unknown_tool", {})).param).toEqual({ text: "Persona · unknown tool", title: "mcp__persona__unknown_tool" });
    });

    it("Claude Code's newer tools say what they did, then what about (#2986)", () => {
      expect(presentAction(use("n", "ListAgents", {}))).toEqual({ verb: "看 Agent 列表" });
      expect(presentAction(use("n", "Monitor", { command: "tail -f x", description: "errors in x" })).verb).toBe("监视");
      expect(presentAction(use("n", "PowerShell", { command: "Get-ChildItem" }))).toEqual({ param: { text: "Get-ChildItem", title: "Get-ChildItem" } });
      expect(inlineInput(use("n", "Monitor", { command: "tail -f x", description: "d" }))).toBe("tail -f x");
    });

    it("a tool named like one of Object's methods reads as any other unknown tool", () => {
      expect(presentAction(use("n", "constructor", {}))).toEqual({ verb: "调用", param: { text: "constructor", title: undefined } });
      expect(presentAction(use("n", "hasOwnProperty", { title: "T" })).param!.text).toBe("hasOwnProperty · T");
      expect(presentAction(use("n", "mcp__foundry__constructor_args", {})).param!.text).toBe("Foundry · Constructor args");
    });

    it("any other call opens to its arguments as key: value lines, not JSON", () => {
      expect(argumentLines({ repo: "persona", title: "Crash", labels: ["bug", "ios"], meta: { a: 1 }, blank: " ", none: [] })).toBe(
        "title: Crash\nlabels: bug, ios\nmeta: {\"a\":1}\nrepo: persona",
      );
      expect(inlineInput(use("n", "mcp__github__create_issue", { title: "Crash", body: "Steps" }))).toBe("title: Crash\nbody: Steps");
      const deep: unknown = JSON.parse('{"nested":'.repeat(9000) + "null" + "}".repeat(9000));
      expect(argumentLines({ title: "Example", metadata: deep })).toBe("title: Example\nmetadata: 无法显示此输入。");
    });

    it("Persona's own tools read as their verb, then what they were about", () => {
      expect(presentAction(use("p", "mcp__persona__agent_read", {}))).toEqual({ verb: "读 Agent 对话" });
      expect(presentAction(use("p", "mcp__persona__task_review", { todo_id: "todo_1", accept: "ok" }), undefined, "修复导出")).toEqual({ verb: "审任务", param: { text: "· 修复导出", title: "修复导出" } });
      expect(presentAction(use("p", "mcp__persona__machine_exec", { machine: "m2", command: "uptime" })).param!.text).toBe("uptime");
      expect(presentAction(use("p", "mcp__persona__persona_call", { name: "todo_get", arguments: { id: "todo_1" } }))).toEqual({ verb: "看任务" });
      expect(presentAction(use("p", "mcp__persona__report_to_supervisor", { kind: "progress", text: "基线已跑通" })).param!.text).toBe("· 基线已跑通");
      expect(presentAction(use("p", "mcp__persona__phone_contacts_search", { query: "Alice" }))).toEqual({ verb: "iPhone", param: { text: "contacts search · Alice", title: "mcp__persona__phone_contacts_search" } });
      expect(presentAction(use("p", "mcp__github__create_issue", {})).verb).toBe("调用");
    });

    it("reads the same whichever agent called it; another server's tool also by the agent's own summary", () => {
      const facet = (name: string, title?: string) => ({ tool: { kind: "mcp", name, ...(title ? { title } : {}), mcp: { server: "persona", tool: name.split("__")[2] } } });
      const claude = use("p", "mcp__persona__a2a_send", { session_id: "agy-55d630d4", text: "Ready" });
      const agy = { ...use("p", "mcp__persona__a2a_send", { session_id: "agy-55d630d4", toolSummary: "Send the review to agy-55d630d4" }), facets: facet("mcp__persona__a2a_send", "Send the review to agy-55d630d4") };
      // the summary an agent sends with a call of Persona's tools is in its own words, ids and all: the title says it better
      expect(presentAction({ ...claude, facets: facet("mcp__persona__a2a_send") })).toEqual({ verb: "给 Agent 发消息" });
      expect(presentAction(agy, undefined, "复查")).toEqual({ verb: "给 Agent 发消息", param: { text: "· 复查", title: "复查" } });
      // Antigravity's doubled A2A name reads as the tool it is
      const doubled = { ...use("p", "mcp__persona__a2a_a2a_sessions", { toolSummary: "List sessions" }), facets: facet("mcp__persona__a2a_a2a_sessions", "List sessions") };
      expect(presentAction(doubled)).toEqual({ verb: "看 Agent 列表" });
      const other = { ...use("g", "mcp__github__search_issues", { query: "wraps" }), facets: { tool: { kind: "mcp", name: "mcp__github__search_issues", title: "Find the wrapping report" } } };
      expect(presentAction(other).param!.text).toBe("GitHub · Search issues · Find the wrapping report");
      // older pi and omp transcripts name Persona's tools bare, without a kind: the same words and mark as everyone else's
      const omp = use("p", "a2a_send", { session_id: "agy-55d630d4", text: "Ready" });
      expect(presentAction(omp)).toEqual({ verb: "给 Agent 发消息" });
      expect(toolKindIcon(omp)).toBe("tool");
      expect(presentAction(use("x", "unrelated_tool", {})).verb).toBe("调用");
    });

    it("marks each call by its kind, whichever agent's name or shape it came in", () => {
      const facets = (kind: string, name: string) => ({ tool: { kind, name } });
      expect(toolKindIcon({ ...use("c", "Bash", { command: "ls" }), facets: facets("execute", "Bash") })).toBe("terminal");
      expect(toolKindIcon(use("x", "Bash", { command: "ls" }))).toBe("terminal"); // a Codex call from before kinds were sent
      expect(toolKindIcon({ ...use("a", "Read", { file_path: "/a.ts" }), facets: facets("read", "Read") })).toBe("read");
      expect(toolKindIcon({ ...use("t", "Glob", { pattern: "*.ts" }), facets: facets("search", "Glob") })).toBe("search");
      expect(toolKindIcon({ ...use("e", "Edit", { file_path: "/a.ts" }), facets: facets("edit", "Edit") })).toBe("pencil");
      expect(toolKindIcon({ ...use("m", "mcp__persona__a2a_read", {}), facets: facets("mcp", "mcp__persona__a2a_read") })).toBe("agent");
      expect(toolKindIcon({ ...use("m", "mcp__github__create_issue", {}), facets: facets("mcp", "mcp__github__create_issue") })).toBe("plug");
      expect(toolKindIcon({ ...use("n", "Novel", {}), facets: facets("teleport", "Novel") })).toBe("tool");
    });

    it("an edit shows its +N -N from a line diff (cindy's ASCII minus); a running call a spinner in its 16 px slot", () => {
      const edit = tool("e1", "Edit", { file_path: "/a.ts", old_string: "a\nb\nc", new_string: "a\nB\nc\nd" });
      expect(diffStats(editDiffs(edit.use)!)).toEqual({ add: 2, del: 1 });
      const html = renderToStaticMarkup(<ActionRow step={edit} mid="m" sid="s" />);
      expect(html).toContain(">+2<");
      expect(html).toContain(">-1<");
      expect(renderToStaticMarkup(<ActionRow step={tool("r", "Bash", { command: "sleep 9" }, false)} running mid="m" sid="s" />)).toMatch(/h-\[18px\] w-4[^>]*><span[^>]*animation:spin/);
    });

    it("lineDiff keeps what did not change and pairs what did", () => {
      const sign = (l: { kind: string; text: string }) => ({ same: " ", del: "-", add: "+" })[l.kind] + l.text;
      expect(lineDiff("a\nb\nc", "a\nx\nc").map(sign)).toEqual([" a", "-b", "+x", " c"]);
      expect(lineDiff("", "n1\nn2").map((l) => l.kind)).toEqual(["add", "add"]);
      expect(lineDiff("o", "").map((l) => l.kind)).toEqual(["del"]);
    });

    it("a long diff draws its first lines only, cut inside the change they end in", () => {
      const lines = (n: number) => lineDiff("", Array.from({ length: n }, (_, i) => `l${i}`).join("\n"));
      const short = [lines(10), lines(30)];
      expect(foldDiffs(short, 40)).toEqual({ shown: short, hidden: 0 });
      const { shown, hidden } = foldDiffs([lines(25), lines(25), lines(5)], 40);
      expect(shown.map((d) => d.length)).toEqual([25, 15]);
      expect(hidden).toBe(15);
      const html = renderToStaticMarkup(<DiffBlocks diffs={[lines(5_000)]} />);
      expect(html.match(/data-diff-line/g)).toHaveLength(DIFF_FOLD_LINES);
      expect(html).toContain("显示全部 5000 行");
    });

    it("is a finger tall on a touch screen, in the chat's secondary size (#1996)", () => {
      const html = renderToStaticMarkup(<ActionRow step={tool("t1", "Grep", { pattern: "x" })} mid="m" sid="s" />);
      expect(html).toContain("[@media(pointer:coarse)]:min-h-10");
      expect(html).toContain("text-[length:var(--chat-secondary)]");
    });

    it("shows a real multi-second span as a quiet suffix, and nothing for a sub-second or unfinished call (#8163)", () => {
      const span = (id: string, startS: number, endS?: number): ToolStep => {
        const u = use(id, "Bash", { command: "npm test" }, startS);
        const r = endS === undefined ? undefined : res(id, "ok", endS);
        return { kind: "tool", id: u.id, use: u, ...(r ? { result: r } : {}), images: [] };
      };
      const done = renderToStaticMarkup(<ActionRow step={span("t1", 0, 30)} mid="m" sid="s" />);
      expect(done).toContain('data-tool-duration');
      expect(done).toMatch(/data-tool-duration[^>]*>30s</);
      // tabular and quiet
      expect(done).toContain("font-mono text-label text-tool-ink tabular-nums");
      expect(renderToStaticMarkup(<ActionRow step={span("t2", 0, 0.4)} mid="m" sid="s" />)).not.toContain("data-tool-duration");
      expect(renderToStaticMarkup(<ActionRow step={span("t3", 0)} running mid="m" sid="s" />)).not.toContain("data-tool-duration");
    });

    it("has zero hover background highlight, no frame while running (its spinner says it), and nothing plays as it ends", () => {
      const host = document.createElement("div");
      document.body.append(host);
      const root = createRoot(host);
      const runStep = tool("laser1", "Bash", { command: "npm test" }, false);
      const doneStep = tool("laser1", "Bash", { command: "npm test" }, true);
      try {
        act(() => root.render(<ActionRow step={runStep} running mid="m" sid="s" />));
        const row = host.querySelector<HTMLElement>("[data-action-row]")!;
        const btn = host.querySelector<HTMLButtonElement>("[data-action-row] > button")!;
        expect(row.dataset.running).toBe("true");
        expect(row.className).not.toContain("laser");
        expect(row.querySelector("[data-spinner]")).not.toBeNull();
        expect(btn.className).not.toContain("hover:bg-tool-hover");
        expect(host.innerHTML).not.toContain("group-hover:bg-hover-2");
        // its spinner stands before the counts and the time, so nothing after it moves as it goes
        const mark = row.querySelector('[role="img"]')!;
        expect(mark.parentElement!.firstElementChild).toBe(mark);

        const still = row.className;
        act(() => root.render(<ActionRow step={doneStep} running={false} mid="m" sid="s" />));
        expect(row.dataset.running).toBeUndefined();
        expect(row.className).toBe(still);
        expect(row.querySelector("[data-spinner]")).toBeNull();
        expect(row.querySelector('[role="img"]')!.classList).toContain("sr-only");
      } finally {
        act(() => root.unmount());
        host.remove();
      }
    });

    it("expands command detail smoothly via Disclosure while keeping button as direct child", () => {
      forgetExpanded();
      const host = document.createElement("div");
      document.body.append(host);
      const root = createRoot(host);
      const cmd = tool("disc1", "Bash", { command: "echo hi" }, true);
      try {
        act(() => root.render(<ActionRow step={cmd} mid="m" sid="s" />));
        const btn = host.querySelector<HTMLButtonElement>("[data-action-row] > button")!;
        expect(btn).not.toBeNull();
        expect(btn.getAttribute("aria-expanded")).toBe("false");
        expect(host.querySelector("[data-inline-detail]")).toBeNull();

        act(() => btn.click());
        expect(btn.getAttribute("aria-expanded")).toBe("true");
        const detail = host.querySelector<HTMLElement>("[data-inline-detail]");
        expect(detail).not.toBeNull();
        expect(detail?.textContent).toContain("echo hi");

        act(() => btn.click());
        expect(btn.getAttribute("aria-expanded")).toBe("false");
      } finally {
        act(() => root.unmount());
        host.remove();
        forgetExpanded();
      }
    });
  });

  describe("thought rows (cindy's ThinkingActivityRow, #5155)", () => {
    const thought = (text: string): Item => ({ id: "th#1", seq: 1, role: "assistant", kind: "thinking", text });

    it("a thought without words is no row at all", () => {
      expect(renderToStaticMarkup(<ThinkingRow item={thought("")} />)).toBe("");
      expect(renderToStaticMarkup(<ThinkingRow item={thought("  \n ")} />)).toBe("");
    });

    it("one with words is one row: the sparkle in the 16 px slot, its words italic on one line, the whole as its title", () => {
      const html = renderToStaticMarkup(<ThinkingRow item={thought("先看测试，  再看实现")} />);
      expect(html).toContain('data-thinking="words"');
      expect(html).toMatch(/h-\[18px\] w-4[^>]*><svg/);
      expect(html).toMatch(/class="[^"]*truncate[^"]*"[^>]*>先看测试， 再看实现</);
      expect(html).toContain('title="先看测试， 再看实现"');
      expect(html).toContain("text-thinking-ink italic");
      expect(html).toContain("text-[length:var(--chat-secondary)]");
      // the tool rows' chrome on the stretch's rail: borderless radius, the rail's padding, zero hover box, and chevron slot
      expect(html).toContain("rounded-[8px]");
      expect(html).toContain("px-1.5");
      expect(html).toContain("size-[18px]");
      expect(html).not.toContain("hover:bg-tool-hover");
      expect(html).not.toContain("group-hover:bg-hover-2");
      // it fits: nothing to open (measured once drawn), so no chevron and no toggle
      expect(html).not.toContain('role="button"');
      expect(html).not.toContain("aria-expanded");
      expect(html).toContain("cursor-default");
    });

    it("a thought with a line break opens in place", () => {
      const html = renderToStaticMarkup(<ThinkingRow item={thought("先看测试\n再看实现")} />);
      expect(html).toContain('aria-expanded="false"');
      // a div with the button role, not a <button>: opened, its words can be selected
      expect(html).toMatch(/<div role="button" tabindex="0" aria-expanded="false"/);
      expect(html).not.toContain("<button");
      expect(html).toContain(">先看测试 再看实现<");
    });

    it("reads **strong** and backtick code as cindy does, on the row and opened, and nothing else", () => {
      const html = renderToStaticMarkup(<ThinkingRow item={thought("**Inspecting files** with `git status` and [docs](https://example.com)")} />);
      expect(html).toMatch(/<span class="font-medium" data-thinking-markup="strong">Inspecting files<\/span>/);
      expect(html).toMatch(/<code class="font-mono not-italic" data-thinking-markup="code">git status<\/code>/);
      expect(html).not.toContain("**");
      expect(html).not.toContain("<a ");
      expect(html).toContain("[docs](https://example.com)");
      // the hover text is the words without the markers
      expect(html).toContain('title="Inspecting files with git status and [docs](https://example.com)"');
    });

    it("live: Thinking with unified circular spinner and a clock, a line on the rail with no frame", () => {
      const html = renderToStaticMarkup(<LiveThinking />);
      expect(html).toContain(">正在思考<");
      expect(html).toContain('data-spinner=""');
      expect(html).not.toContain("laser");
      expect(html).toContain("px-1.5");
      expect(html).not.toContain("size-1 rounded-full");
      expect(html).toMatch(/tabular-nums">1s</);
    });
  });

  describe("the user's bubble and the answer", () => {
    const msg = (text: string) => ({ id: "u#0", text, images: [], contexts: [] });

    it("links a picked session in its sentence and keeps a deliberate detached context", () => {
      const message = {
        ...msg("See @Review today"),
        contexts: [
          { kind: "context", title: "Review metadata", url: "persona://session/m/review", text: "Other session", attrs: { inline_label: "@Review", inline_start: "4" } },
          { kind: "context", title: "Manual attachment", text: "Attached excerpt" },
        ],
      };
      const html = renderToStaticMarkup(<UserBubble msg={message} mid="m" sid="s" pending />);
      expect(html).toMatch(/See <a href="\/s\/m\/review" data-session-mention="true"[^>]*>@Review<\/a> today/);
      expect(html).not.toContain("Review metadata");
      expect(html).toContain("Manual attachment");
    });

    it("on the right, fits its column up to 488 wide, 16 px corners", () => {
      const html = renderToStaticMarkup(<UserBubble msg={msg("你好")} mid="m" sid="s" />);
      expect(html).toContain("ml-auto");
      expect(html).toContain("max-w-[min(100%,488px)]");
      expect(html).toContain("rounded-[16px]");
      expect(html).not.toContain("展开");
      expect(html).not.toContain("data-fold-scroll");
    });

    it("past 14 lines it folds to 10 that scroll inside, faded at the bottom, with 展开", () => {
      const long = Array.from({ length: 20 }, (_, i) => `第 ${i} 行`).join("\n");
      expect(bubbleLines(long)).toBe(20);
      const html = renderToStaticMarkup(<UserBubble msg={msg(long)} mid="m" sid="s" />);
      expect(html).toContain("max-h-[10lh] overflow-y-auto");
      expect(html).toContain("data-fold-scroll");
      expect(html).toContain("mask-image:linear-gradient(180deg");
      expect(html).not.toContain("line-clamp");
      expect(html).not.toContain("overscroll");
      // the fade is on the words, not the bubble behind them
      expect(html).toMatch(/bg-user-bubble[^>]*>\s*<div[^>]*data-fold-scroll/);
      expect(html).toContain(">展开<");
      expect(bubbleLines("x".repeat(31))).toBe(2);
    });

    it("past 14 lines it folds while it is still being sent too, dimmed (#1996)", () => {
      const long = Array.from({ length: 20 }, (_, i) => `第 ${i} 行`).join("\n");
      const html = renderToStaticMarkup(<UserBubble msg={msg(long)} mid="m" sid="s" pending />);
      expect(html).toContain("max-h-[10lh] overflow-y-auto");
      expect(html).toContain(">展开<");
      expect(html).toContain("opacity-60");
      // Sending is the chat's status line under the last message (ChatView), not a second line under the bubble
      expect(html).not.toContain(">发送中…<");
    });

    it("keeps a small sender inset on phones and a wider inset on desktop", () => {
      expect(renderToStaticMarkup(<UserBubble msg={msg("你好")} mid="m" sid="s" />)).toContain("pl-4 sm:pl-8");
    });

    it("a streaming answer has the message menu too, at the chat's body size (#1996)", () => {
      const html = renderToStaticMarkup(<Answer streaming="写到一半" mid="m" sid="s" />);
      expect(html).toContain("group/msg");
      expect(html).toContain('data-answer="streaming"');
      expect(html).toContain("[&amp;_.prose-j]:text-[length:var(--chat-body)]!");
    });

    it("an exchange: the answer without a bubble at 15 / 1.6, the work before it one folded row in words", () => {
      const user: Item = { id: "u1#0", seq: 1, role: "user", kind: "text", text: "看一下", ts: at(0) };
      const seg = { id: "s", user: { id: "u1#0", text: "看一下", images: [], contexts: [], ts: at(0) }, steps: [tool("t2", "Read", { file_path: "/a.ts" })], answer: { id: "a3#0", seq: 3, role: "assistant", kind: "text", text: "看完了。", ts: at(9) } as Item, tools: 1, thoughts: 0, replies: 0, folds: [], start: user.ts };
      const html = renderToStaticMarkup(<SegmentView seg={seg} live={false} mid="m" sid="s" expandFold={async () => {}} />);
      expect(html).toContain("[&amp;_.prose-j]:text-[length:var(--chat-body)]!");
      expect(html).toContain(">查看了文件<");
      expect(html).not.toContain("已工作");
      expect(html.indexOf("查看了文件")).toBeLessThan(html.indexOf("看完了。"));
    });

    it("live words come after the work with nothing under them; before anything comes, the spinner alone", () => {
      const user: Item = { id: "u1#0", seq: 1, role: "user", kind: "text", text: "跑一遍测试", ts: at(0) };
      const seg = { id: "s", user: { id: "u1#0", text: "跑一遍测试", images: [], contexts: [], ts: at(0) }, steps: [], tools: 0, thoughts: 0, replies: 0, folds: [], start: user.ts };
      const live = renderToStaticMarkup(<SegmentView seg={seg} live mid="m" sid="s" streaming="接下来跑一遍单元测试。" expandFold={async () => {}} />);
      expect(live).toContain('data-answer="streaming"');
      expect(live).not.toContain("data-work-group");
      // nothing yet: one live line, the spinner without words, and never "Working…"
      const waiting = renderToStaticMarkup(<SegmentView seg={seg} live mid="m" sid="s" expandFold={async () => {}} />);
      expect(waiting.match(/data-work-group="live"/g)).toHaveLength(1);
      expect(waiting).toContain("data-work-pending");
      expect(waiting).not.toContain("bg-clip-text");
      for (const html of [live, waiting]) expect(html).not.toContain("正在工作");
    });
  });
});

describe("actions", () => {
  isolateBlock();

  const tool = (id: string, name: string, input = {}): ToolStep => ({ kind: "tool", id, use: { id, seq: 1, role: "assistant", kind: "tool_use", tool_name: name, tool_use_id: id, tool_input: input }, images: [] });

  const group = (id: string, tools: ToolStep[], live = false): WorkGroupNode => ({ kind: "group", id, live, children: tools.map(step => ({ kind: "step", step })) });

  it("headers say what ran by kind, once each, whichever agent's tools they were", () => {
    const g = group("g", [tool("1", "Bash"), tool("2", "Read", { file_path: "src/example.ts" }), tool("3", "exec_command"), tool("4", "mcp__persona__agent_send"), tool("5", "CustomTool")]);
    expect(groupHeading(g)).toBe("运行了命令、查看了文件和用了工具");
    expect(groupHeading({ ...g, live: true })).toBe(groupHeading(g)); // its spinner says it is at it
    // nothing it can name: it is work, never "Working…" (the spinner alone says it is at it)
    expect(groupHeading(group("g", [], true))).toBe("工作过程");
  });

  it("command rows lead with the full command (including argv), search rows retain the query and target", () => {
    expect(presentAction(tool("1", "exec_command", { command: ["npm", "test"], description: "Run unit checks" }).use)).toEqual({ param: { text: "npm test", title: "Run unit checks" } });
    expect(presentAction(tool("2", "Grep", { pattern: "missing reply", path: "src/example.ts" }).use).param).toEqual({ text: "missing reply · src/example.ts", title: "missing reply · src/example.ts" });
  });

  it("keeps a manually opened live stretch open while it runs and reveals it for a jump", async () => {
    forgetExpanded();
    const host = document.createElement("div"); document.body.append(host);
    const root = createRoot(host);
    const edit = tool("edit", "Edit", { file_path: "src/example.ts", old_string: "old", new_string: "new" });
    const props: WorkProps = { mid: "m", sid: "s", scope: "actions:", expandFold: async () => {} };
    const draw = (live: boolean) => act(() => root.render(<WorkGroup g={group("first", [edit], live)} p={props} />));
    const head = () => host.querySelector<HTMLButtonElement>("[data-work-group] > button")!;
    try {
      draw(true);
      expect(head().getAttribute("aria-expanded")).toBe("false");
      await act(async () => { head().click(); await vi.dynamicImportSettled(); });
      expect(head().getAttribute("aria-expanded")).toBe("true");
      expect(host.querySelectorAll(".border-tool-rail")).toHaveLength(1);
      draw(false);
      expect(head().getAttribute("aria-expanded")).toBe("false");
      act(() => head().click());
      expect(head().getAttribute("aria-expanded")).toBe("true");
      act(() => head().click());
      act(() => openExpanded(["actions:first"]));
      expect(host.querySelector('[data-tool-use="edit"]')).not.toBeNull();
    } finally { act(() => root.unmount()); host.remove(); forgetExpanded(); }
  });

  describe.each([
    ["Claude Edit", "Edit", { file_path: "src/example.ts", old_string: "old", new_string: "new" }, undefined, "+1-1"],
    ["Codex patch", "Edit", { file_path: "src/example.ts", diff: "@@ -1 +1 @@\n-old\n+new" }, undefined, "+1-1"],
    ["Antigravity patch", "Edit", {}, "@@ -1 +1 @@\n-old\n+new", "+8-6"],
    ["Claude write", "Write", { file_path: "src/example.ts", content: "new\nsecond" }, undefined, "+2"],
  ] as const)("%s", (_, name, input, patch, counts) => {
    it.each([false, true])("discloses only the clicked file diff, with live=%s", async (live) => {
      const host = document.createElement("div");
      document.body.append(host);
      const root = createRoot(host);
      const edit = tool("edit", name, input);
      edit.result = { id: "result", seq: 2, kind: "tool_result", role: "user", outcome: {
        status: "ok", duration_ms: 47000, patch,
        ...(patch ? { patch_cut: true, files: [{ path: "src/example.ts", adds: 8, dels: 6 }] } : {}),
      } };
      const other = tool("other", "Edit", { file_path: "src/other.ts", old_string: "first", new_string: "second" });
      const props: WorkProps = { mid: "m", sid: "s", scope: "actions:", expandFold: async () => {} };
      try {
        act(() => root.render(<WorkGroup g={group("edits", [edit, other], live)} p={props} />));
        const header = host.querySelector<HTMLButtonElement>("[data-work-group] > button")!;
        await act(async () => { header.click(); await vi.dynamicImportSettled(); });
        const row = host.querySelector<HTMLButtonElement>('[data-tool-use="edit"] > button')!;
        expect(row.getAttribute("aria-expanded")).toBe("false");
        expect(row.textContent).toContain("example.ts");
        expect(row.textContent).toContain(counts);
        expect(row.querySelector("[data-tool-duration]")?.textContent).toBe("47s");
        expect(row.querySelectorAll("svg").length).toBeGreaterThan(1);
        expect(host.querySelector("[data-diff-line]")).toBeNull();
        act(() => row.click());
        expect(row.getAttribute("aria-expanded")).toBe("true");
        expect(host.querySelectorAll("[data-inline-edit-diff]")).toHaveLength(1);
        expect(host.querySelector("[data-inline-edit-diff]")?.textContent).toContain("new");
        expect(host.querySelector('[data-tool-use="other"] [data-inline-edit-diff]')).toBeNull();
        act(() => row.click());
        expect(row.getAttribute("aria-expanded")).toBe("false");
        expect(host.querySelector("[data-diff-line]")).toBeNull();
      } finally { act(() => root.unmount()); host.remove(); forgetExpanded(); }
    });
  });

  it("draws an artifact on an unlisted workflow in the rail and its original tool in a trace", async () => {
    const host = document.createElement("div");
    const root = createRoot(host);
    const workflow = tool("example-workflow", "Workflow", { name: "Build notes" });
    workflow.result = {
      id: "result", seq: 2, kind: "tool_result", role: "user", text: "Build notes produced.",
      facets: { artifact: { id: "notes", op: "created", kind: "document", title: "Build notes" } },
    };
    const props: WorkProps = {
      mid: "m", sid: "s", scope: "artifact:", expandFold: async () => {},
    };
    const g = group("workflow-artifact", [workflow]);
    try {
      act(() => openExpanded(["artifact:workflow-artifact"]));
      act(() => root.render(<WorkGroup g={g} p={props} />));
      expect(host.querySelector("[data-artifact-card]")?.textContent).toContain("Build notes");
      expect(host.querySelector('[data-tool-use="example-workflow"]')).toBeNull();

      await act(async () => { root.render(<WorkGroup g={g} p={{ ...props, trace: true }} />); await vi.dynamicImportSettled(); });
      expect(host.querySelector("[data-artifact-card]")).toBeNull();
      expect(host.querySelectorAll('[data-tool-use="example-workflow"]')).toHaveLength(1);
    } finally {
      act(() => root.unmount());
      forgetExpanded();
    }
  });

  it("reveals the subagent report status and the identified child session after opening the rail", async () => {
    const host = document.createElement("div");
    const root = createRoot(host);
    const failed = tool("subagent", "Agent", { description: "Review the example" });
    failed.result = { id: "subagent-result", seq: 1, role: "user", kind: "tool_result", text: "", facets: { subagent: { id: "helper", relation: "spawned", status: "failed" } } };
    const g = group("agent-cards", [failed]);
    g.children.push({ kind: "step", step: { kind: "child_session", id: "child:kid", sid: "kid", seq: 2 } });
    const props: WorkProps = { mid: "m", sid: "s", scope: "actions:", expandFold: async () => {} };
    upsertSession({ machine_id: "m", session_id: "kid", title: "Check the example output", cwd: "/example", state: "idle", status: "idle" });
    try {
      act(() => root.render(<WorkGroup g={g} p={props} />));
      expect(host.querySelector("[data-subagent-card], [data-child-card]")).toBeNull();
      const header = host.querySelector<HTMLButtonElement>("[data-work-group] > button")!;
      await act(async () => { header.click(); await vi.dynamicImportSettled(); });
      expect(host.querySelector('[data-subagent-card="failed"]')?.textContent).toContain("Review the example");
      expect(host.querySelector('[data-child-card="completed"][data-tool-use="child:kid"]')?.textContent).toContain("Check the example output");
    } finally {
      act(() => root.unmount());
      forgetExpanded();
      reset();
    }
  });
});

// One user message, one continuous answer: the words in order, each stretch of work between them one folded row,
// nothing replaced while the agent works, the same on every conversation.
describe("live open", () => {
  isolateBlock();

  const T0 = Date.parse("2026-11-04T10:00:00Z");

  const at = (s: number) => new Date(T0 + s * 1000).toISOString();

  const tool = (n: number, done = true): Step => ({
    kind: "tool", id: `t${n}#0`,
    use: { id: `t${n}#0`, seq: n, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: `c-${n}`, tool_input: { command: `npm run step-${n}` }, ts: at(n) },
    result: done ? { id: `t${n}-r#0`, seq: n, role: "user", kind: "tool_result", tool_use_id: `c-${n}`, text: "ok", ts: at(n + 1) } : undefined,
    images: [],
  });

  const words = (n: number, text: string): Step => {
    const item: Item = { id: `a${n}#0`, seq: n, role: "assistant", kind: "text", text, ts: at(n) };
    return { kind: "text", id: item.id, item };
  };

  const seg = (steps: Step[]): Segment => ({ id: "seg", steps, tools: steps.length, thoughts: 0, replies: 0, folds: [], start: at(0) });

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    forgetExpanded();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => { act(() => root.unmount()); host.remove(); });

  function draw(style: WorkLineStyle, s: Segment, live: boolean, expand: (f: Item) => Promise<void> = async () => {}, streaming?: string) {
    const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "x:", lineStyle: style };
    act(() => root.render(<ChatContext.Provider value={ctx}><SegmentView key={segmentIdentity(s)} seg={s} live={live} mid="m" sid="s" expandFold={expand} streaming={streaming} /></ChatContext.Provider>));
  }

  const headers = () => [...host.querySelectorAll<HTMLButtonElement>("[data-work-group] > button")];

  const header = () => headers()[0];

  const detailText = () => [...host.querySelectorAll("[data-work-detail]")].map((d) => d.textContent ?? "").join("\n");

  const slot = () => host.querySelector("[data-latest-text]");

  const tap = (b = header()) => act(async () => { b.click(); await vi.dynamicImportSettled(); });

  /** What the exchange shows, in order: each paragraph's words and each stretch's row. */
  const blocks = () => [...host.querySelectorAll<HTMLElement>("[data-segment] > [data-words], [data-segment] > [data-work-group]")]
    .map((el) => (el.dataset.workGroup ? `[${el.dataset.workGroup}]` : (el.querySelector("[data-answer]")?.textContent ?? "").trim()));

  const running = [tool(1), words(2, "First progress."), tool(3), words(4, "Latest progress."), tool(5, false)];

  const finished = [...running.slice(0, -1), tool(5), words(9, "Final result.")];

  describe.each(["assistant", "agents"] as const)("%s: one continuous answer", (style) => {
    it("while working, every paragraph stays in order with each stretch folded between them, the live row last", () => {
      draw(style, seg(running), true);
      expect(blocks()).toEqual(["[done]", "First progress.", "[done]", "Latest progress.", "[live]"]);
      expect(headers().map((h) => h.getAttribute("aria-expanded"))).toEqual(["false", "false", "false"]);
      expect(host.querySelector("[data-work-detail]")).toBeNull();
      // an Agent's line names the command it waits on; Main's says the kind of work alone
      expect(headers()[2].querySelector("[data-work-heading]")?.textContent).toBe(style === "agents" ? "npm run step-5" : "运行了命令");
      expect(host.querySelector("[data-live-preview]")).toBeNull();
      // the words never say how long a stretch took
      expect(host.textContent).not.toContain("已工作");
    });
    it("adds new words after the others: an earlier paragraph stays the same element, nothing is replaced", () => {
      draw(style, seg(running), true);
      const first = [...host.querySelectorAll("[data-words]")][0];
      draw(style, seg([...running.slice(0, -1), tool(5), words(6, "New progress."), tool(7, false)]), true);
      expect([...host.querySelectorAll("[data-words]")][0]).toBe(first);
      expect(blocks()).toEqual(["[done]", "First progress.", "[done]", "Latest progress.", "[done]", "New progress.", "[live]"]);
    });
    it("keeps long intermediate Markdown in the open", () => {
      draw(style, seg([tool(1), words(2, `## Intermediate report\n${"Example progress. ".repeat(50)}`), tool(3), words(4, "Final result.")]), false);
      expect(host.textContent).toContain("Intermediate report");
      expect(slot()?.textContent).toContain("Final result.");
    });
    it("opens a single running call manually; later calls in the same stretch do not reset the choice", async () => {
      draw(style, seg([tool(1, false)]), true);
      expect(header().disabled).toBe(false);
      await tap();
      expect(detailText()).toContain("npm run step-1");
      draw(style, seg([tool(1), tool(2, false)]), true);
      expect(header().getAttribute("aria-expanded")).toBe("true");
      expect(detailText()).toContain("npm run step-2");
      await tap();
      draw(style, seg([tool(1), tool(2), tool(3, false)]), true);
      expect(header().getAttribute("aria-expanded")).toBe("false");
    });
    it("keeps a manually opened stretch visible when text arrives and the turn is still running", async () => {
      draw(style, seg([tool(1, false)]), true);
      const button = header();
      expect(button.getAttribute("aria-expanded")).toBe("false");
      await tap(button);
      draw(style, seg([tool(1), tool(2)]), true, undefined, "Progress is streaming.");
      expect(header()).toBe(button);
      expect(button.getAttribute("aria-expanded")).toBe("true");
      expect(detailText()).toContain("npm run step-2");
      draw(style, seg([tool(1), tool(2), words(3, "Progress is streaming."), tool(4, false)]), true);
      expect(header()).toBe(button);
      expect(button.getAttribute("aria-expanded")).toBe("true");
      expect(headers()[1].getAttribute("aria-expanded")).toBe("false");
    });
    it("completion collapses a live stretch the reader opened; the last words end the answer, the time worked said once under them", async () => {
      draw(style, seg(running), true);
      await tap(headers()[2]);
      expect(detailText()).toContain("npm run step-5");
      draw(style, seg(finished), false);
      expect(headers()[2].getAttribute("aria-expanded")).toBe("false");
      expect(blocks()).toEqual(["[done]", "First progress.", "[done]", "Latest progress.", "[done]", "Final result."]);
      expect(slot()?.textContent).toContain("Final result.");
      // the reply bar's chunk: the exchange's whole time, from its start to its last words, once and only there
      await act(async () => { await vi.dynamicImportSettled(); });
      const said = [...host.querySelectorAll("[data-work-time]")];
      expect(said.map((e) => e.textContent)).toEqual(["已工作 9s"]);
      expect(slot()?.contains(said[0])).toBe(true);
      expect(host.textContent?.split("已工作").length).toBe(2);
    });
    it("streaming words come after everything, each paragraph once, and land without a duplicate", () => {
      const count = (text: string) => (host.textContent ?? "").split(text).length - 1;
      draw(style, seg(running), true, undefined, "New streamed progress.");
      expect(count("Latest progress.")).toBe(1);
      expect(count("New streamed progress.")).toBe(1);
      expect(host.querySelectorAll('[data-answer="streaming"]')).toHaveLength(1);
      // the streamed words after the work: the stretch before them is over, and the words stand for the live row
      expect(blocks().slice(-2)).toEqual(["[done]", "New streamed progress."]);
      draw(style, seg([...running.slice(0, -1), tool(5), words(9, "New streamed progress.")]), true, undefined, "New streamed progress.");
      expect(count("New streamed progress.")).toBe(1);
      draw(style, seg(finished), false);
      expect(count("Final result.")).toBe(1);
      expect(count("Latest progress.")).toBe(1);
      expect(host.querySelectorAll('[data-answer="streaming"]')).toHaveLength(0);
    });
    it("keeps the words written before the first tool when it arrives", () => {
      const steps = [words(1, "Earlier text."), words(2, "Latest text.")];
      draw(style, seg(steps), true);
      draw(style, seg([...steps, tool(3, false)]), true);
      expect(blocks()).toEqual(["Earlier text.", "Latest text.", "[live]"]);
    });
    it("does not drop earlier text across an unloaded history gap", () => {
      const first = words(1, "Earlier history text.");
      const later = words(2, "Latest history text.") as Extract<Step, { kind: "text" }>;
      draw(style, seg([first, { ...later, item: { ...later.item, ts: at(3600) } }]), false);
      expect(host.textContent).toContain("Earlier history text.");
      expect(slot()?.textContent).toContain("Latest history text.");
    });
    it("jump-to-call opens a running stretch and completion still collapses it", async () => {
      draw(style, seg(running), true);
      const live = host.querySelector<HTMLElement>('[data-work-group="live"]')!;
      act(() => openExpanded([`x:${live.dataset.groupId}`]));
      await act(async () => { await vi.dynamicImportSettled(); });
      expect(headers()[2].getAttribute("aria-expanded")).toBe("true");
      expect(detailText()).toContain("npm run step-5");
      draw(style, seg(finished), false);
      expect(headers()[2].getAttribute("aria-expanded")).toBe("false");
    });
    it("subagent and workflow calls stay inside their stretch until manually opened", async () => {
      const named = (n: number, name: string, input: Record<string, unknown>): Step => {
        const s = tool(n) as Extract<Step, { kind: "tool" }>;
        return { ...s, use: { ...s.use, tool_name: name, tool_input: input } };
      };
      const steps = [
        named(3, "Agent", { description: "Example subagent", prompt: "Check the example" }),
        named(4, "Workflow", { name: "Example workflow" }), words(5, "Latest text."),
      ];
      draw(style, seg(steps), true);
      expect(host.querySelectorAll("[data-work-group]")).toHaveLength(2);
      // the line names the subagent; its card waits inside
      expect(host.querySelector("[data-work-heading]")?.parentElement?.parentElement?.textContent).toContain("子 Agent · Example subagent");
      expect(host.querySelector("[data-work-detail]")?.textContent ?? "").not.toContain("Example subagent");
      expect(host.textContent).not.toContain("Example workflow");
      await act(async () => { header().click(); await vi.dynamicImportSettled(); });
      expect(detailText()).toContain("Example subagent");
      expect(detailText()).toContain("Example workflow");
    });
    it("reloaded completed history starts folded and remains manually inspectable", async () => {
      draw(style, seg(finished), false);
      expect(headers().map((h) => h.getAttribute("aria-expanded"))).toEqual(["false", "false", "false"]);
      await tap();
      expect(detailText()).toContain("npm run step-1");
      expect(detailText()).not.toContain("npm run step-3");
    });
  });

  const fold = (a: number, b: number): Step => {
    const item: Item = { id: `fold:t${a}#0`, seq: a, role: "assistant", kind: "fold", ts: at(a), fold: { items: (b - a + 1) * 2, tools: b - a + 1, thoughts: 0, until: at(b + 1), through_seq: b } };
    return { kind: "fold", id: item.id, item };
  };

  const calls = (a: number, b: number) => Array.from({ length: b - a + 1 }, (_, i) => tool(a + i));

  function foldingChat(style: WorkLineStyle, start: Step[], live: boolean) {
    let steps = start;
    const expand = vi.fn(async (f: Item) => {
      steps = steps.flatMap((s) => s.kind === "fold" && s.item.id === f.id ? calls(f.seq, f.fold!.through_seq) : [s]);
      draw(style, seg(steps), live, expand);
    });
    return { expand, draw: () => draw(style, seg(steps), live, expand) };
  }

  const settle = async () => { for (let i = 0; i < 10; i++) await act(() => new Promise<void>((r) => setTimeout(r, 2))); };

  describe.each(["assistant", "agents"] as const)("%s folded history", (style) => {
    it("keeps manual expansion when a fold resolves to a nonzero tool block", async () => {
      const folded = fold(1, 1);
      const text = words(3, "Latest text.");
      const first = tool(1) as Extract<Step, { kind: "tool" }>;
      const expanded = { ...first, id: "t1#1", use: { ...first.use, id: "t1#1" } };
      const sourceSegment = (steps: Step[]) => segments(steps.flatMap((s) => s.kind === "tool" ? [s.use, ...(s.result ? [s.result] : [])] : (s.kind === "child_session" || s.kind === "work_feed") ? [] : [s.item]))[0];
      const before = sourceSegment([folded, text]);
      const after = sourceSegment([expanded, text]);
      expect(before.id).not.toBe(after.id);
      const expand = vi.fn(async () => draw(style, after, true, expand));
      draw(style, before, true, expand);
      const originalSlot = slot();
      await tap();
      await settle();
      expect(slot()).toBe(originalSlot);
      expect(expand).toHaveBeenCalledTimes(1);
      expect(header().getAttribute("aria-expanded")).toBe("true");
      expect(detailText()).toContain("npm run step-1");
    });
    it("opens a live fold with one click even when hydration changes the first block", async () => {
      const first = tool(1) as Extract<Step, { kind: "tool" }>;
      const expanded = { ...first, id: "t1#1", use: { ...first.use, id: "t1#1" } };
      const expand = vi.fn(async () => draw(style, seg([expanded, tool(2, false)]), true, expand));
      draw(style, seg([fold(1, 1), tool(2, false)]), true, expand);
      await tap();
      await settle();
      expect(expand).toHaveBeenCalledTimes(1);
      expect(header().getAttribute("aria-expanded")).toBe("true");
      expect(detailText()).toContain("npm run step-1");
    });
    it.each([true, false])("fetches a stretch's folded tools only when it is opened by hand (live=%s)", async (live) => {
      const chat = foldingChat(style, [fold(1, 3), words(4, "Earlier progress."), fold(5, 7), words(8, "Latest text.")], live);
      chat.draw();
      await settle();
      expect(chat.expand).not.toHaveBeenCalled();
      expect(host.textContent).toContain("Earlier progress.");
      await tap(headers()[0]);
      await settle();
      expect(chat.expand.mock.calls.map(([f]) => f.seq)).toEqual([1]);
      await tap(headers()[1]);
      await settle();
      expect(new Set(chat.expand.mock.calls.map(([f]) => f.seq))).toEqual(new Set([1, 5]));
      for (const n of [1, 2, 3, 5, 6, 7]) expect(detailText()).toContain(`npm run step-${n}`);
      expect(host.querySelectorAll('[data-work-group] > button span[style*="width: 11px"]')).toHaveLength(0);
    });
  });
});

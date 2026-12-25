import { describe, expect, it } from "vitest";
import { PERSONA_SERVERS } from "./compatibility";
import { chatLines, openRecap, presentChat, presentSegments } from "./chat-lines";
import { exchangeSteps, segments } from "./turn-segments";
import {
  foldedItemRevisions,
  freshWords,
  mergeItems,
  replaceFoldProjection,
  withoutFolded,
  withoutFoldRevisions,
} from "./transcript-items";
import {
  formatDuration,
  humanizeTool,
  mcpServerName,
  personaToolVerb,
  pickSubject,
  toolChip,
  toolDisplayName,
  toolLabel,
} from "./turn-labels";
import { isLoopTick, parseUserText } from "./turn-input";
import { supervisionTool, supervisionVisible } from "./turn-supervision";
import type { Injected, Item } from "./types";
import { isHiddenSystemContext } from "./hidden-context";
import type { PlanEntry } from "./turn-model-wire";
import { agentPlanCard, workBlocks } from "./work-groups";
import { type ChatLine, isRoundLine } from "./timeline-types";
import { injectedOf, parseInjected } from "./injected";
import { lineOfItem } from "./chat-search";
import { displayLines } from "./feed";
import type { ConversationRole } from "./conversation-role";
import { isolateBlock } from "../test-support/shared-suite";

describe("basics", () => {
  isolateBlock();

  const u = (seq: number, text: string, extra: Partial<Item> = {}): Item => ({ id: `u${seq}#0`, seq, role: "user", kind: "text", text, ...extra });

  const a = (seq: number, text: string): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text });

  const tool = (seq: number, id: string): Item => ({ id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_use_id: id, tool_name: "Bash", tool_input: { command: "ls -la\npwd" } });

  const res = (seq: number, id: string): Item => ({ id: `r${seq}#0`, seq, role: "user", kind: "tool_result", tool_use_id: id, text: "ok" });

  describe("segments", () => {
    it("keeps an Agy body before same-step tool work when a folded page overlaps it", () => {
      const body: Item = { ...a(2, "The first stage is ready."), id: "2@aa#text", facets: { native: { agent: "agy", type: "PLANNER_RESPONSE" } } };
      const thought: Item = { ...a(2, "Check the next step."), id: "2@aa#thinking", kind: "thinking" };
      const call: Item = { ...tool(2, "again"), id: "2@aa#tool0" };
      const fold: Item = { id: "fold:2@aa#tool0", seq: 2, role: "assistant", kind: "fold", fold: { items: 2, tools: 1, thoughts: 0, through_seq: 3 } };
      expect(withoutFolded([thought, body, call], [fold])).toEqual([thought, body]);
      const landed = mergeItems([u(1, "Go"), fold], [body]);
      expect(landed).toEqual([u(1, "Go"), body, fold]);
      const open = mergeItems([u(1, "Go"), call], [body, thought]);
      const [s] = segments(open);
      expect(exchangeSteps(s).map((step) => step.kind)).toEqual(["thinking", "text", "tool"]);
      expect(s.answer?.id).toBe(body.id);
    });
    it("keeps every real user message amid repeated compaction and supervision", () => {
      const items: Item[] = [];
      for (let question = 1; question <= 3; question++) {
        items.push(u(question * 10, `Question ${question}`, { client_msg_id: `client-${question}` }), a(question * 10 + 1, "An answer"));
        if (question < 3) items.push({ id: `compact-${question}`, seq: question * 10 + 2, role: "system", kind: "notice", text: "Context compacted", compact: { trigger: "auto" } });
        for (let n = 0; n < 3; n++) items.push(u(question * 10 + 3 + n, "Automatic task supervision", {
          injected: { kind: "system", state: "supervise", line: "Review a synthetic task" },
        }));
      }
      const users = chatLines(items, { role: "assistant" }).flatMap((line) => line.kind === "segment" && line.seg.user ? [line.seg.user] : []);
      expect(users.filter((user) => user.client_msg_id).map((user) => user.text)).toEqual(["Question 1", "Question 2", "Question 3"]);
    });

    it("splits at user messages and takes the last words as the answer", () => {
      const s = segments([u(1, "hi"), a(2, "looking"), tool(3, "x"), res(4, "x"), a(5, "done"), u(6, "next"), a(7, "sure")]);
      expect(s).toHaveLength(2);
      expect(s[0].user?.text).toBe("hi");
      expect(s[0].answer?.text).toBe("done");
      expect(s[0].steps.map((x) => x.kind)).toEqual(["text", "tool"]);
      expect(s[0].tools).toBe(1);
      expect(s[0].replies).toBe(1);
      expect([s[0].tools, s[0].thoughts, s[0].replies]).toEqual([1, 0, 1]); // the counts the old work row read (workSummary is gone with it)
      const st = s[0].steps[1];
      expect(st.kind === "tool" && st.result?.text).toBe("ok");
      expect(s[1].answer?.text).toBe("sure");
    });

    it("starts with a segment without a message when the page begins mid-turn", () => {
      const s = segments([tool(1, "x"), res(2, "x"), a(3, "end")]);
      expect(s[0].user).toBeUndefined();
      expect(s[0].answer?.text).toBe("end");
    });

    it("keeps the blocks of one line (text + image) as one message", () => {
      const img: Item = { id: "u1#1", seq: 1, role: "user", kind: "image", image: { mime: "image/png", lazy: true } };
      const s = segments([u(1, "look [Image #1]"), img, a(2, "nice")]);
      expect(s).toHaveLength(1);
      expect(s[0].user?.text).toBe("look");
      expect(s[0].user?.images).toHaveLength(1);
    });

    it("counts folded work", () => {
      const f: Item = { id: "fold:t2#0", seq: 2, role: "assistant", kind: "fold", fold: { items: 10, tools: 5, thoughts: 2, through_seq: 9 } };
      const s = segments([u(1, "go"), f, a(10, "ok")]);
      expect(s[0].tools).toBe(5);
      expect(s[0].thoughts).toBe(2);
      expect(s[0].folds).toHaveLength(1);
    });
  });

  describe("freshWords", () => {
    it("is the agent's words in a push the chat did not have yet", () => {
      const have = [u(1, "hi"), a(2, "earlier")];
      const pushed = [a(2, "earlier"), tool(3, "x"), a(4, "new words"), u(5, "next")];
      expect(freshWords(have, pushed)).toEqual([pushed[2].id]);
      expect(freshWords(have, [])).toEqual([]);
    });
  });

  describe("transcript presentation", () => {
    it("keeps finished rows across appended turns and uses their model and token history", () => {
      const initial = [
        u(1, "First"), { ...a(2, "One"), model: "claude-sonnet-4-5", usage: [{ in: 3 }] }, u(3, "Second"),
      ];
      const options = { live: true, role: "assistant" } as const;
      const old = presentChat(initial, options);
      const raw = presentSegments(initial);
      const updated = [...initial, { ...a(4, "Two"), model: "gpt-5", usage: [{ in: 5 }] }];
      const next = presentChat(updated, options, old);
      const nextRaw = presentSegments(updated, raw);
      expect(next.lines).toEqual(chatLines(updated, options));
      expect(next.lines[0]).toBe(old.lines[0]);
      expect(nextRaw.segments).toEqual(segments(updated));
      expect(nextRaw.segments[0]).toBe(raw.segments[0]);

      const again = [...updated, u(5, "Third"), a(6, "Three")];
      const extended = presentChat(again, { ...options, live: false }, next);
      expect(extended.lines).toEqual(chatLines(again, { ...options, live: false }));
      expect(extended.lines[0]).toBe(next.lines[0]);
    });

    it("reuses settled main supervision rows when a streamed item is revised in place", () => {
      const supervised = (seq: number) => ({ ...u(seq, "Supervision"), injected: { kind: "system", state: "supervise", line: "Review" } });
      const before = [u(1, "First"), a(2, "Done"), supervised(3), a(4, "Reviewed"), supervised(5), a(6, "Draft")];
      const opts = { live: true, role: "main" } as const;
      const first = presentChat(before, opts);
      const firstRaw = presentSegments(before);
      const changed = [...before.slice(0, -1), { ...before[5], text: "Draft revised" }, tool(7, "read")];
      const next = presentChat(changed, opts, first);
      const nextRaw = presentSegments(changed, firstRaw);
      expect(next.lines).toEqual(chatLines(changed, opts));
      expect(nextRaw.segments).toEqual(segments(changed));
      expect(next.lines[0]).toBe(first.lines[0]);
      expect(next.lines[1]).toBe(first.lines[1]);
      expect(nextRaw.segments[1]).toBe(firstRaw.segments[1]);
      expect(next.lines[2]).not.toBe(first.lines[2]);
    });

    it("re-derives an earlier call when its result lands after a later exchange", () => {
      const initial = [u(1, "First"), tool(2, "old-call"), a(3, "Started"), u(4, "Second"), a(5, "Ready")];
      const late = [...initial, res(6, "old-call")];
      const options = { live: false, role: "assistant" } as const;
      expect(presentChat(late, options, presentChat(initial, options)).lines).toEqual(chatLines(late, options));
      expect(presentSegments(late, presentSegments(initial)).segments).toEqual(segments(late));
    });
  });

  describe("mergeItems", () => {
    it("keeps a compact range until its correction and then applies singleton blocks without losing same-line siblings", () => {
      const fold: Item = { id: "fold:2#2", seq: 2, role: "assistant", kind: "fold",
        fold: { items: 4, tools: 2, thoughts: 0, through_seq: 4, through_id: "4#0", activity: { read_files: 1, edited_files: 1 } } };
      const sibling = { ...a(2, "before"), id: "2#1" };
      const tail = { ...a(4, "after"), id: "4#1" };
      const hidden = { ...res(4, "edit"), id: "4#0", is_error: true };
      const have = mergeItems([], [sibling, fold, tail]);
      const revisions = foldedItemRevisions(have, [hidden, tail])!;
      expect(revisions.get(fold)).toEqual([hidden]);
      expect(withoutFoldRevisions(have, [hidden, tail], revisions)).toEqual([tail]);
      const first = { ...tool(2, "read"), id: "2#2" };
      const corrected = replaceFoldProjection(have, fold, [first, hidden]);
      expect(corrected).toEqual([sibling, first, hidden, tail]);
      expect(replaceFoldProjection(corrected, fold, [])).toBe(corrected);
    });

    it("drops a fold once the steps of its range arrive", () => {
      const f: Item = { id: "fold:t3#0", seq: 3, role: "assistant", kind: "fold", fold: { items: 2, tools: 1, thoughts: 0, through_seq: 4 } };
      const have = mergeItems([], [u(1, "go"), f, a(5, "ok")]);
      expect(have.map((i) => i.id)).toEqual(["u1#0", "fold:t3#0", "a5#0"]);
      const next = mergeItems(have, [tool(3, "x"), res(4, "x")]);
      expect(next.map((i) => i.id)).toEqual(["u1#0", "t3#0", "r4#0", "a5#0"]);
    });

    it("opens a narration-only fold and clears its text when a folded page arrives again", () => {
      const f: Item = { id: "fold:a2#0", seq: 2, role: "assistant", kind: "fold", fold: { items: 3, tools: 0, thoughts: 0, through_seq: 4 } };
      const have = mergeItems([], [u(1, "go"), f, a(5, "done")]);
      const expanded = mergeItems(have, [a(2, "first"), a(3, "second"), a(4, "third")]);
      expect(expanded.map((i) => i.id)).toEqual(["u1#0", "a2#0", "a3#0", "a4#0", "a5#0"]);

      const refolded = mergeItems(withoutFolded(expanded, [f]), [f]);
      expect(refolded.map((i) => i.id)).toEqual(["u1#0", "fold:a2#0", "a5#0"]);
    });

    it("uses numeric block bounds for narration on the same line as the final answer", () => {
      const f: Item = { id: "fold:2#2", seq: 2, role: "assistant", kind: "fold", fold: { items: 2, tools: 0, thoughts: 0, through_seq: 2, through_id: "2#10" } };
      const narration: Item = { id: "2#3", seq: 2, role: "assistant", kind: "text", text: "progress" };
      const answer: Item = { id: "2#11", seq: 2, role: "assistant", kind: "text", text: "done" };
      const expanded = mergeItems([f, answer], [narration]);
      expect(expanded.map((i) => i.id)).toEqual(["2#3", "2#11"]);

      const refolded = mergeItems(withoutFolded(expanded, [f]), [f]);
      expect(refolded.map((i) => i.id)).toEqual(["fold:2#2", "2#11"]);
    });

    it("checks the farthest end across overlapping folds and carries supervision to their work", () => {
      const wide: Item = {
        id: "fold:wide#2", seq: 2, role: "assistant", kind: "fold",
        fold: { items: 7, tools: 2, thoughts: 0, through_seq: 8, through_id: "8#10", supervision_user: true },
      };
      const nested = { ...wide, id: "fold:nested#0", seq: 4, fold: { ...wide.fold!, through_seq: 5, supervision_user: false } };
      const work = { ...tool(8, "last"), id: "8#10" };
      const answer = { ...a(8, "done"), id: "8#11" };
      expect(withoutFolded([work, answer], [nested, wide])).toEqual([answer]);
      expect(mergeItems([nested, wide], [answer, work])).toEqual([nested, { ...work, supervisionUser: true }, answer]);
    });

    it("preserves Agy native block boundaries when promoting or expanding folded work", () => {
      const fold: Item = { id: "fold:204#thinking", seq: 2, role: "assistant", kind: "fold",
        fold: { items: 3, tools: 2, thoughts: 1, through_seq: 4, through_id: "206#tool0", supervision_user: true } };
      const start = { ...tool(2, "start"), id: "204#tool0" };
      const middle = { ...tool(3, "middle"), id: "205#1" };
      const boundary = { ...tool(4, "end"), id: "206#tool0" };
      const later = { ...tool(4, "later"), id: "206#tool1" };
      expect(withoutFolded([start, middle, boundary, later], [fold])).toEqual([later]);
      expect(mergeItems([fold], [start, middle, boundary, later])).toEqual([
        { ...start, supervisionUser: true }, { ...middle, supervisionUser: true },
        { ...boundary, supervisionUser: true }, later,
      ]);
    });

    it("falls back to replacement when an appended position reuses an existing ID", () => {
      const note = { ...a(1, "old"), supervisionUser: true };
      const have = mergeItems([], [note, a(3, "later")]);
      const next = { ...a(4, "updated"), id: note.id };
      expect(mergeItems(have, [next])).toEqual([have[1], { ...next, supervisionUser: true }]);
    });
  });

  describe("parseUserText", () => {
    it("drops the attached_images block and image markers", () => {
      expect(parseUserText("[Image #1] 像这样合并。\n<attached_images>\n/tmp/a.jpg\n</attached_images>").text).toBe("像这样合并。");
      expect(parseUserText("像这样合并。\n<attached_images>\n</attached_images>").text).toBe("像这样合并。");
    });

    it("keeps the attached photos' paths for the bubble's thumbnails (G026)", () => {
      const p = parseUserText("看这两张\n\n<attached_images>\n/tmp/persona/a.jpg\n /tmp/persona/b.png \n这不是路径\n/tmp/persona/a.jpg\n~/Pictures/c.heic\n</attached_images>");
      expect(p.text).toBe("看这两张");
      expect(p.photos).toEqual(["/tmp/persona/a.jpg", "/tmp/persona/b.png", "~/Pictures/c.heic"]);
      expect(parseUserText("没有图").photos).toEqual([]);
    });

    it("does not take the path: lines the node adds for Claude Code as photos (#32)", () => {
      const sent = parseUserText("看这个\n\n<attached_images>\n/tmp/persona/a.jpg\npath: /tmp/persona/a.jpg\n</attached_images>");
      expect(sent).toMatchObject({ text: "看这个", photos: ["/tmp/persona/a.jpg"] });
      // Claude's transcript: the bare path became the picture; only its path: line is left in the block
      const recorded = parseUserText("[Image #1]看这个\n<attached_images>\npath: /tmp/persona/a.jpg\n</attached_images>");
      expect(recorded).toMatchObject({ text: "看这个", photos: [] });
    });

    it("puts a message's photos on its user message", () => {
      const items: Item[] = [{ id: "u1#0", seq: 1, role: "user", kind: "text", text: "<attached_images>\n/tmp/persona/a.jpg\n</attached_images>" }];
      const [seg] = segments(items);
      expect(seg.user?.text).toBe("");
      expect(seg.user?.photos).toEqual(["/tmp/persona/a.jpg"]);
    });

    it("does not repeat a photo across the merged parts of one message", () => {
      const items: Item[] = [
        { id: "u1#0", seq: 1, role: "user", kind: "text", text: "<attached_images>\n/tmp/persona/a.jpg\n</attached_images>" },
        { id: "u1#1", seq: 2, role: "user", kind: "text", text: "再看\n<attached_images>\n/tmp/persona/a.jpg\n/tmp/persona/b.png\n</attached_images>" },
      ];
      const [seg] = segments(items);
      expect(seg.user?.photos).toEqual(["/tmp/persona/a.jpg", "/tmp/persona/b.png"]);
    });

    it("pulls out persona-context tags", () => {
      const p = parseUserText('<persona-context kind="edit" title="Doc &amp; co" url="https://x">sel</persona-context>fix it');
      expect(p.text).toBe("fix it");
      expect(p.contexts).toEqual([{ kind: "edit", title: "Doc & co", url: "https://x", text: "sel" }]);
    });

    it("never renders the hub's interject note as an owner-bubble quote (#6595)", () => {
      const interject =
        '<persona-context kind="context" title="插话" url="">\n用户在你这一轮还没做完时发来下面这条消息。\n</persona-context>\n先停一下，帮我查个东西';
      const p = parseUserText(interject);
      expect(p.text).toBe("先停一下，帮我查个东西");
      expect(p.contexts).toEqual([]);
      // a normal picked context right beside it still parses
      const mixed = `${interject}\n<persona-context kind="context" title="需求文档" url="https://x">摘要</persona-context>`;
      const q = parseUserText(mixed);
      expect(q.text).toBe("先停一下，帮我查个东西");
      expect(q.contexts.map((c) => c.title)).toEqual(["需求文档"]);
      // only the exact interject title is dropped; another context titled differently stays
      expect(parseUserText('<persona-context kind="context" title="插话记录" url="">x</persona-context>问').contexts).toHaveLength(1);
    });

    it("pulls out persona-context tags, alongside older persona-context ones (#3182)", () => {
      const p = parseUserText(
        '<persona-context kind="context" title="新" url="">a</persona-context>\n<persona-context kind="edit" title="旧">b</persona-context>\n问题',
      );
      expect(p.text).toBe("问题");
      expect(p.contexts.map((c) => [c.kind, c.title, c.text])).toEqual([["context", "新", "a"], ["edit", "旧", "b"]]);
      expect(parseUserText("<persona-context>\n快照\n</persona-context>\n你好").text).toBe("你好");
      expect(parseUserText("Hello<persona-context>\nLegacy snapshot\n</persona-context><persona-context   >Old details</persona-context>")).toEqual({
        text: "Hello",
        contexts: [],
        files: [],
        photos: [],
      });
    });

    it("leaves only the request of a Feishu /agent prompt as the text", () => {
      const raw =
        '<persona-context kind="instructions" title="给 Agent 的说明">\n示例用户在飞书「发布群」里用 /agent 叫你。\n\n## 怎么做\n\n- 做完回复一次。\n</persona-context>\n' +
        '<persona-context kind="context" title="请求的位置">\n位置：群聊「发布群」\n</persona-context>\n' +
        '<persona-context kind="context" title="项目 · 发布">\n</persona-context>\n看下构建为什么挂了';
      const p = parseUserText(raw);
      expect(p.text).toBe("看下构建为什么挂了");
      expect(p.contexts.map((c) => [c.kind, c.title])).toEqual([["instructions", "给 Agent 的说明"], ["context", "请求的位置"], ["context", "项目 · 发布"]]);
      expect(p.contexts[2].text).toBe("");
    });
  });

  it("toolChip shows the first line of a command", () => {
    expect(toolChip(tool(1, "x"))).toBe("ls -la");
  });

  describe("chatLines", () => {
    const notice = (seq: number, text: string, extra: Partial<Item> = {}): Item => ({ id: `n${seq}#0`, seq, role: "system", kind: "notice", text, ...extra });
    const recap = (seq: number, text: string): Item => ({ id: `rc${seq}#0`, seq, role: "system", kind: "recap", text });
    const wake = (seq: number, title: string, status = "completed"): Item =>
      notice(seq, `后台命令完成 · ${title}`, { wake: true, task: { kind: "shell", status, title, task_id: `bk${seq}` } });
    const kinds = (ls: ReturnType<typeof chatLines>) => ls.map((l) => l.kind);

    it("draws one segment per message, the live one last", () => {
      const ls = chatLines([u(1, "hi"), a(2, "ok"), u(3, "next"), tool(4, "x")], { live: true, role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "segment"]);
      expect(ls.map((l) => l.kind === "segment" && l.live)).toEqual([false, true]);
    });

    it("draws a finished exchange of several messages message by message (#2512)", () => {
      const items = [u(1, "first"), tool(2, "x"), res(3, "x"), u(4, "also this", { queued: true }), a(5, "partial"), tool(6, "y"), res(7, "y"), a(8, "all done")];
      const ls = chatLines(items, { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "segment"]);
      const [one, two] = ls.map((l) => (l.kind === "segment" ? l.seg : null));
      expect(one?.user?.text).toBe("first");
      expect(one?.tools).toBe(1);
      expect(two?.user?.text).toBe("also this");
      expect(two?.answer?.text).toBe("all done");
      expect(two?.steps.map((s) => s.kind)).toEqual(["text", "tool"]);
      // the live exchange as well
      expect(kinds(chatLines(items, { live: true, role: "assistant" }))).toEqual(["segment", "segment"]);
    });

    it("keeps an interrupted notice after the exchange", () => {
      const ls = chatLines([u(1, "go"), tool(2, "x"), notice(3, "已中断")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "notice"]);
    });

    // #3428: the node's notices for switching ultracode (transcript/ultracode.go) are ordinary notices
    it("keeps the ultracode on / off notices as notices", () => {
      for (const text of ["已开启 ultracode（只对本会话）", "已关闭 ultracode"]) {
        const [line] = chatLines([u(1, "go"), tool(2, "x"), notice(3, text), a(4, "ok")], { role: "assistant" });
        expect(line.kind === "segment" && line.seg.steps.map((st) => st.kind === "notice" ? st.item.text : st.kind)).toEqual(["tool", text]);
      }
    });

    it("folds recaps in a row into one line", () => {
      const ls = chatLines([u(1, "go"), a(2, "done"), recap(3, "one"), recap(4, "two"), u(5, "back"), a(6, "ok"), recap(7, "three")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "recaps", "segment", "recaps"]);
      expect(ls[1].kind === "recaps" && ls[1].items.map((i) => i.text)).toEqual(["one", "two"]);
      expect(ls[1].id).toBe("rc3#0");
    });

    it("opens the newest recap as the chat's last line, in the flow", () => {
      const one = chatLines([u(1, "go"), a(2, "done"), recap(3, "one")], { role: "assistant" });
      const last = one[one.length - 1];
      const shown = last.kind === "recaps" ? last.items[0] : undefined;
      expect(openRecap(one, shown)).toEqual({ line: last.id, earlier: [], newest: shown });
      expect(openRecap(one, undefined)).toBeUndefined();
      // folded with older ones: the newest opens, the rest stay a chip in the same line
      const two = chatLines([u(1, "go"), a(2, "done"), recap(3, "one"), recap(4, "two")], { role: "assistant" });
      const l2 = two[two.length - 1];
      const open = openRecap(two, l2.kind === "recaps" ? l2.items[1] : undefined);
      expect(open?.line).toBe(l2.id);
      expect(open?.earlier.map((i) => i.text)).toEqual(["one"]);
      expect(open?.newest.text).toBe("two");
      expect(openRecap(two, l2.kind === "recaps" ? l2.items[0] : undefined)).toBeUndefined();
      // a recap that is not the newest thing is not open
      const mid = chatLines([u(1, "go"), a(2, "done"), recap(3, "one"), u(4, "back"), a(5, "ok")], { role: "assistant" });
      expect(openRecap(mid, mid[1].kind === "recaps" ? mid[1].items[0] : undefined)).toBeUndefined();
    });

    // The agent's own background work reporting back (a wake) continues the answer it belongs to: from one message to
    // the next there is one answer, its words in order, no notice line between (the Claude desktop app's turn).
    const words = (l: ReturnType<typeof chatLines>[number] | undefined) =>
      l?.kind === "segment" ? exchangeSteps(l.seg).flatMap((s) => (s.kind === "text" ? [s.item.text] : [])) : [];
    const seg = (l: ReturnType<typeof chatLines>[number] | undefined) => (l?.kind === "segment" ? l.seg : undefined);

    it("keeps background results in the answer to the message they came after, every piece of words in order", () => {
      // A's background check is still running, B is asked and answered, then three notifications
      const items = [
        u(1, "Check which trains run on Saturday."),
        tool(2, "a"),
        res(3, "a"),
        a(4, "The timetable check is running in the background."),
        u(5, "What should I pack for two days?"),
        a(6, "Pack a rain jacket, two shirts and walking shoes."),
        wake(7, "Timetable check"),
        tool(8, "b"),
        res(9, "b"),
        a(10, "First result: the 08:10 runs on Saturday."),
        wake(11, "Timetable check"),
        a(12, "Second result: the 10:40 runs too."),
        wake(13, "Timetable check"),
        tool(14, "c"),
        res(15, "c"),
        a(16, "All done: three trains run on Saturday."),
        u(17, "Thanks. Book the 08:10."),
      ];
      const ls = chatLines(items, { role: "assistant" });
      // one line per message, no notice between
      expect(kinds(ls)).toEqual(["segment", "segment", "segment"]);
      expect(words(ls[1])).toEqual([
        "Pack a rain jacket, two shirts and walking shoes.",
        "First result: the 08:10 runs on Saturday.",
        "Second result: the 10:40 runs too.",
        "All done: three trains run on Saturday.",
      ]);
      expect(seg(ls[1])?.answer?.text).toBe("All done: three trains run on Saturday.");
      // the notifications are quiet steps of the work they woke, in order
      expect(exchangeSteps(seg(ls[1])!).map((s) => s.id)).toEqual(["a6#0", "n7#0", "t8#0", "a10#0", "n11#0", "a12#0", "n13#0", "t14#0", "a16#0"]);
    });

    it("keeps a long-running agent's newest words last, every update in the one answer", () => {
      const long = "a full summary of everything so far. ".repeat(60);
      const items: Item[] = [u(1, "keep going until it is merged"), a(2, long)];
      let seq = 3;
      for (let n = 0; n < 8; n++) {
        items.push(wake(seq++, `wait ${n}`), tool(seq++, `t${n}`), res(seq++, `t${n}`), a(seq++, `update ${n}`));
      }
      const ls = chatLines(items, { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment"]);
      expect(seg(ls[0])?.answer?.text).toBe("update 7");
      expect(words(ls[0])).toEqual([long, ...Array.from({ length: 8 }, (_, n) => `update ${n}`)]);
    });

    it("keeps the exchange live and its key when a wake continues it, before and after its first step", () => {
      const before = [u(1, "watch the deploy"), a(2, "watching it"), wake(3, "deploy")];
      const woken = chatLines(before, { live: true, role: "assistant" });
      expect(kinds(woken)).toEqual(["segment"]);
      expect(woken[0].kind === "segment" && woken[0].live).toBe(true);
      const working = chatLines([...before, tool(4, "x"), res(5, "x")], { live: true, role: "assistant" });
      expect(working[0].id).toBe(woken[0].id);
      const done = chatLines([...before, tool(4, "x"), res(5, "x"), a(6, "deployed")], { role: "assistant" });
      expect(done[0].id).toBe(woken[0].id);
      expect(words(done[0])).toEqual(["watching it", "deployed"]);
    });

    it("puts work a wake started after a recap under the recap, as an exchange that opens with the wake", () => {
      const ls = chatLines([u(1, "go"), a(2, "started the build, waiting for it"), recap(3, "waiting for the build"), wake(4, "build"), a(5, "ok")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "recaps", "segment"]);
      expect(seg(ls[2])?.user).toBeUndefined();
      expect(seg(ls[2])?.steps.map((s) => s.id)).toEqual(["n4#0"]);
      expect(seg(ls[2])?.answer?.text).toBe("ok");
      expect(ls[2].id).toBe("exchange-4");
      const live = chatLines([u(1, "go"), a(2, "waiting"), recap(3, "context"), wake(4, "build"), tool(5, "x")], { live: true, role: "assistant" });
      expect(kinds(live)).toEqual(["segment", "recaps", "segment"]);
      expect(live[0].kind === "segment" && live[0].live).toBe(false);
      expect(live[2].kind === "segment" && live[2].live).toBe(true);
      expect(live.some((line) => line.id === "live")).toBe(false);
    });

    it("starts a new exchange for a wake after an interruption, still without a notice line for it", () => {
      const ls = chatLines([u(1, "go"), tool(2, "x"), notice(3, "已中断"), wake(4, "build"), a(5, "the build finished")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "notice", "segment"]);
      expect(ls[1].kind === "notice" && ls[1].item.id).toBe("n3#0");
      expect(seg(ls[2])?.answer?.text).toBe("the build finished");
    });

    it("continues the answer at a subagent's report that woke the agent, drawn under its call", () => {
      const launch: Item = { id: "t2#0", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "agent", tool_name: "Agent", tool_input: { description: "Review", run_in_background: true } };
      const report: Item = { id: "r5#0", seq: 5, role: "user", kind: "tool_result", tool_use_id: "agent", text: "Review finished.", wake: true, task: { kind: "agent", status: "completed" } };
      const ls = chatLines([u(1, "review it"), launch, { ...res(3, "agent"), text: "Async agent launched successfully" }, a(4, "The review is running."), report, a(6, "The review found nothing.")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment"]);
      expect(words(ls[0])).toEqual(["The review is running.", "The review found nothing."]);
    });

    it("gives a message typed while the woken agent works its own line", () => {
      const ls = chatLines([u(1, "go"), a(2, "started"), wake(3, "build"), tool(4, "x"), res(5, "x"), u(6, "also check the logs", { queued: true }), a(7, "build is up, logs are clean")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "segment"]);
      expect(seg(ls[0])?.steps.map((s) => s.id)).toEqual(["n3#0", "t4#0"]);
      expect(seg(ls[1])?.user?.text).toBe("also check the logs");
      expect(seg(ls[1])?.answer?.text).toBe("build is up, logs are clean");
    });

    it("opens work a wake started on its own with the wake as its first step", () => {
      const ls = chatLines([wake(1, "build"), tool(2, "x"), res(3, "x"), a(4, "build is up")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment"]);
      expect(seg(ls[0])?.steps.map((s) => s.id)).toEqual(["n1#0", "t2#0"]);
      expect(seg(ls[0])?.answer?.text).toBe("build is up");
    });

    it("turns API errors into cards and folds retries of the same one", () => {
      const err = "API Error: 502 upstream error, try again";
      const ls = chatLines([u(1, "plan the day"), a(2, err), u(3, "继续"), a(4, err), u(5, "继续"), a(6, err)], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "apiError"]);
      const e = ls[1].kind === "apiError" ? ls[1] : null;
      expect(e?.count).toBe(3);
      expect(e?.info.status).toBe(502);
      expect(e?.info.transient).toBe(true);
      // the message before it stays, without the error as its answer
      expect(ls[0].kind === "segment" && ls[0].seg.answer).toBeUndefined();
    });

    it("does not fold a different error, nor one after real work", () => {
      const ls = chatLines([u(1, "a"), a(2, "API Error: 502 bad gateway"), u(3, "继续"), a(4, "API Error: 401 authentication_error")], { role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "apiError", "segment", "apiError"]);
      const ls2 = chatLines([u(1, "a"), a(2, "API Error: 502 x"), u(3, "do something else"), tool(4, "x"), res(5, "x"), a(6, "API Error: 502 x")], { role: "assistant" });
      expect(kinds(ls2)).toEqual(["segment", "apiError", "segment", "apiError"]);
    });

    it("marks cross-session messages and loop ticks", () => {
      const ls = chatLines([u(1, "hello from the other side", { from: "build-bot" }), a(2, "ok"), u(3, "/loop check CI"), a(4, "CI is green")], { role: "assistant" });
      const segs = ls.flatMap((l) => (l.kind === "segment" ? [l.seg] : []));
      expect(segs[0].user?.from).toBe("build-bot");
      expect(isLoopTick(segs[1].user!)).toBe(true);
    });

    it("shows the work row while working with nothing of the turn yet", () => {
      const ls = chatLines([u(1, "go"), a(2, "done"), recap(3, "r")], { live: true, role: "assistant" });
      expect(kinds(ls)).toEqual(["segment", "recaps", "segment"]);
      expect(ls[2].kind === "segment" && ls[2].live).toBe(true);
    });
  });

  it("toolLabel names an MCP tool by its own name, whatever the server is called", () => {
    expect(toolLabel("mcp__github__create_issue")).toBe("create issue");
    expect(toolLabel("mcp__plugin_lark_docs__fetch_doc")).toBe("fetch doc");
    expect(toolLabel("mcp__x")).toBe("x");
    expect(toolLabel("Bash")).toBe("运行");
  });

  it("toolDisplayName shows Persona's own MCP server (still id `persona`) as Persona, other servers' tools in words", () => {
    expect(toolDisplayName("mcp__persona__agent_read")).toBe("Persona · agent read");
    expect(toolDisplayName("mcp__plugin_persona__agent_send")).toBe("Persona · agent send");
    expect(toolDisplayName("mcp__persona")).toBe("Persona");
    expect(toolDisplayName("mcp__github__create_issue")).toBe("GitHub · Create issue");
    expect(toolDisplayName("mcp__plugin_lark_docs__fetch_doc")).toBe("Lark Docs · Fetch doc");
    expect(toolDisplayName("mcp__persona_extra__x")).toBe("Persona Extra · X");
    expect(toolDisplayName("Bash")).toBe("Bash");
    expect(toolDisplayName(undefined)).toBe("工具");
  });

  it("names read as words, servers as names (iOS ToolNaming, #2986)", () => {
    expect(["create_issue", "createIssue", "list-pull-requests", "getPRComments", "HTTPServerStart", "search_github_repos", "ios_build", "x", ""].map(humanizeTool)).toEqual([
      "Create issue",
      "Create issue",
      "List pull requests",
      "Get PR comments",
      "HTTP server start",
      "Search GitHub repos",
      "iOS build",
      "X",
      "",
    ]);
    expect(["github", "chrome-devtools", "google_drive", "plugin_context7_context7", "claude_ai_Gmail", "ide"].map(mcpServerName)).toEqual([
      "GitHub",
      "Chrome DevTools",
      "Google Drive",
      "Context7",
      "Gmail",
      "IDE",
    ]);
  });

  it("an unknown tool's subject is its most telling field", () => {
    expect(pickSubject({ title: "T", description: "D" })).toBe("D");
    expect(pickSubject({ path: "/a/b/Store.swift", query: "q" })).toBe("Store.swift");
    expect(pickSubject({ zeta: "z", alpha: " a ", n: 3 })).toBe("a");
    expect(pickSubject({ zeta: "z", zz_persona_clipped: { note: "Omitted 8 array items" } })).toBe("z");
    expect(pickSubject({ values: [["short", 42]], zz_persona_clipped: { note: "Omitted 8 array items" } })).toBe("");
    expect(pickSubject({ n: 3 })).toBe("");
  });

  it("toolChip says what Claude Code's newer tools were about", () => {
    const call = (name: string, input: Record<string, unknown>): Item => ({ id: "c#0", seq: 1, role: "assistant", kind: "tool_use", tool_name: name, tool_input: input });
    expect(toolChip(call("TaskList", {}))).toBe("");
    expect(toolChip(call("SendMessage", { to: "researcher", summary: "assign task 1", message: "start" }))).toBe("researcher · assign task 1");
    expect(toolChip(call("ToolSearch", { query: "select:WebFetch,Monitor" }))).toBe(""); // names of tools say nothing to the owner
    expect(toolChip(call("LSP", { operation: "findReferences", filePath: "/a/ToolViews.swift", line: 120 }))).toBe("ToolViews.swift:120");
    expect(toolChip(call("Monitor", { ws: { url: "wss://events.example.com" } }))).toBe("wss://events.example.com");
    expect(toolChip(call("ReportFindings", { findings: [{ file: "a", summary: "x" }, { file: "b", summary: "y" }] }))).toBe("2 条发现");
    expect(toolChip(call("mcp__github__create_issue", { owner: "o", title: "Crash on launch" }))).toBe("Crash on launch");
  });

  it("names that match Object's own methods stay words (no table lookup reaches the prototype)", () => {
    const call = (name: string, input: Record<string, unknown>): Item => ({ id: "c#0", seq: 1, role: "assistant", kind: "tool_use", tool_name: name, tool_input: input });
    expect(["constructor_args", "encode_constructor", "toString", "__proto__"].map(humanizeTool)).toEqual(["Constructor args", "Encode constructor", "To string", "Proto"]);
    expect(mcpServerName("constructor")).toBe("Constructor");
    expect(toolDisplayName("mcp__constructor__x")).toBe("Constructor · X");
    expect(toolDisplayName("mcp__foundry__constructor_args")).toBe("Foundry · Constructor args");
    expect(toolLabel("constructor")).toBe("constructor");
    expect(toolChip(call("constructor", { title: "T" }))).toBe("T");
    expect(toolChip(call("valueOf", {}))).toBe("");
    expect(personaToolVerb("mcp__persona__constructor")).toBeNull();
  });

  describe("persona-file tags", () => {
    it("become files on the message, not text", () => {
      const p = parseUserText('上次的录屏，你看下按钮那里\n\n<persona-file kind="video" path="/tmp/录屏 1.mov" name="录屏.mov" size="25270000" duration="6.0"/>\n<persona-file kind="file" path="/tmp/a&amp;b.pdf"/>');
      expect(p.text).toBe("上次的录屏，你看下按钮那里");
      expect(p.files).toEqual([
        { kind: "video", path: "/tmp/录屏 1.mov", name: "录屏.mov", size: 25270000, duration: 6 },
        { kind: "file", path: "/tmp/a&b.pdf", name: "a&b.pdf", size: undefined, duration: undefined },
      ]);
      expect(parseUserText('<persona-file kind="video" name="x"/>').files).toEqual([]); // no path: nothing to play
    });

    it("formats durations", () => {
      expect([formatDuration(6), formatDuration(65.4), formatDuration(3723)]).toEqual(["0:06", "1:05", "1:02:03"]);
    });
  });

  describe("paths in answers", () => {
    it("picks absolute paths to media and documents, not code or prose", async () => {
      const { replyPaths, mediaKindOf } = await import("./turn-labels");
      expect(
        replyPaths("视频已生成：`/Users/me/code/weather/media/preview.mp4`。报告在 ~/Desktop/季度 报告.pdf 和 (/tmp/a.png)，代码改了 /Users/me/x/main.swift，网址 https://example.com/x.pdf。"),
      ).toEqual(["/Users/me/code/weather/media/preview.mp4", "/tmp/a.png"]);
      expect(replyPaths("见 ~/notes/plan.docx, 以及 /data/clip.MOV")).toEqual(["~/notes/plan.docx", "/data/clip.MOV"]);
      // a picture the reply draws needs no card, named again or not; one that is only named has it
      expect(replyPaths("![](/tmp/a.png) ![图](/tmp/b.png)\n见 /tmp/a.png 和 `/tmp/c.png`")).toEqual(["/tmp/c.png"]);
      expect([mediaKindOf("/a/b.MOV"), mediaKindOf("x.m4a"), mediaKindOf("p.heic"), mediaKindOf("r.pdf")]).toEqual(["video", "audio", "image", "file"]);
    });
  });

  describe("Persona's messages for the model (lib/injected.ts)", () => {
    const notice = "🔔 任务「跑测试」做完了（电脑）\n（这是 Persona 的任务通知，不是用户发的消息。……）\n\nAgent 最后说的：\n全过了。\n\n你来决定要不要告诉用户、怎么说……";
    it("shows the line, never the words for the model", () => {
      const s = segments([u(1, notice), a(2, "测试全过了。")]);
      expect(s[0].user?.injected?.kind).toBe("task_notice");
      expect(s[0].user?.text).toBe("任务「跑测试」做完了");
      expect(s[0].answer?.text).toBe("测试全过了。");
    });
    it("takes the hub's mark", () => {
      const s = segments([u(1, "whatever", { injected: { kind: "followup", state: "daily", line: "定时任务「早报」开始运行" } })]);
      expect(s[0].user?.text).toBe("定时任务「早报」开始运行");
    });
    it("is a line of its own in a finished exchange", () => {
      const lines = chatLines([u(1, notice), u(2, "顺便看看 CI", { queued: true }), a(3, "好")], { role: "assistant" });
      const segs = lines.filter((l) => l.kind === "segment");
      expect(segs.map((l) => (l.kind === "segment" ? l.seg.user?.injected?.kind ?? l.seg.user?.text : ""))).toEqual(["task_notice", "顺便看看 CI"]);
    });
    it("a message the app sent stays a bubble", () => {
      expect(segments([u(1, notice, { client_msg_id: "c1" })])[0].user?.injected).toBeUndefined();
    });
  });

  it("personaToolVerb names Persona's own tools by what they do, and nothing else", () => {
    expect(personaToolVerb("mcp__persona__agent_read")).toEqual({ verb: "读 Agent 对话" });
    expect(personaToolVerb("mcp__persona__ask_user")).toEqual({ verb: "问你" });
    expect(personaToolVerb("mcp__persona__agent_send")).toEqual({ verb: "给 Agent 发消息" });
    expect(personaToolVerb("mcp__persona__conversation_new")).toEqual({ verb: "新开对话" });
    expect(personaToolVerb("mcp__persona__computer_run")).toEqual({ verb: "操控电脑" });
    expect(personaToolVerb("mcp__persona__phone_contacts_search")).toEqual({ verb: "iPhone", what: "contacts search" });
    // the A2A and delegation tools, Antigravity's doubled A2A names too, and the knowledge base family
    expect(personaToolVerb("mcp__persona__a2a_read")).toEqual({ verb: "读 Agent 对话" });
    expect(personaToolVerb("mcp__persona__agent_create")).toEqual({ verb: "新建 Agent" });
    expect(personaToolVerb("mcp__persona__a2a_create")).toEqual({ verb: "新建 Agent" });
    expect(personaToolVerb("mcp__persona__a2a_a2a_create")).toEqual({ verb: "新建 Agent" });
    expect(personaToolVerb("mcp__persona__a2a_a2a_sessions")).toEqual({ verb: "看 Agent 列表" });
    expect(personaToolVerb("mcp__persona__a2a_a2a_send")).toEqual({ verb: "给 Agent 发消息" });
    expect(personaToolVerb("mcp__persona__report_to_supervisor")).toEqual({ verb: "向主对话汇报" });
    expect(personaToolVerb("mcp__persona__kb_list")).toEqual({ verb: "知识库", what: "list" });
    // a tool that is gone has no verb of its own
    expect(personaToolVerb("mcp__persona__a2a_report")).toBeNull();
    expect(personaToolVerb("mcp__persona__view")).toBeNull();
    expect(personaToolVerb("mcp__persona__conversations_list")).toBeNull();
    // no verb of its own: keeps "Called Persona · …"
    expect(personaToolVerb("mcp__persona__something_new")).toBeNull();
    // other servers, and the bare server
    expect(personaToolVerb("mcp__github__agent_read")).toBeNull();
    expect(personaToolVerb("mcp__persona_extra__agent_read")).toBeNull();
    expect(personaToolVerb("mcp__persona")).toBeNull();
    expect(personaToolVerb("agent_read")).toBeNull();
    expect(personaToolVerb(undefined)).toBeNull();
  });

  it("recognizes Antigravity single-underscore and scoped Persona MCP tool names", () => {
    for (const server of PERSONA_SERVERS) {
      for (const prefix of [`mcp_${server}`, `mcp_${server}_0c671287`, `mcp_${server}_55a1c59d`]) {
        expect(personaToolVerb(`${prefix}_notify_user`)).toEqual(personaToolVerb("mcp__persona__notify_user"));
        expect(toolDisplayName(`${prefix}_kb_search`)).toBe("Persona · kb search");
        expect(supervisionTool(`${prefix}_notify_user`)).toBe("notify_user");
        expect(supervisionTool(`${prefix}_ask_user`)).toBe("ask_user");
        expect(supervisionTool(`${prefix}_task_review`)).toBe("task_review");
      }
    }
    expect(supervisionTool("mcp_persona_other_notify_user")).toBeUndefined();
    const call: Item = { id: "c1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call_1", tool_name: "mcp_persona_0c671287_notify_user", tool_input: { message: "Ready" } };
    const ok: Item = { id: "r1", seq: 3, role: "user", kind: "tool_result", tool_use_id: "call_1", text: "Notification sent." };
    expect(supervisionVisible([u(1, "Check"), call, ok], new Map([["call_1", ok]]), false)).toBe(true);
  });

  it("keeps actual restart interruptions and hides silent protocol text in a promoted round", () => {
    const restart = (id: string, severity: "info" | "warning"): Item => ({
      id, seq: Number(id), kind: "notice", role: "system",
      facets: { notice: { code: "server_restart", severity } },
    });
    const lines = chatLines([restart("1", "info"), restart("2", "warning"), restart("3", "warning"),
      a(4, "[SILENT]"), a(5, "NO_NEW_DMS"), a(6, "<SYSTEM_MESSAGE>internal reminder</SYSTEM_MESSAGE>")], { role: "assistant" });
    expect(lines.map((line) => line.id)).toEqual(["2"]);
    expect(segments([u(1, "<persona-side-conversation />"), a(2, "NO_UPDATES")])).toEqual([]);
  });

  describe("hidden system context blocks", () => {
    it("strips Compaction recovery, checkpoint blocks, Conversation continuity, and model-only kinds without hiding real contexts", () => {
      const raw = [
        '<persona-context kind="context" title="Compaction recovery" checkpoint="00000000-0000-4000-8000-000000000001">\nRestore this checkpoint once.\n</persona-context>',
        '<persona-context kind="context" title="压缩恢复块">恢复</persona-context>',
        '<persona-context kind="context" title="Conversation continuity" url="">Summary</persona-context>',
        '<persona-context kind="context" title="Interjection" url="">Ack</persona-context>',
        '<persona-context kind="about-me">Notes</persona-context>',
        '<persona-context kind="supervision-policy">Policy</persona-context>',
        '<persona-context kind="gated-cli">Command mapping</persona-context>',
        '<persona-context kind="supervision-digest">Digest recovery</persona-context>',
        '<persona-context kind="conversation-role">Worker rules</persona-context>',
        '<persona-context>Legacy snapshot</persona-context>',
        '<persona-context kind="doc" title="Design" url="https://example.com/d">Spec</persona-context>',
        '<persona-context kind="context" title="Quoted message">Quote</persona-context>',
        "Please check this change.",
      ].join("\n");
      const parsed = parseUserText(raw);
      expect(parsed.text).toBe("Please check this change.");
      expect(parsed.contexts.map((c) => `${c.kind}:${c.title}`)).toEqual(["doc:Design", "context:Quoted message"]);
      // Any block with a non-empty checkpoint attribute is hidden, regardless of title.
      expect(parseUserText('<persona-context kind="context" title="Custom" checkpoint="cp-9">hidden</persona-context>\nHello')).toEqual({
        text: "Hello",
        contexts: [],
        files: [],
        photos: [],
      });
      // Forwarded or user-selected contexts with a similar title stay visible.
      const kept = parseUserText('<persona-context kind="forward" title="Compaction recovery">forwarded</persona-context>\nLook');
      expect(kept.contexts).toHaveLength(1);
      expect(kept.contexts[0].title).toBe("Compaction recovery");
    });

    it("hides the hub's Tasks Watch block ahead of Main's turn while tasks are stalled", () => {
      const raw = '<persona-context kind="tasks-watch">[Tasks Watch] stalled=2 (todo_a: worker_offline; todo_b: wait_overdue)</persona-context>\nHow is the release going?';
      expect(parseUserText(raw)).toEqual({ text: "How is the release going?", contexts: [], files: [], photos: [] });
      expect(isHiddenSystemContext({ kind: "tasks-watch" })).toBe(true);
    });
  });

  it("replays Claude tool parameters only inside their tool and drops background inventory pulses", () => {
    const command = "WT=/workspace; sed -n '/^### 3.6/,/^### 3.7/p;/^## UI change self-check/,$p' \"$WT/docs/design/DESIGN_SYSTEM.md\" # " + "long-argument ".repeat(7000);
    const call = { ...tool(2, "design-call"), tool_input: { command } };
    const pulses: Item[] = Array.from({ length: 20 }, (_, i) => ({
      id: `pulse-${i}`, seq: i + 3, role: "system", kind: "notice", text: "A background task has an update",
      facets: { native: { agent: "claude", type: "task_notification" }, notice: { code: "task_update", severity: "info" }, task: { id: "background", kind: "shell", status: "running" } },
    }));
    const done: Item = {
      id: "completed", seq: 23, role: "system", kind: "notice", text: "Tests completed",
      facets: { native: { agent: "claude", type: "task_notification" }, notice: { code: "task_update", severity: "info" }, task: { id: "background", kind: "shell", status: "completed" } },
    };
    const items = [u(1, "Review the design"), call, ...pulses, done, a(24, "Review complete.")];
    const [segment] = segments(items);
    expect(segment.steps.map((s) => s.id)).toEqual([call.id, done.id]);
    expect(segment.steps[0]).toMatchObject({ kind: "tool", use: { tool_input: { command } } });
    expect(segment.answer?.text).toBe("Review complete.");
    expect(chatLines(items, { role: "assistant" })).toEqual(chatLines([items[0], call, done, items.at(-1)!], { role: "assistant" }));
  });

  it("keeps live and replayed command stdout in the expandable tool result", () => {
    const call = tool(2, "command-1");
    const stdout = "fixture/result.go:1: test start\nfixture/result.go:2: test done";
    const result = { ...res(3, "command-1"), text: stdout };
    const oldNotice: Item = { id: "old-notice", seq: 4, kind: "notice", role: "system", tool_use_id: "command-1", text: stdout,
      facets: { task: { id: "process-1", kind: "shell", status: "completed" } } };
    const items = [u(1, "Inspect"), call, result, oldNotice, a(5, "Done")];
    const [segment] = segments(items);
    expect(segment.steps.map((step) => step.kind)).toEqual(["tool"]);
    expect(segment.steps[0]).toMatchObject({ result: { text: stdout } });
    expect(chatLines(items, { role: "assistant" })).toEqual(chatLines([items[0], call, result, items.at(-1)!], { role: "assistant" }));
  });

  it("keeps the append index local to a branch and replaces an earlier id", () => {
    const base = mergeItems([], [u(1, "first")]);
    const left = mergeItems(base, [a(2, "left")]);
    const right = mergeItems(base, [a(2, "right")]);
    const edited = mergeItems(left, [{ ...a(3, "edit"), id: left[1].id }]);
    expect(edited.map((x) => x.text)).toEqual(["first", "edit"]);
    expect(right[1].text).toBe("right");
    expect(edited[0]).toBe(base[0]);
  });
});

describe("agent plan", () => {
  isolateBlock();

  const read = { id: "1", title: "Read the example", status: "pending" };

  const edit = { id: "2", title: "Edit the example", status: "pending" };

  const review = { id: "3", title: "Review the example", status: "pending" };

  const user = (seq: number): Item => ({ id: `user-${seq}`, seq, role: "user", kind: "text", text: "Check the example" });

  const use = (seq: number, id: string): Item => ({
    id: `use-${id}`, seq, role: "assistant", kind: "tool_use", tool_use_id: id,
    facets: { tool: { kind: "plan", name: "checklist", status: "running" } },
  });

  const update = (seq: number, id: string, entries: PlanEntry[], { mode = "replace", error = false } = {}): Item => ({
    id: `result-${id}`, seq, role: "user", kind: "tool_result", tool_use_id: id, is_error: error,
    facets: { plan: { mode, entries } },
  });

  const notice = (seq: number, entries: PlanEntry[]): Item => ({
    id: `plan-${seq}`, seq, role: "assistant", kind: "notice",
    facets: { plan: { mode: "replace", entries } },
  });

  const card = (items: Item[]) => agentPlanCard(segments(items).at(-1)!.steps);

  const states = (items: Item[]) => card(items)?.todos.map((todo) => todo.status);

  describe("the execution plan channel", () => {
    it("updates the first checklist in place in receipt order, including two results with the same sequence", () => {
      const first = [user(1), use(2, "a"), update(3, "a", [read, edit, review])];
      const later = [
        use(4, "b"), use(4, "c"),
        update(5, "c", [read, { ...edit, status: "in_progress" }, review]),
        update(5, "b", [{ ...read, status: "completed" }, { ...edit, title: "Update the example", status: "in_progress" }, review]),
      ];
      expect(card(first)?.id).toBe("use-a");
      expect(states(first)).toEqual(["pending", "pending", "pending"]);
      expect(card([...first, ...later])?.id).toBe("use-a");
      expect(states([...first, ...later])).toEqual(["completed", "in_progress", "pending"]);
      const items = [...first, ...later, use(6, "d"), update(7, "d", [edit], { error: true })];
      expect(states(items)).toEqual(["completed", "in_progress", "pending"]);
      const steps = segments(items)[0].steps;
      expect(workBlocks(steps, { live: true, agentPlan: "use-a" })).toEqual([{ kind: "step", step: steps[0] }]);
    });

    it("renders a snapshot carried directly by a notice and clears it with an empty replacement", () => {
      const plan = [user(1), notice(2, [read])];
      expect(card(plan)).toMatchObject({ id: "plan-2", todos: [{ content: "Read the example", status: "pending" }] });
      expect(card([...plan, notice(3, [])])?.todos).toEqual([]);
    });

    it("moves a paged checklist from its result to its loaded plan call once", () => {
      const receipt = update(4, "a", [read, edit]);
      expect(card([receipt])).toMatchObject({ id: receipt.id, todos: [{ id: read.id }, { id: edit.id }] });
      const call = use(2, "a");
      const [exchange] = segments([user(1), call, receipt]);
      expect(exchange.steps).toMatchObject([{ kind: "tool", id: call.id, result: receipt }]);
      expect(agentPlanCard(exchange.steps)).toMatchObject({ id: call.id, todos: [{ id: read.id }, { id: edit.id }] });
    });

    it("keeps prior entries when a standard merge facet arrives after a user boundary", () => {
      const prior = [user(1), notice(2, [read, edit, review]), user(3)];
      const items = [...prior, use(4, "a"), update(5, "a", [{ ...read, status: "completed" }], { mode: "merge" })];
      const raw = presentSegments(items, presentSegments(prior));
      const shown = presentChat(items, { live: true, role: "assistant" }, presentChat(prior, { live: true, role: "assistant" }));
      const line = shown.lines.at(-1);
      expect(line?.kind).toBe("segment");
      if (line?.kind !== "segment") throw new Error("missing continuation");
      expect(agentPlanCard(line.seg.steps)).toEqual(agentPlanCard(raw.segments.at(-1)!.steps));
      expect(agentPlanCard(line.seg.steps)?.todos.map((todo) => todo.status)).toEqual(["completed", "pending", "pending"]);
    });
  });
});

describe("background", () => {
  isolateBlock();

  // Rounds the owner did not start, in the main conversation (#4314).

  const source = (meta: Record<string, string>) => `<persona-context kind="message-source">${JSON.stringify(meta)}</persona-context>\n`;

  const relayed = (seq: number, text = "Check the fictional release notes."): Item => ({
    id: `u${seq}#0`, seq, role: "user", kind: "text", text: source({ kind: "conversation", conversation_id: "side-1", title: "Release desk" }) + text,
  });

  const scheduled = (seq: number, state: "daily" | "once" = "daily"): Item => ({
    id: `u${seq}#0`, seq, role: "user", kind: "text", text: "Fictional scheduled prompt: read every inbox and summarize it.",
    injected: { kind: "followup", state, title: "Morning brief", line: "Scheduled task “Morning brief” started", detail: "Read every inbox and summarize it." },
    source: { kind: state === "daily" ? "patrol" : "followup", title: "Morning brief" },
  });

  const mine = (seq: number, text = "A real request", extra: Partial<Item> = {}): Item => ({ id: `m${seq}#0`, seq, role: "user", kind: "text", text, client_msg_id: `c${seq}`, ...extra });

  const answer = (seq: number, text = "Done."): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text });

  const narration = (seq: number): Item => ({ ...answer(seq, "Checking."), narration: true });

  const call = (seq: number, name: string, tool_input: Record<string, unknown> = {}): Item => ({ id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_use_id: `call${seq}`, tool_name: name, tool_input });

  const result = (seq: number, use: Item, text = "ok", is_error = false): Item => ({ id: `r${seq}#0`, seq, role: "user", kind: "tool_result", tool_use_id: use.tool_use_id, text, is_error });

  const on = { role: "main" } as const;

  const kinds = (lines: ChatLine[]) => lines.map((l) => l.kind);

  const users = (lines: ChatLine[]) => lines.flatMap((l) => l.kind === "segment" ? [l.seg.user] : isRoundLine(l) ? l.lines.flatMap((c) => c.kind === "segment" ? [c.seg.user] : []) : []);

  describe("background rounds in the main conversation", () => {
    it("renders relayed work and the next Owner exchange in ordinary timeline order", () => {
      const read = call(2, "Read");
      const lines = chatLines([relayed(1), read, result(3, read), narration(4), mine(5), answer(6)], on);
      expect(kinds(lines)).toEqual(["segment", "segment"]);
      expect(lines[0]).toMatchObject({ seg: { user: { origin: { kind: "agent", transport: "relay" } } } });
      expect(lines[1]).toMatchObject({ seg: { user: { client_msg_id: "c5" } } });
    });

    it("shows each timer trigger as a source message in Main, other chats and Agent chats", () => {
      for (const opts of [on, { role: "assistant" }, { role: "agent" }] as const) for (const state of ["daily", "once"] as const) {
        const reply = answer(2, "The new release is ready.");
        const lines = chatLines([scheduled(1, state), reply], opts);
        expect(kinds(lines)).toEqual(["segment"]);
        const [user] = users(lines);
        expect(user?.source?.kind).toBe(state === "daily" ? "patrol" : "followup");
        expect(user?.injected?.detail).toBe("Read every inbox and summarize it.");
        expect(lines[0]).toMatchObject({ seg: { answer: reply } });
      }
    });

    it("uses persisted Agent-target provenance and preserves recognized older scheduled inputs", () => {
      const text = "⏰ Review files (a follow-up you scheduled)\n\nCompare the results.";
      const older = { ...scheduled(1), text, source: undefined, injected: undefined };
      const direct = mine(3, text, {
        client_msg_id: "sched_run-example", source: { kind: "followup", title: "Review files", schedule_run_id: "run-example" },
      });
      const lines = chatLines([older, answer(2), direct, answer(4), mine(5, text)], { role: "assistant" });
      expect(kinds(lines)).toEqual(["segment", "segment", "segment"]);
      expect(users(lines).slice(0, 2).map((u) => u?.injected?.detail)).toEqual(["Compare the results.", "Compare the results."]);
      expect(users(lines)[1]?.source?.schedule_run_id).toBe("run-example");
      expect(users(lines)[2]?.source).toBeUndefined();
    });

    it("keeps a routine main-conversation relay reply outside the work process", () => {
      const reply = answer(2, "The delegated check finished.");
      const [line] = chatLines([relayed(1), reply], on);
      expect(line).toMatchObject({ kind: "segment", seg: { answer: reply } });
    });

    it("shows scheduled conversation relays and their replies inline in Main", () => {
      const meta = { kind: "conversation", conversation_id: "side-1", title: "Release desk", schedule_run_id: "run-example" };
      const text = "The scheduled check finished.";
      const reply = answer(2, "I will review the findings.");
      for (const input of [{ ...relayed(1), text, source: meta }, { ...relayed(1), text: source(meta) + text }]) {
        const lines = chatLines([input, reply, relayed(3), answer(4)], on);
        expect(kinds(lines)).toEqual(["segment", "segment"]);
        expect(lines[0]).toMatchObject({ seg: { user: { source: meta, text }, answer: reply } });
      }
    });

    it("keeps a conversation relay distinct from a quoted scheduled source", () => {
      const quoted = source({ kind: "conversation", schedule_run_id: "run-quoted" }) + "Quoted report.";
      expect(chatLines([relayed(1, quoted), answer(2)], on)[0]).toMatchObject({ kind: "segment", seg: { user: { origin: { kind: "agent" } } } });
    });

    it("keeps the scheduled input and its question in ordinary conversation order", () => {
      const ask = call(2, "mcp__persona__ask_user", { question: "Send the brief?" });
      const lines = chatLines([scheduled(1), ask, result(3, ask, "Yes"), answer(4)], on);
      expect(kinds(lines)).toEqual(["segment"]);
      expect(users(lines)[0]?.injected?.detail).toBe("Read every inbox and summarize it.");
      const tell = call(2, "notify_user");
      expect(kinds(chatLines([relayed(1), tell, result(3, tell), answer(4)], on))).toEqual(["segment"]);
      // a pending ask_user while it runs stays visible too
      expect(kinds(chatLines([relayed(1), ask], { ...on, live: true }))).toEqual(["segment"]);
      expect(kinds(chatLines([relayed(1), ask, result(3, ask, "error", true)], on))).toEqual(["segment"]);
    });

    it("keeps a round with a task_review verdict card shown", () => {
      const review = call(2, "task_review", { verdict: "accepted" });
      expect(kinds(chatLines([relayed(1), review, result(3, review), answer(4)], on))).toEqual(["segment"]);
    });

    it("keeps scheduled runs in the same order outside the main conversation", () => {
      const items = [relayed(1), answer(2), scheduled(3), answer(4), mine(5), answer(6)];
      const off = chatLines(items, { role: "assistant" });
      expect(kinds(off)).toEqual(["segment", "segment", "segment"]);
      expect(users(off)[1]?.source?.kind).toBe("patrol");
    });

    it("keeps Persona continuing the user's own work shown: a usage-limit continuation, a wake-up, an untitled follow-up", () => {
      const question = mine(1, "Summarize the fictional report");
      const continued = (seq: number, injected?: Item["injected"]): Item => ({ id: `u${seq}#0`, seq, role: "user", kind: "text", text: "Continue where you stopped.", injected, source: { kind: "followup", ...(injected?.title ? { title: injected.title } : {}) } });
      for (const input of [
        continued(3, { kind: "followup", state: "limit_continue", line: "The usage limit reset; Persona continues" }),
        continued(3, { kind: "followup", state: "wake", title: "the fictional build", line: "Woken for the fictional build" }),
        continued(3),
      ]) {
        const lines = chatLines([question, answer(2, "Starting."), input, answer(4, "The final summary.")], on);
        expect(kinds(lines)).not.toContain("supervision");
      }
    });

    it("keeps a queued real message out of a background round", () => {
      const lines = chatLines([scheduled(1), narration(2), mine(3, "Also check the calendar", { queued: true }), answer(4)], on);
      expect(kinds(lines)).toEqual(["segment", "segment"]);
    });

    it("keeps both user and supervision rounds shown in Main", () => {
      expect(kinds(chatLines([mine(1), answer(2)], on))).toEqual(["segment"]);
      const supervise: Item = { id: "s1#0", seq: 1, role: "user", kind: "text", text: "x", injected: { kind: "system", state: "supervise", level: "triage", line: "Check tasks" } };
      const [fold] = chatLines([supervise], on);
      expect(fold).toMatchObject({ kind: "segment", seg: { user: { source: { kind: "supervision" } } } });
    });
  });
});

describe("cut", () => {
  isolateBlock();

  const u = (seq: number, text: string): Item => ({ id: `u${seq}#0`, seq, role: "user", kind: "text", text });

  const a = (seq: number, text: string): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text });

  const tool = (seq: number): Item => ({ id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_use_id: `c${seq}`, tool_name: "Bash", tool_input: { command: "ls" } });

  const res = (seq: number, of: number): Item => ({ id: `r${seq}#0`, seq, role: "user", kind: "tool_result", tool_use_id: `c${of}`, text: "ok" });

  const stop = (seq: number): Item => ({ id: `n${seq}#0`, seq, role: "system", kind: "notice", text: "已中断" });

   // i18n-ignore: the transcript's interrupt notice

  const cuts = (lines: ChatLine[]) => lines.flatMap((l) => (l.kind === "segment" ? [Boolean(l.seg.cut)] : []));

  describe("an exchange cut short", () => {
    it("marks only the interrupted exchange and clears the mark when it continues", () => {
      const finished = [u(1, "go"), tool(2), res(3, 2), a(4, "done")];
      const interrupted = [...finished, u(5, "next"), a(6, "half"), stop(7)];
      expect(cuts(chatLines(interrupted, { role: "assistant" }))).toEqual([false, true]);
      expect(cuts(chatLines([...interrupted, a(8, "finished after all")], { role: "assistant" }))).toEqual([false, false]);
    });

    it("waits for the turn to settle before marking an interruption after tool use", () => {
      const items = [u(1, "go"), tool(2), res(3, 2), a(4, "Looking at the"), stop(5)];
      expect(cuts(chatLines(items, { live: true, role: "assistant" }))).toEqual([false]);
      const lines = chatLines(items, { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "notice"]);
      expect(cuts(lines)).toEqual([true]);
    });

    it("marks a partial answer cut by an API error only after the turn settles", () => {
      const error = a(5, "API Error: 529 overloaded");
      expect(cuts(chatLines([u(1, "go"), error], { live: true, role: "assistant" }))).toEqual([false]);
      const items = [u(1, "go"), tool(2), res(3, 2), a(4, "Half an answer"), error];
      expect(cuts(chatLines(items, { live: true, role: "assistant" }))).toEqual([false]);
      const lines = chatLines(items, { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "apiError"]);
      expect(cuts(lines)).toEqual([true]);
    });
  });
});

// The first message a conversation's new engine got (#5054) carries the handoff in a `<persona-context
// kind="engine-switch">` block: its exchange carries the switch (the divider is drawn from it), never a context chip,
// and the bubble keeps the user's own words.
describe("engine switch", () => {
  isolateBlock();

  const handoff = '<persona-context kind="engine-switch" title="Handoff" from="claude" to="codex" model="gpt-5.5">\n## Conversation so far\nThe user asked for a login page.\n</persona-context>\n\n';

  const user = (seq: number, text: string): Item => ({ id: `u${seq}#0`, seq, role: "user", kind: "text", text });

  const said = (seq: number, text: string, model?: string): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text, ...(model ? { model } : {}) });

  describe("an engine switch in the chat", () => {
    it("is carried by the exchange of the message that holds it, without a context chip and with the user's words whole", () => {
      const [seg] = segments([user(1, `${handoff}Now add the tests.`)]);
      expect(seg.engineSwitch).toEqual({ from: "claude", to: "codex", model: "gpt-5.5", resumed: false, text: "## Conversation so far\nThe user asked for a login page." });
      expect(seg.user?.text).toBe("Now add the tests.");
      expect(seg.user?.contexts).toEqual([]);
    });

    it("keeps the message's other contexts as chips", () => {
      const [seg] = segments([user(1, `${handoff}<persona-context kind="context" title="Notes">read this</persona-context>Go on.`)]);
      expect(seg.engineSwitch?.to).toBe("codex");
      expect(seg.user?.contexts.map((c) => c.kind)).toEqual(["context"]);
      expect(seg.user?.text).toBe("Go on.");
    });

    it("leaves a block that names no move between the engines a context chip: no divider, and the model change line stays", () => {
      const pasted = '<persona-context kind="engine-switch" title="Handoff" from="claude" to="claude">copied from somewhere</persona-context>\n\n';
      const lines = chatLines([user(1, "Build a login page."), said(2, "Done.", "claude-opus-5-5"), user(3, `${pasted}What is this?`), said(4, "A note.", "gpt-5.5")], { role: "assistant" });
      const segs = lines.flatMap((l) => (l.kind === "segment" ? [l.seg] : []));
      expect(segs[1].engineSwitch).toBeUndefined();
      expect(segs[1].user?.contexts.map((c) => [c.kind, c.text])).toEqual([["engine-switch", "copied from somewhere"]]);
      expect(segs[1].user?.text).toBe("What is this?");
      expect(segs[1].modelChange).toEqual({ from: "claude-opus-5-5", to: "gpt-5.5" });
    });

    it("marks only that exchange, and is none for an ordinary message", () => {
      const lines = chatLines([user(1, "Build a login page."), said(2, "Done.", "claude-opus-5-5"), user(3, `${handoff}Now add the tests.`), said(4, "Added.", "gpt-5.5"), user(5, "Thanks."), said(6, "Sure.", "gpt-5.5")], { role: "assistant" });
      const segs = lines.flatMap((l) => (l.kind === "segment" ? [l.seg] : []));
      expect(segs.map((s) => Boolean(s.engineSwitch))).toEqual([false, true, false]);
      // its divider names the model: no model change line on it, and none after while the model stays
      expect(segs.map((s) => Boolean(s.modelChange))).toEqual([false, false, false]);
    });
  });
});

describe("supervision", () => {
  isolateBlock();

  // i18n-ignore: the fixed supervision header and marker are protocol data.
  const raw = '📋 督办：你派出去的任务有 2 个要你处理\n<persona-supervision level="triage" />\n这是 Persona 的督办消息\nCheck the fictional release task.';

  const user = (seq: number, text = raw, extra: Partial<Item> = {}): Item => ({ id: `u${seq}#0`, seq, role: "user", kind: "text", text, ...extra });

  const answer = (seq: number, text = "The fictional task was checked."): Item => ({ id: `a${seq}#0`, seq, role: "assistant", kind: "text", text });

  const narration = (seq: number): Item => ({ ...answer(seq, "Checking the fictional task."), narration: true });

  const call = (seq: number, name: string, tool_input: Record<string, unknown> = {}): Item => ({ id: `t${seq}#0`, seq, role: "assistant", kind: "tool_use", tool_use_id: `call${seq}`, tool_name: name, tool_input });

  const result = (seq: number, use: Item, text = "ok", is_error = false): Item => ({ id: `r${seq}#0`, seq, role: "user", kind: "tool_result", tool_use_id: use.tool_use_id, text, is_error });

  const fold = (promoted = false): Item => ({ id: "fold:t2#0", seq: 2, role: "assistant", kind: "fold", fold: { items: 4, tools: 2, thoughts: 0, through_seq: 5, supervision_user: promoted } });

  describe("supervision rounds", () => {
    it.each(["AskUserQuestion", "ask_question", "request_user_input", "request_user_input_async", "ask_user_question"])(
      "keeps a live or answered %s visible", (name) => {
        const use = call(2, name);
        expect(chatLines([user(1), use], { live: true, role: "assistant" })[0].kind).toBe("segment");
        expect(chatLines([user(1), use, result(3, use), answer(4)], { role: "assistant" })[0].kind).toBe("segment");
        const released = result(3, use, "The card stays up for the user in Persona as it was (interaction ix_example).", true);
        expect(chatLines([user(1), use, released], { role: "assistant" })[0].kind).toBe("segment");
      },
    );

    it("reads the stamp on the round's starting item first", () => {
      const notify = call(2, "mcp__persona__notify_user");
      const effect = [notify, result(3, notify)];
      const reply = answer(4, "Checked the fictional release.");
      // Legacy transcripts without a stamp rely on the tool receipt.
      expect(chatLines([user(1), ...effect, reply], { role: "assistant" })[0].kind).toBe("segment");
      // archived: even a successful notify_user in the transcript does not show a round the manager archived
      expect(chatLines([user(1, raw, { turn_visibility: "archived" }), ...effect, reply], { role: "assistant" })[0].kind).toBe("supervision");
      // archived: a closing reply after a failed notify_user stays folded too (the stamp is the verdict)
      expect(chatLines([user(1, raw, { turn_visibility: "archived" }), notify, result(3, notify, "unavailable", true), reply], { role: "assistant" })[0].kind).toBe("supervision");
      // shown: no tool receipt is needed
      expect(chatLines([user(1, raw, { turn_visibility: "shown" }), narration(2), reply], { role: "assistant" })[0].kind).not.toBe("supervision");
      // a level-user message stays shown whatever the stamp says
      expect(chatLines([user(1, raw.replace("triage", "user"), { turn_visibility: "archived" }), reply], { role: "assistant" })[0].kind).not.toBe("supervision");
    });

    it("archives a completed answer when nothing reached the owner", () => {
      const reply = answer(4, "Checked the fictional release: nothing to change.");
      for (const work of [[], [fold()]]) {
        const items = [user(1), ...work, reply];
        expect(chatLines(items, { live: true, role: "assistant" })[0].kind).toBe("supervision");
        expect(chatLines(items, { role: "assistant" })[0].kind).toBe("supervision");
      }
    });

    it("shows the closing answer when an action meant for the owner did not reach them", () => {
      const reply = answer(4, "The fictional release is ready for review.");
      for (const tool of ["mcp__persona__notify_user", "mcp__persona__ask_user"]) {
        const use = call(2, tool);
        const items = [user(1), use, result(3, use, "unavailable", true), reply];
        expect(chatLines(items, { live: true, role: "assistant" })[0].kind).toBe("supervision");
        const [shown] = chatLines(items, { role: "assistant" });
        expect(shown.kind === "segment" && shown.seg.answer).toEqual(reply);
      }
    });

    it("keeps commentary, generated heartbeat acknowledgements and work without a final reply quiet", () => {
      const use = call(3, "Read");
      for (const work of [[narration(2)], [{ ...answer(2), codex_heartbeat_quiet: true }],
        [answer(2, "Checking the fictional release."), use, result(4, use)], [answer(2, " \n ")]]) {
        expect(chatLines([user(1), ...work], { role: "assistant" })[0].kind).toBe("supervision");
      }
    });

    it("keeps a closing reply quiet after a partial replay around its retained tool result", () => {
      const use = call(4, "Read");
      const f = fold();
      const inputs = [user(1), { ...f, fold: { ...f.fold!, through_seq: 3 } }, use, result(5, use, "Fictional source text"), answer(6)];
      // A history request can replace a folded work range with only its first raw step.
      for (const items of [inputs, mergeItems(inputs, [call(2, "Read")])]) {
        expect(chatLines(items, { role: "assistant" })[0].kind).toBe("supervision");
      }
      const notify = call(4, "mcp__persona__notify_user");
      const failed = [...inputs.slice(0, 2), notify, result(5, notify, "unavailable", true), answer(6)];
      expect(chatLines(failed, { role: "assistant" })[0].kind).toBe("segment");
    });

    it("retains feed placement and day separators around the quiet round's original input", () => {
      const lines = chatLines([user(1, raw, { ts: "2026-11-01T10:00:00Z" }), narration(2), user(3, "Next real request", { ts: "2026-11-01T11:00:00Z" })], { role: "assistant" });
      const feed = { id: "fictional-feed", conversation: "fictional-chat", kind: "notice" as const, at: "2026-11-01T09:00:00Z", body: { text: "Fictional prior notice" } };
      const shown = displayLines(lines, [feed]);
      expect(shown.map((l) => l.kind)).toEqual(["day", "feed", "chat", "chat"]);
      expect(shown[2].kind === "chat" && shown[2].line.kind).toBe("supervision");
      const withoutFeed = displayLines(lines, []);
      expect(withoutFeed.map((l) => l.kind)).toEqual(["day", "chat", "chat"]);
    });
    it("recognizes the fixed markers, new levels and legacy triage without hiding real users", () => {
      expect(parseInjected(raw)).toMatchObject({ state: "supervise", level: "triage" });
      expect(parseInjected(raw.replace('level="triage"', 'level="user"'))).toMatchObject({ level: "user" });
      expect(parseInjected(raw.replace('<persona-supervision level="triage" />\n', ""))).toMatchObject({ level: "triage" });
      // Since batches the tag carries the batch id; the legacy tag without it reads the same.
      expect(parseInjected(raw.replace('level="triage" />', 'level="user" batch="relay-0123abcd" />'))).toMatchObject({ state: "supervise", level: "user" });
      expect(parseInjected(raw.replace('level="triage" />', 'level="triage" batch="relay-0123abcd" />'))).toMatchObject({ state: "supervise", level: "triage" });
      expect(parseInjected(raw.replace('level="triage" />', 'level="user" />'))).toMatchObject({ state: "supervise", level: "user" });
      expect(parseInjected(raw.split("\n")[0])).toBeNull();
      expect(parseInjected('A real request\n<persona-supervision level="user" />')).toBeNull();
      expect(injectedOf(user(1, raw, { client_msg_id: "fictional-message" }))).toBeNull();
      expect(injectedOf(user(1, raw, { from: "fictional-agent" }))).toBeNull();
      expect(chatLines([user(1)], { role: "assistant" })[0].kind).toBe("supervision");
      expect(chatLines([user(1, raw, { injected: { kind: "system", state: "supervise", line: "Check tasks" } })], { role: "assistant" })[0].kind).toBe("supervision");
      expect(chatLines([user(1, raw, { injected: { kind: "system", state: "supervise", level: "user", line: "Check tasks" } })], { role: "assistant" })[0].kind).toBe("segment");
      expect(chatLines([user(1, raw.replace('level="triage"', 'level="user"'))], { role: "assistant" })[0].kind).toBe("segment");
    });

    it("uses a relay's structured source when its text quotes a legacy supervision header", () => {
      const source = { kind: "conversation", title: "Release review" };
      const relay = user(1, raw.replace('level="triage"', 'level="user"'), { source });
      const [line] = chatLines([relay, narration(2)], { role: "main" });
      expect(line).toMatchObject({ kind: "segment", seg: { user: { source, rawInput: [relay] } } });
      expect(segments([relay])[0].user?.injected).toBeUndefined();

      const injected = { kind: "system", state: "supervise", level: "user", line: "Check tasks" } as const;
      expect(chatLines([{ ...relay, injected }, narration(2)], { role: "main" })[0]).toMatchObject({ kind: "segment", seg: { user: { injected } } });
    });

    it("preserves every original input block and its images before display parsing", () => {
      const original = `<persona-context kind="context">Fictional snapshot</persona-context>\n${raw}`;
      const image: Item = { id: "u1#1", seq: 1, role: "user", kind: "image", image: { mime: "image/png", lazy: true } };
      const more = user(1, "Extra fictional details", { id: "u1#2" });
      const [seg] = segments([user(1, original), image, more, answer(2)]);
      expect(seg.user?.rawInput?.map((i) => i.id)).toEqual(["u1#0", "u1#1", "u1#2"]);
      expect(seg.user?.rawInput?.[0].text).toBe(original);
      expect(seg.user?.images).toEqual([image]);
      const lines = chatLines([user(1, original), image, more, answer(2)], { role: "assistant" });
      expect(lineOfItem(lines, [], more.id)).toBe(lines[0].id);
      expect(lineOfItem(lines, [], image.id)).toBe(lines[0].id);
    });

    it("separates queued supervision from prior work and later real messages, including their images", () => {
      const use = call(2, "Read");
      const later = user(6, "A new real request", { queued: true, client_msg_id: "fictional-next" });
      const image: Item = { id: "u6#1", seq: 6, role: "user", kind: "image", image: { mime: "image/png", lazy: true } };
      const lines = chatLines([user(1, "First real request"), use, user(3, raw, { queued: true }), narration(4), later, image, answer(7)], { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "supervision", "segment"]);
      const last = lines[2];
      expect(last.kind === "segment" && last.seg.user?.text).toBe(later.text);
      expect(last.kind === "segment" && last.seg.user?.images).toEqual([image]);
      const quiet = lines[1];
      expect(quiet.kind === "supervision" && lineOfItem(quiet.lines, [], later.id)).toBeUndefined();
    });

    it("keeps recap-split continuation segments in one round and promotes all of them together", () => {
      const recap: Item = { id: "recap#0", seq: 3, role: "system", kind: "recap", text: "Fictional continuation recap" };
      const use = call(4, "Read");
      const items = [user(1), answer(2, "Fictional interim reply"), recap, use, result(5, use), answer(6), user(7, "A new real request", { queued: true })];
      const lines = chatLines(items, { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["supervision", "segment"]);
      expect(lines[0].kind === "supervision" && lines[0].lines.map((l) => l.kind)).toEqual(["segment", "recaps", "segment"]);
      const notify = call(4, "mcp__persona__notify_user");
      expect(chatLines([...items.slice(0, 3), notify, result(5, notify), ...items.slice(5)], { role: "assistant" }).map((l) => l.kind)).toEqual(["segment", "recaps", "segment", "segment"]);
      const [live] = chatLines(items.slice(0, 3), { live: true, role: "assistant" });
      expect(live.kind).toBe("supervision");
      expect(live.kind === "supervision" && live.live).toBe(true);
      expect(live.kind === "supervision" && live.lines.at(-1)?.id).toBe("live");
    });

    it("keeps interruption and the last reply inside the complete quiet trace", () => {
      const stop: Item = { id: "n3#0", seq: 3, role: "system", kind: "notice", text: "已中断" }; // i18n-ignore: transcript interrupt marker
      const [line] = chatLines([user(1), answer(2), stop], { role: "assistant" });
      expect(line.kind).toBe("supervision");
      expect(line.kind === "supervision" && line.lines.map((l) => l.kind)).toEqual(["segment", "notice"]);
    });

    it.each(["notify_user", "ask_user", "mcp__persona__notify_user", "mcp__persona__ask_user"])("tracks pending %s through success and failure", (name) => {
      const use = call(2, name);
      const [pending] = chatLines([user(1), use], { live: true, role: "assistant" });
      expect(pending.kind).toBe(name.endsWith("ask_user") ? "segment" : "supervision");
      expect((pending.kind === "supervision" || pending.kind === "segment") && pending.live).toBe(true);
      expect(chatLines([user(1), use, result(3, use)], { role: "assistant" })[0].kind).toBe("segment");
      expect(chatLines([user(1), use, result(3, use, "unavailable", true)], { role: "assistant" })[0].kind).toBe("supervision");
    });

    it("treats an unrecognised tool call and its JSON receipt as work that reaches nobody", () => {
      const use = call(2, "mcp__persona__fictional_finish", { visibility: "user", summary: "Requested user visibility" });
      for (const text of ['{"visibility":"user","summary":"Fictional","level":"user"}', "not JSON"]) {
        expect(chatLines([user(1), use, result(3, use, text), answer(4)], { role: "assistant" })[0].kind).toBe("supervision");
      }
      for (const name of ["fictional_finish", "mcp__persona__fictional_finish", "mcp__fictional__notify_user"]) {
        expect(supervisionTool(name)).toBeUndefined();
      }
    });

    it.each([
      ["accept", { accept: { evidence: [{ criterion: 1, proof: "fictional" }] } }, true],
      ["escalate", { escalate: { question: "Which one?", options: [], recommend: "A" } }, true],
      ["close cannot", { close: { outcome: "cannot", why: "fictional" } }, true],
      ["close unwanted", { close: { outcome: "unwanted", why: "fictional" } }, false],
      ["a plan's close", { todo_id: "plan_fictional", close: { outcome: "cannot", why: "fictional" } }, false],
      ["rework", { rework: { gaps: ["fictional"] } }, false],
      ["wait", { wait: { for: "fictional", until: "1d" } }, false],
      ["an older transcript's accepted", { verdict: "accepted" }, true],
      ["an older transcript's needs_user", { verdict: "needs_user" }, true],
      ["an older transcript's rework", { verdict: "rework" }, false],
    ] as const)("keeps successful task_review %s consistent with fold promotion", (_, input, shown) => {
      const use = call(2, "mcp__persona__task_review", input);
      expect(chatLines([user(1), use, result(3, use)], { role: "assistant" })[0].kind).toBe(shown ? "segment" : "supervision");
      expect(chatLines([user(1), use, result(3, use, "error", true)], { role: "assistant" })[0].kind).toBe("supervision");
    });

    it("associates a late result with its call rather than the next real user's turn", () => {
      const use = call(2, "notify_user");
      const lines = chatLines([user(1), use, user(3, "Next real request", { queued: true }), result(4, use), answer(5)], { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "segment"]);
      expect(lines[0].kind === "segment" && lines[0].seg.steps[0].kind === "tool" && lines[0].seg.steps[0].result?.id).toBe("r4#0");
    });

    it("rebuilds visibility after reverse-order paged merges and keeps stable line ids", () => {
      const use = call(2, "notify_user");
      let page = mergeItems([], [result(3, use), answer(4), user(5, "Next real request", { queued: true })]);
      expect(chatLines(page, { role: "assistant" }).map((l) => l.kind)).toEqual(["segment", "segment"]); // no anchor means no invented triage
      page = mergeItems(page, [user(1), use, result(3, use)]);
      expect(chatLines(page, { role: "assistant" }).map((l) => l.kind)).toEqual(["segment", "segment"]);
      expect(chatLines(page, { role: "assistant" })[0].id).toBe("seg:u1#0");
    });

    it("retains authoritative folded promotion through partial overlap, replacement and later quiet tool calls", () => {
      let page = mergeItems([], [user(1), fold(true), answer(6)]);
      expect(chatLines(page, { role: "assistant" })[0].kind).toBe("segment");
      const read = call(2, "Read");
      page = mergeItems(page, [read]);
      expect(page.some((i) => i.kind === "fold")).toBe(false);
      expect(chatLines(page, { role: "assistant" })[0].kind).toBe("segment");
      const grep = call(4, "Grep");
      page = mergeItems(page, [read, result(3, read), grep, result(5, grep)]);
      expect(chatLines(page, { role: "assistant" })[0].kind).toBe("segment");
      expect(chatLines(mergeItems([], [user(1), fold()]), { role: "assistant" })[0].kind).toBe("supervision");
      expect(chatLines(page, { role: "assistant" }).map((l) => l.id)).toEqual(["seg:u1#0"]);
    });

    it("shows a round whose reply draws the owner a card, and only a real one", () => {
      const view = '{"fallback":"Choose","sections":[{"items":[{"type":"button","title":"Yes","action":{"id":"yes","reply":"Choose yes"}}]}]}';
      const card = answer(4, "Which fictional release?\n```persona-view\n" + view + "\n```\n");
      // no stamp (a live page never receives it), and an archived stamp from before the hub counted cards
      expect(chatLines([user(1), narration(2), card], { role: "assistant" })[0].kind).toBe("segment");
      expect(chatLines([user(1, raw, { turn_visibility: "archived" }), card], { role: "assistant" })[0].kind).toBe("segment");
      const [main] = chatLines([user(1, raw, { turn_visibility: "archived" }), card], { role: "main" });
      expect(main.kind).toBe("segment");
      // an example inside another code block and prose that only names one do not count
      const nested = answer(4, "An example:\n````markdown\n```persona-view\n" + view + "\n```\n````\n");
      const prose = answer(4, "No persona-view card is needed for the fictional release.");
      for (const reply of [nested, prose]) {
        expect(chatLines([user(1), reply], { live: true, role: "assistant" })[0].kind).toBe("supervision");
        const [line] = chatLines([user(1, raw, { turn_visibility: "archived" }), reply], { role: "main" });
        expect(line.kind).toBe("segment");
        expect(line.kind === "segment" && line.seg.answer?.text).toBe(reply.text);
      }
    });
  });

  describe("a supervisor Agent's digests in its own chat", () => {
    const digest = (head: string) => `${head}\n\n1. "Write the fictional parser" (td_1): the hub judged it finished and it waits for your review\n   Done when: tests pass\n`;
    const current = digest("Persona · supervision: 2 of your to-do's tasks need you. This message is not from the user.");
    const earlier = digest("Persona · supervision: 1 of the worker tasks you handed out with task_plan need you. This message is not from the user.");

    it("recognizes the digest's first line as routine triage, also behind a context block", () => {
      expect(parseInjected(current)).toEqual({ kind: "system", state: "supervise", level: "triage", line: "督办：2 个派出去的任务要处理" });
      expect(parseInjected(earlier)).toMatchObject({ state: "supervise", level: "triage", line: "督办：1 个派出去的任务要处理" });
      expect(parseInjected(`<persona-context>\nFictional snapshot\n</persona-context>\n${current}`)?.state).toBe("supervise");
      for (const text of ["Persona · supervision: none of your tasks need you", "A real request\nPersona · supervision: 2 of your to-do's tasks need you.", "persona · supervision: 2 of them"]) {
        expect(parseInjected(text)).toBeNull();
      }
      expect(injectedOf(user(1, current, { client_msg_id: "fictional-message" }))).toBeNull();
    });

    it("keeps each supervision round as a native top-level segment in the supervisor Agent's own chat while preserving folding in non-supervisor Agent chats", () => {
      const review = call(2, "mcp__persona__task_review", { accept: { evidence: [{ criterion: 1, proof: "fictional" }] } });
      const round = [user(1, current), review, result(3, review), answer(4, "Accepted the fictional parser."), user(5, "A real request", { client_msg_id: "fictional-next" }), answer(6)];
      const lines = chatLines(round, { role: "supervisor" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "segment"]);
      const [first] = lines;
      expect(first.kind === "segment" && first.seg.user?.source?.kind).toBe("supervision");
      expect(first.kind === "segment" && first.seg.user?.rawInput?.[0]?.text).toBe(current);
      expect(first.kind === "segment" && first.seg.answer?.text).toBe("Accepted the fictional parser.");
      // historical supervisor transcripts with canonical worker_supervise digest stay native even without live supervisor metadata
      expect(chatLines(round, { role: "agent" }).map((l) => l.kind)).toEqual(["segment", "segment"]);
      // a Persona side conversation keeps its own rule: the accepted review and the reply are shown
      expect(chatLines(round, { role: "assistant" }).map((l) => l.kind)).toEqual(["segment", "segment"]);
      // supervisor session keeps both triage and user marks top-level, live or finished
      const marked: Injected = { kind: "system", state: "supervise", level: "triage", line: "督办：2 个派出去的任务要处理" };
      expect(chatLines([user(1, current, { injected: marked }), answer(2)], { role: "supervisor" })[0].kind).toBe("segment");
      expect(chatLines([user(1, current, { injected: { ...marked, level: "user" } }), answer(2)], { role: "supervisor" })[0].kind).toBe("segment");
      const [live] = chatLines([user(1, current, { injected: marked }), review], { live: true, role: "supervisor" });
      expect(live).toMatchObject({ kind: "segment", live: true, seg: { user: { source: { kind: "supervision" } } } });
      // non-supervisor Agent chat receiving a non-worker_supervise supervision round keeps existing agent folding behavior
      expect(chatLines([user(1, raw), answer(2)], { role: "agent" })[0].kind).toBe("supervision");
      expect(chatLines([user(1, raw.replace("triage", "user")), answer(2)], { role: "agent" })[0].kind).toBe("segment");
    });
  });

  it("matches a fresh projection as a live question settles, its round archives, and the owner sends again", () => {
    const open = { live: true, role: "assistant" } as const;
    const settled = { live: false, role: "assistant" } as const;
    const input = user(3);
    const ask = call(4, "mcp__persona__ask_user");
    const start = [user(1, "Check the sample", { client_msg_id: "owner-first" }), answer(2), input, ask];
    const live = presentChat(start, open);
    expect(live.lines.map((line) => line.kind)).toEqual(["segment", "segment"]);

    const answered = [...start, result(5, ask), answer(6)];
    const afterAnswer = presentChat(answered, open, live);
    expect(afterAnswer.lines).toEqual(chatLines(answered, open));
    expect(afterAnswer.lines[0]).toBe(live.lines[0]);
    expect(afterAnswer.lines[1]).toMatchObject({ kind: "segment", seg: { steps: [{ kind: "tool", result: answered[4] }] } });

    const archived: Item[] = [start[0], start[1], { ...input, turn_visibility: "archived" }, ...answered.slice(3)];
    const afterArchive = presentChat(archived, settled, afterAnswer);
    expect(afterArchive.lines).toEqual(chatLines(archived, settled));
    expect(afterArchive.lines[1]).toMatchObject({ kind: "supervision", live: false });

    const followup = [...archived, user(7, "Another sample", { client_msg_id: "owner-next" }), answer(8)];
    const next = presentChat(followup, settled, afterArchive);
    expect(next.lines).toEqual(chatLines(followup, settled));
    expect(next.lines.map((line) => line.kind)).toEqual(["segment", "supervision", "segment"]);
    expect(next.lines[2]).toMatchObject({ kind: "segment", seg: { user: { text: "Another sample", client_msg_id: "owner-next" } } });
  });

  describe("where a supervision round goes", () => {
    const internal = { kind: "supervision", origin: { kind: "supervision", transport: "relay", visibility: "internal", notify: "silent" } } as const;
    const marked = user(1, "Check the fictional release.", { source: internal });
    const work = call(2, "Read");
    const placed = (role: ConversationRole, items: Item[], live = false) => chatLines(items, { role, live }).map((line) =>
      line.kind === "supervision" ? "fold" : line.kind);

    it.each<[ConversationRole, string[]]>([["main", ["segment"]], ["persona", []], ["unresolved", ["segment"]], ["assistant", ["fold"]], ["agent", ["fold"]], ["supervisor", ["segment"]]])(
      "%s: a round that says nothing goes the same way running and finished", (role, where) => {
        expect(placed(role, [marked, work], true)).toEqual(where);
        expect(placed(role, [marked, work, result(3, work)])).toEqual(where);
        expect(placed(role, [{ ...marked, turn_visibility: "archived" }, work, result(3, work), answer(4, "SILENT")])).toEqual(where);
      });

    it("draws a Main round with its input, while it runs and once it ends", () => {
      const round = [{ ...marked, turn_visibility: "archived" as const }, work, result(3, work), answer(4)];
      for (const live of [true, false]) {
        const [line] = chatLines(round, { role: "main", live });
        expect(line).toMatchObject({ kind: "segment", live, seg: { user: { source: internal, rawInput: [round[0]] } } });
        expect(line.kind === "segment" && line.seg.supervision).toBeUndefined();
      }
      expect(placed("assistant", round)).toEqual(["fold"]);
    });

    it("shows Main a round that reached the owner, is asking them, or was cut off by an error", () => {
      const ask = call(3, "mcp__persona__ask_user", { question: "Release now?" });
      expect(placed("main", [{ ...marked, turn_visibility: "shown" }, work, result(3, work), answer(4)])).toEqual(["segment"]);
      expect(placed("main", [marked, ask], true)).toEqual(["segment"]);
      const failed = answer(4, "API Error: 401 authentication_error");
      expect(placed("main", [marked, work, result(3, work), failed])).toEqual(["segment", "apiError"]);
      expect(placed("main", [marked, work, result(3, work), failed], true)).toEqual(["segment", "apiError"]);
    });
  });
});

describe("unhandled events", () => {
  isolateBlock();

  describe("unhandled protocol event notices in chatLines", () => {
    it("keeps passive and historical low-risk unknown_event notices folded inside the work segment", () => {
      const items: Item[] = [
        { id: "u1", seq: 1, role: "user", kind: "text", text: "Run checks" },
        {
          id: "n-frame", seq: 2, role: "system", kind: "notice",
          facets: {
            native: { agent: "codex", type: "malformed_frame" },
            notice: { code: "unknown_event", severity: "warning", args: { method: "", type: "malformed_frame", reason: "malformed_frame" } },
          },
        },
        {
          id: "n-vcs", seq: 3, role: "system", kind: "notice",
          facets: {
            native: { agent: "claude", type: "system.vcs_state_changed" },
            notice: { code: "unknown_event", severity: "warning", args: { event_kind: "system.vcs_state_changed", reason: "unrecognized_system_subtype" } },
          },
        },
        {
          id: "n-info", seq: 4, role: "system", kind: "notice",
          facets: {
            native: { agent: "codex", type: "future/notification" },
            notice: { code: "unknown_event", severity: "info", args: { event: "future/notification", reason: "unknown_notification" } },
          },
        },
        { id: "t1", seq: 5, role: "assistant", kind: "tool_use", tool_use_id: "call-1", tool_name: "Bash", tool_input: { command: "pwd" } },
        { id: "r1", seq: 6, role: "user", kind: "tool_result", tool_use_id: "call-1", text: "/work" },
        { id: "a1", seq: 7, role: "assistant", kind: "text", text: "Checks passed." },
      ];

      const lines = chatLines(items, { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment"]);
      const seg = lines[0].kind === "segment" ? lines[0].seg : undefined;
      expect(seg?.answer?.text).toBe("Checks passed.");
      expect(seg?.steps.filter((s) => s.kind === "notice").map((s) => s.id)).toEqual(["n-frame", "n-vcs", "n-info"]);
    });

    it("surfaces unhandled interactive requests as top-level trailing notices outside the folded work segment", () => {
      const items: Item[] = [
        { id: "u1", seq: 1, role: "user", kind: "text", text: "Deploy changes" },
        { id: "t1", seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call-1", tool_name: "Bash", tool_input: { command: "deploy" } },
        {
          id: "n-req", seq: 3, role: "system", kind: "notice",
          facets: {
            native: { agent: "codex", type: "future/requestApproval" },
            notice: {
              code: "unknown_event",
              severity: "warning",
              args: { harness: "codex", event: "future/requestApproval", reason: "unknown_server_request" },
            },
          },
        },
      ];

      const lines = chatLines(items, { role: "assistant" });
      expect(lines.map((l) => l.kind)).toEqual(["segment", "notice"]);
      expect(lines[1].kind === "notice" ? lines[1].item.id : "").toBe("n-req");
    });
  });
});

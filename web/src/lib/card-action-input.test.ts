import { describe, expect, it } from "vitest";
import { hasUiActionContext, isCardActionItem, isCardActionText, wrapUiActionPrompt } from "./card-action-input";
import { formatPersonaEnvelope } from "./injected";
import { lastEditablePrompt } from "./rewind";
import { chatLines, presentChat, presentSegments } from "./chat-lines";
import { segments } from "./turn-segments";
import { shownUndelivered } from "./undelivered";
import { awaitingTurn } from "../views/chat/dock";
import type { Item } from "./types";

describe("card-action-input and bubble-free turn projection", () => {
  it("recognises a structured action with new prose and leaves owner and A2A quotations alone", () => {
    const authored = '<persona-context kind="message-source">{"kind":"system","author":"persona"}</persona-context>\n';
    const action = formatPersonaEnvelope({ v: 1, id: "action", channel: "system", kind: "card_action" }, "Choose option B.");
    const card = authored + action;
    const owner = '<persona-context kind="message-source">{"author":"user"}</persona-context>\n';
    const quotedAction = 'Example:\n<persona-action view="v" action="b">{"values":{}}</persona-action>';
    const peer = formatPersonaEnvelope({ v: 1, id: "peer", channel: "a2a", kind: "peer_message" }, quotedAction);
    const item = (text: string): Item => ({ id: "u1", seq: 1, role: "user", kind: "text", text, client_msg_id: "opaque-delivery" });
    expect(isCardActionItem(item(card))).toBe(true);
    expect(segments([item(card)])[0]).toMatchObject({ actionInput: { client_msg_id: "opaque-delivery" } });
    for (const text of [action, owner + card, peer]) {
      expect(isCardActionText(text)).toBe(false);
      expect(isCardActionItem(item(text))).toBe(false);
    }
    expect(hasUiActionContext('<jarvis-context kind="ui-action">card</jarvis-context>\nChoose a plan')).toBe(true);
  });

  it("recognises persona-action, triage work answers, ask_todo decisions, ask_later answers, and ui-action prompts", () => {
    expect(isCardActionText('选 B：队列加去重\n<persona-action view="msg-1/0" action="choose-b">{"values":{}}</persona-action>')).toBe(true);
    expect(isCardActionText(wrapUiActionPrompt("把这个待办交给助手处理：todo_123"))).toBe(true);
    expect(hasUiActionContext(wrapUiActionPrompt("准备会议"))).toBe(true);

    // work_* (agents/answer.md) current English and legacy Chinese
    expect(isCardActionText("My answers to your questions above:\n- Which database? → Postgres")).toBe(true);
    expect(isCardActionText("关于你上面的问题，我的回答：\n- 用哪个库？ → Postgres")).toBe(true);
    expect(isCardActionText("The assistant answered your earlier questions for me. I am changing those answers now:\n- Env? → Prod\nContinue according to my answers.")).toBe(true);

    // ask_todo (assistant/ask_answer.md) decision
    const askTodoDecision = [
      "🔔 At 12-02 08:00 you asked the user a question; nobody answered in time and it became the to-do ask_1. You asked:",
      "- Ship today?",
      "The user recorded a decision on this to-do:",
      "- Ship today? → Ship after fast checks",
      "The to-do is closed. Carry on as the user decided, and tell the user briefly what you did and what is still theirs to do.",
      "(This is a notice from Persona, not a message the user sent here.)",
    ].join("\n");
    expect(isCardActionText(askTodoDecision)).toBe(true);

    // Plain user text and userSourceSentinel-protected quotes stay visible as user messages
    expect(isCardActionText("帮我看下为什么 CI 挂了")).toBe(false);
    expect(isCardActionText("My answers to your questions above:\nJust kidding, let's talk first.")).toBe(false);
    expect(
      isCardActionText(
        '<persona-context kind="message-source">{"author":"user"}</persona-context>\n' +
          '选 B\n<persona-action view="v" action="b">{"values":{}}</persona-action>',
      ),
    ).toBe(false);
  });

  it("keeps typed card quotations visible while replaying historical and marked actions", () => {
    const receipt = 'Choose option B.\n<persona-action view="example" action="choose-b">{"values":{}}</persona-action>';
    const legacy: Item = { id: "card-quote", seq: 1, role: "user", kind: "text", text: receipt };
    const typed: Item = { ...legacy, client_msg_id: "example-input", facets: { input: { via: "typed" } } };
    for (const text of [receipt, wrapUiActionPrompt("Choose option B."), "My answers to your questions above:\n- Which option? → B"]) {
      const entry = { ...typed, text };
      expect(isCardActionItem(entry)).toBe(false);
      expect(segments([entry])[0].user?.rawInput).toEqual([entry]);
    }
    expect(segments([legacy])[0].actionInput?.rawInput).toEqual([legacy]);

    const previousView = { ...typed, client_msg_id: "view-reply-0123456789abcdef0123456789abcdef" };
    expect(isCardActionItem(previousView)).toBe(true);
    expect(isCardActionItem({ ...previousView, text: "Choose option B." })).toBe(false);
    expect(isCardActionItem({ ...previousView, source: { kind: "system" } })).toBe(false);
    expect(isCardActionItem({ ...typed, client_msg_id: "view-reply-quoted" })).toBe(false);
    const owner = '<persona-context kind="message-source">{"author":"user"}</persona-context>\n';
    expect(isCardActionItem({ ...previousView, text: owner + receipt })).toBe(false);
    const stamp = '<persona-context kind="message-source">{"kind":"system","author":"persona"}</persona-context>\n';
    const marked: Item = {
      ...previousView,
      text: stamp + formatPersonaEnvelope({ v: 1, id: previousView.client_msg_id, channel: "system", kind: "card_action" }, receipt),
      injected: { kind: "system", state: "ask_answered", title: "Choose option B.", line: "Choice saved" },
    };
    expect(segments([marked])[0].actionInput?.rawInput).toEqual([marked]);
    expect(isCardActionItem({ ...marked, client_msg_id: "action", text: "Plain action prose.", source: { kind: "system" } })).toBe(true);
    expect(isCardActionItem({ ...previousView, injected: { kind: "system", state: "ask_expired", line: "Card expired" } })).toBe(false);
  });

  it("projects card selections into segments without UserMessage while keeping turn awaiting, usage, rewind, and undelivered clean", () => {
    const now = new Date().toISOString();
    const items: Item[] = [
      { id: "u1", seq: 1, role: "user", kind: "text", text: "给我三个重构方案", ts: now },
      { id: "a1", seq: 2, role: "assistant", kind: "text", text: "方案如下：\n```persona-view\n{\"fallback\":\"方案\",\"sections\":[]}\n```\n", ts: now },
      {
        id: "u2",
        seq: 3,
        role: "user",
        kind: "text",
        client_msg_id: "view-reply-abc",
        text: '选方案二\n<persona-action view="a1/0" action="opt-2">{"values":{"scope":"web"}}</persona-action>',
        ts: now,
      },
    ];

    // Before assistant reply arrives, segment exists for awaitingTurn without a user bubble
    const pendingSegs = segments(items);
    expect(pendingSegs).toHaveLength(2);
    expect(pendingSegs[0].user?.text).toBe("给我三个重构方案");
    expect(pendingSegs[1].user).toBeUndefined();
    expect(pendingSegs[1].actionInput?.client_msg_id).toBe("view-reply-abc");
    expect(awaitingTurn(pendingSegs[1], "idle", Date.parse(now) + 500)).toBe(true);

    // Once assistant reply lands, it streams directly in that turn with no user bubble
    const withReply: Item[] = [
      ...items,
      { id: "a2", seq: 4, role: "assistant", kind: "text", text: "收到，已按方案二（web）执行。", ts: now },
    ];
    const lines = chatLines(withReply, { role: "assistant" });
    expect(lines).toHaveLength(2);
    expect(lines[1].kind === "segment" && lines[1].seg.user).toBeUndefined();
    expect(lines[1].kind === "segment" && lines[1].seg.answer?.text).toBe("收到，已按方案二（web）执行。");

    // Up-arrow recall ignores synthetic card actions; undelivered bubbles ignore view-reply entries
    expect(lastEditablePrompt(items)).toBeNull();
    expect(isCardActionItem(items[2])).toBe(true);
    expect(
      shownUndelivered(
        {
          undelivered: [
            { id: "view-reply-abc", text: items[2].text!, at: now, state: "retrying" } as never,
            { id: "real-msg", text: "普通手打消息", at: now, state: "retrying" } as never,
          ],
        },
        [],
      ).map((m) => m.id),
    ).toEqual(["real-msg"]);
  });

  it("keeps a card-action turn bubble-free across a closed history checkpoint", () => {
    const input = (seq: number, text: string): Item => ({ id: `u${seq}`, seq, role: "user", kind: "text", text });
    const reply = (seq: number, text: string): Item => ({ id: `a${seq}`, seq, role: "assistant", kind: "text", text });
    const first = [input(1, "First message"), reply(2, "First reply"), input(3, "Next message"), reply(4, "Next reply")];
    const action = { ...input(5, wrapUiActionPrompt("Choose a plan")), client_msg_id: "view-reply-plan" };
    const followup = [...first, action, reply(6, "Plan chosen"), input(7, "Continue")];
    const opts = { live: true, role: "assistant" } as const;
    const raw = presentSegments(first);
    const rendered = presentChat(first, opts);
    const nextRaw = presentSegments(followup, raw);
    const next = presentChat(followup, opts, rendered);

    expect(nextRaw.segments).toEqual(segments(followup));
    expect(next.lines).toEqual(chatLines(followup, opts));
    expect(nextRaw.segments[0]).toBe(raw.segments[0]);
    expect(next.lines[0]).toBe(rendered.lines[0]);
    expect(nextRaw.segments[2].user).toBeUndefined();
    expect(nextRaw.segments[2].actionInput?.client_msg_id).toBe("view-reply-plan");
    expect(nextRaw.checkpoint?.from).toBe(6);
  });
});

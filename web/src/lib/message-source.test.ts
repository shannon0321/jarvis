import { describe, expect, it } from "vitest";
import { chatLines } from "./chat-lines";
import { inputOrigin, isOwnMessage, isRolloverBriefInput, isSupervisionInput } from "./turn-input";
import { segments } from "./turn-segments";
import { navRailTicks } from "./nav-rail";
import { isRolloverBriefSource, sourceKey, sourceOf } from "./message-source";
import type { Item } from "./types";
import { isEcho } from "./echo";
import { isVisibleExchange } from "./visible-exchanges";

const item = (seq: number, extra: Partial<Item> = {}): Item => ({ id: `${seq}#0`, seq, role: "user", kind: "text", text: "Report ready", ...extra });
const source = { kind: "conversation", conversation_id: "test-source", title: "Build review" };
const relay = '<persona-context kind="context" title="来自对话「Build review」" url="">\n这条消息不是用户本人发的，是 Persona 的另一段对话（test-source）用 conversation_send 发来的，第 1 跳（最多 3 跳）。\n按里面说的做。要把结果告诉那段对话就用 conversation_send 发回 test-source；只是确认收到就不要回，免得两段对话来回发。\n</persona-context>\nReport ready'; // i18n-ignore: canonical hub relay data

describe("message provenance", () => {
  it.each(["conversation", "patrol", "followup", "supervision", "future-kind"])("keeps %s out of user bubbles and navigation", (kind) => {
    const input = item(1, { source: { ...source, kind } });
    expect(isOwnMessage(segments([input])[0].user!)).toBe(false);
    expect(navRailTicks(chatLines([input], { role: "assistant" }))).toEqual([]);
  });

  it("preserves the model role and derives legacy relay identity", () => {
    const input = item(1, { text: relay });
    const msg = segments([input])[0].user!;
    expect(input.role).toBe("user");
    expect(msg.source).toEqual(source);
    expect(msg.text).toBe("Report ready");
  });

  it("a source message cannot settle a user's identical pending message", () => {
    const msg = segments([item(1, { source })])[0].user!;
    expect(isEcho({ id: "pending", text: msg.text, images: [], at: 0 }, msg)).toBe(false);
  });

  it("an app user's quoted machine metadata stays a user after cache hydration", () => {
    const text = '<persona-context kind="message-source" title="">{"author":"user"}</persona-context>\n' + relay;
    const msg = segments([item(1, { text })])[0].user!;
    expect(msg.source).toBeUndefined();
    expect(isOwnMessage(msg)).toBe(true);
  });

  it("does not infer provenance from an app user's quoted relay", () => {
    const msg = segments([item(1, { text: relay, client_msg_id: "test-user" })])[0].user!;
    expect(msg.source).toBeUndefined();
    expect(isOwnMessage(msg)).toBe(true);
  });

  it("keeps a typed transcript row authored by the owner even when it quotes exact relay markup", () => {
    const typed = { facets: { input: { via: "typed" } } };
    const durable = '<persona-context kind="message-source">{"kind":"conversation","conversation_id":"test-source"}</persona-context>\nReport ready';
    for (const text of [relay, durable]) {
      const legacy = item(1, { text });
      const modern = { ...legacy, ...typed };
      expect(segments([legacy])[0].user?.source?.conversation_id).toBe("test-source");
      expect(isOwnMessage(segments([modern])[0].user!)).toBe(true);
      expect(sourceOf({ ...modern, source }, null)).toBe(source);
    }
    const injected = { kind: "system", state: "supervise", line: "Task update" };
    expect(sourceOf({ ...item(1, { text: durable }), ...typed, injected }, injected)).toEqual({ kind: "supervision" });
  });

  it("uses a machine marker, not only a context title", () => {
    const input = item(1, { text: '<persona-context kind="context" title="来自对话「Build review」" url="">Quoted by user</persona-context>\nHello' }); // i18n-ignore: quoted context fixture
    expect(segments([input])[0].user?.source).toBeUndefined();
  });

  it.each([
    ["not leading", "Explain this quotation.\n" + relay],
    ["mismatched reply id", relay.replace("发回 test-source", "发回 another-source")],
    ["incomplete template", relay.replace(/按里面说的做。[^\n]+\n/, "")],
  ])("does not infer %s as a source", (_, text) => {
    const msg = segments([item(1, { text })])[0].user!;
    expect(msg.source).toBeUndefined();
    expect(isOwnMessage(msg)).toBe(true);
  });

  it("recognizes the English relay that tells its receiver to answer with agent_send", () => {
    const current = '<persona-context kind="context" title="From the conversation “Build review”" url="">\nThe user did not send this message: another Persona conversation (test-source) sent it with agent_send, hop 1 of at most 3.\nDo what it says. To tell that conversation the result, send it back to test-source with agent_send; do not reply just to acknowledge, so the two conversations do not message back and forth.\n</persona-context>\nReport ready';
    expect(segments([item(1, { text: current })])[0].user?.source).toEqual(source);
  });

  it("recognizes a complete legacy conversation_new opening", () => {
    const msg = segments([item(1, { text: relay.replace("用 conversation_send", "用 conversation_new") })])[0].user!;
    expect(msg.source).toEqual(source);
  });

  it("reads durable metadata without relying on an Item.source from the hub", () => {
    const text = '<persona-context kind="message-source" title="">' + JSON.stringify({ ...source, kind: "patrol" }) + '</persona-context>\nReport ready';
    expect(segments([item(1, { text })])[0].user?.source).toEqual({ ...source, kind: "patrol" });
  });

  it("does not skip malformed outer metadata to guess a nested relay", () => {
    const text = '<persona-context kind="message-source" title="">{invalid}</persona-context>\n' + relay;
    const msg = segments([item(1, { text })])[0].user!;
    expect(msg.source).toBeUndefined();
    expect(isOwnMessage(msg)).toBe(true);
  });

  it("prefers explicit source over the injected fallback", () => {
    expect(sourceOf(item(1, { source }), { kind: "followup", state: "daily", line: "Scheduled" })).toEqual(source);
  });

  it.each(["daily", "interval", "once", "wake"])("maps old followup %s metadata", (state) => {
    expect(sourceOf(item(1), { kind: "followup", state, title: "Review", line: "Scheduled" })?.kind).toBe(["daily", "interval"].includes(state) ? "patrol" : "followup");
  });

  it("does not mistake an agent peer name for a conversation id", () => {
    expect(sourceOf(item(1, { from: "Build peer" }), null)).toBeUndefined();
  });

  it("suppresses only consecutive labels, retaining separate messages", () => {
    const input = [item(1, { source }), item(2, { source })];
    const msgs = chatLines(input, { role: "assistant" }).flatMap((line) => line.kind === "segment" ? [line.seg.user!] : []);
    expect(msgs).toHaveLength(2);
    expect(msgs.map((msg) => msg.continuedSource)).toEqual([false, true]);
  });

  it("resets a source label after a reply, user input, or a different conversation", () => {
    const input = [item(1, { source }), item(2, { role: "assistant" }), item(3, { source }), item(4), item(5, { source }), item(6, { source: { ...source, conversation_id: "different" } })];
    const msgs = chatLines(input, { role: "assistant" }).flatMap((line) => line.kind === "segment" && line.seg.user?.source ? [line.seg.user] : []);
    expect(msgs.every((msg) => !msg.continuedSource)).toBe(true);
    expect(sourceKey(source)).not.toBe(sourceKey({ ...source, conversation_id: "different" }));
  });

  it("hides transport-only metadata contexts", () => {
    const msg = segments([item(1, { source, text: '<persona-context kind="message-source" title="">{"kind":"conversation"}</persona-context>\nReport ready' })])[0].user!;
    expect(msg.contexts).toEqual([]);
    expect(msg.text).toBe("Report ready");
  });

  it("classifies new and legacy rollover brief metadata at ingress without misclassifying supervision or owner prose", () => {
    const turnId = "rov_0123456789abcdef";
    const prompt = `<persona-context kind="context" title="Conversation continuity" checkpoint="${turnId}">\nPrepare a private handoff.\n</persona-context>`;
    const newItem = item(1, { text: prompt, client_msg_id: `segment-once:${turnId}`, source: { kind: "rollover", turn_id: turnId } });
    const legacyItem = item(2, { text: prompt, client_msg_id: `segment-once:${turnId}`, source: { kind: "supervision", turn_id: turnId } });
    const rawLegacy = item(3, {
      text: `<persona-context kind="message-source" title="">\n{"kind":"supervision","turn_id":"${turnId}"}\n</persona-context>\n${prompt}`,
      client_msg_id: `segment-once:${turnId}`,
    });
    const rawNew = item(4, {
      text: `<persona-context kind="message-source" title="">\n{"kind":"rollover","turn_id":"${turnId}"}\n</persona-context>\n${prompt}`,
    });
    for (const brief of [newItem, legacyItem, rawLegacy, rawNew]) {
      const origin = inputOrigin(brief);
      expect(isRolloverBriefInput(brief)).toBe(true);
      expect(isSupervisionInput(brief)).toBe(false);
      expect(origin.origin).toEqual({ kind: "agent", transport: "direct", visibility: "internal", notify: "silent" });
      expect(isVisibleExchange(brief)).toBe(true);
      expect(isOwnMessage(segments([brief])[0].user!)).toBe(false);
      expect(navRailTicks(chatLines([brief], { role: "main" }))).toEqual([]);
    }
    // Normal supervision keeps supervision attribution even with a turn_id.
    const normalSup = item(5, { text: "Check task", source: { kind: "supervision", turn_id: "relay-0123456789ab" } });
    expect(isRolloverBriefInput(normalSup)).toBe(false);
    expect(isSupervisionInput(normalSup)).toBe(true);
    expect(isRolloverBriefSource({ kind: "supervision", turn_id: "rov_short" })).toBe(false);
    // Direct client_msg_id without segment-once: prefix or explicit item.source is not trusted provenance.
    const bareId = item(6, {
      text: `<persona-context kind="message-source" title="">{"kind":"rollover","turn_id":"${turnId}"}</persona-context>\nQuoted`,
      client_msg_id: turnId,
    });
    expect(isRolloverBriefInput(bareId)).toBe(false);
    expect(isOwnMessage(segments([bareId])[0].user!)).toBe(true);
    // User-quoted rollover metadata stays an owner message.
    const quoted = item(7, {
      text: `<persona-context kind="message-source" title="">{"author":"user"}</persona-context>\n<persona-context kind="message-source" title="">{"kind":"rollover","turn_id":"${turnId}"}</persona-context>\nHandoff saved.`,
    });
    expect(isRolloverBriefInput(quoted)).toBe(false);
    expect(isOwnMessage(segments([quoted])[0].user!)).toBe(true);
  });
});

it("binds a room envelope to the matching delivery only", () => {
  const id = "room:room_example:line_000000000000000000000001";
  const text = '<persona-context kind="message-source" title="">\n' + JSON.stringify({ kind: "room", turn_id: id }) + '\n</persona-context>\nRequest';
  expect(sourceOf(item(1, { text, client_msg_id: "segment-once:" + id }), null)?.turn_id).toBe(id);
  expect(sourceOf(item(2, { text, client_msg_id: "segment-once:other" }), null)).toBeUndefined();
});

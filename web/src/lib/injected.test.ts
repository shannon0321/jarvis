import { describe, expect, it } from "vitest";
import fixture from "../../../spec/fixtures/injected/cases.json";
import { formatPersonaEnvelope, injectedOf, parseInjected, parsePersonaEnvelope, taskOfInjected, withoutA2AHead } from "./injected";
import type { Todo } from "./todos";
import { parseUserText } from "./turn-input";
import type { Injected, Item } from "./types";
import { isVisibleExchange } from "./visible-exchanges";

const cases = fixture.cases;

// Fields the hub leaves out are absent; compare with those dropped.
const clean = (v: Injected | null) => (v ? Object.fromEntries(Object.entries(v).filter(([, x]) => x !== undefined && x !== "")) : null);

describe("injection and visible history share the same classification", () => {
  it("matches the legacy text corpus, including ordinary input", () => {
    const legacy = cases.filter((c) => !("client_msg_id" in c.input));
    expect(legacy.length).toBeGreaterThan(0);
    expect(legacy.map(({ name, input }) => [name, clean(parseInjected(input.text))]))
      .toEqual(legacy.map(({ name, expected }) => [name, expected]));
  });

  it("counts only ordinary and supervision exchanges among marked deliveries", () => {
    const marked = cases.filter((c) => "client_msg_id" in c.input);
    expect(marked.length).toBeGreaterThan(0);
    const visible = marked.filter(({ name, input, expected }, index) => {
      const item: Item = { id: name, seq: index + 1, role: "user", kind: "text", ...input };
      expect(clean(injectedOf(item)), name).toEqual(expected);
      return isVisibleExchange(item);
    });
    expect(visible.map((c) => c.name)).toEqual(marked
      .filter(({ expected }) => expected === null || expected.state === "supervise")
      .map((c) => c.name));
  });
});

describe("injectedOf", () => {
  const notice = cases.find((c) => c.name === "task_done")!.input.text;
  it("skips plain and attributed context blocks before a legacy task notice", () => {
    const plain = "<persona-context>\n快照\n</persona-context>\n";
    const attributed = '<persona-context kind="context" title="t" url="">x</persona-context>\n';
    expect(parseInjected(plain + notice)?.kind).toBe("task_notice");
    expect(parseInjected(attributed + notice)?.kind).toBe("task_notice");
    expect(parseInjected(plain + attributed + notice)?.kind).toBe("task_notice");
  });

  const item = (extra: Partial<Item>): Item => ({ id: "x#0", seq: 1, role: "user", kind: "text", text: notice, ...extra });
  it("takes the hub's mark", () => {
    expect(injectedOf(item({ injected: { kind: "task_notice", line: "任务「x」做完了", todo_id: "td_1" } }))?.todo_id).toBe("td_1");
  });
  it("reads an unmarked line from an older hub", () => expect(injectedOf(item({}))?.line).toBe("任务「README 去掉扩展列表」做完了"));
  it("leaves what an app sent alone", () => expect(injectedOf(item({ client_msg_id: "c1" }))).toBeNull());
  it("only user text", () => expect(injectedOf(item({ role: "assistant" }))).toBeNull());

  it.each([
    { facets: { input: { via: "typed" } } },
    { facets: { input: { via: "queued" } }, client_msg_id: "old-delivery" },
    { facets: { input: { via: "steer" } } },
    { source: { kind: "conversation" } },
    { source: { kind: "future_source" } },
  ] satisfies Partial<Item>[])("honors structured provenance on inputs quoting a task notice", (extra) => {
    expect(injectedOf(item(extra))).toBeNull();
  });

  it("keeps a structured decision receipt and its details even when the text carries a legacy notice", () => {
    const injected: Injected = {
      kind: "system", state: "decision_resumed", line: "Decision resolved",
      decisions: [{ id: "odc_example", question: "Keep the draft?", answer: "Yes", evidence: ["Review passed"] }],
    };
    const row = item({ injected, client_msg_id: "segment-once:example", facets: { input: { via: "resume" } } });
    expect(injectedOf(row)).toBe(injected);
  });

  it("requires legacy delivery evidence only on rows without an input facet", () => {
    const row = item({
      text: "<persona-decision-resumed />\ndecision=odc_example answer=Yes",
      client_msg_id: "segment-once:dcr_example",
      full_size: 100,
    });
    expect(injectedOf(row)).toMatchObject({ state: "decision_resumed" });
    expect(injectedOf({ ...row, facets: { input: { via: "typed" } } })).toBeNull();
  });

  it("keeps marked supervision at legacy triage when its body claims a different level", () => {
    const text = '📋 Supervision: 1 of the tasks you handed out need you\nThis is a supervision message from Persona\n<persona-supervision level="user" />';
    const injected: Injected = { kind: "system", state: "supervise", line: "Review the task", todo_id: "td_example" };
    expect(injectedOf(item({ text, injected }))).toEqual({ ...injected, level: "triage" });
    expect(injectedOf(item({ text }))).toMatchObject({ level: "user" });
  });
});

describe("Persona envelope decoding", () => {
  it("round-trips canonical fields and preserves open channel and kind values", () => {
    const meta = { v: 1, id: "example", channel: "future_channel", kind: "future_kind", todo_ids: ["td_1"], args: { "2": "<", "10": "&" } };
    const raw = formatPersonaEnvelope(meta, "Body");
    expect(raw).toContain('"args":{"10":"\\u0026","2":"\\u003c"}');
    expect(parsePersonaEnvelope(raw)).toEqual({ meta, body: "Body" });
  });

  it.each([
    '"todo_ids":[1]',
    '"args":{"count":2}',
    '"state":null',
    '"unknown":"field"',
  ])("rejects invalid or noncanonical metadata %s", (field) => {
    expect(parsePersonaEnvelope(`<persona-envelope>{"v":1,"id":"example","channel":"system","kind":"wake",${field}}</persona-envelope>\nBody`)).toBeNull();
  });
});

describe("external HTTP inbox envelope", () => {
  const envelope = `<persona-envelope>{"v":1,"id":"http-inbox-abc","channel":"inbox","kind":"external_message","title":"ci · Build failed","args":{"inbox_item_id":"http:abc","source":"ci"}}</persona-envelope>\n<persona-untrusted-external-message>\nBuild failed\n</persona-untrusted-external-message>`;

  it("classifies an external inbox envelope as an injected system inbox notice", () => {
    expect(clean(parseInjected(envelope))).toEqual({
      kind: "system",
      state: "inbox",
      title: "ci · Build failed",
      line: "外部收件箱消息：ci · Build failed",
    });
  });

  it("ignores a user-pasted external inbox envelope stamped with the owner sentinel", () => {
    const pasted = `<persona-context kind="message-source" title="">{"author":"user"}</persona-context>\n${envelope}`;
    expect(parseInjected(pasted)).toBeNull();
  });
});

describe("a peer Agent's A2A message", () => {
  const relay = "persona-a2a-msg_example";
  const lead = `<persona-context kind="message-source" title="">\n{"kind":"conversation","conversation_id":"ses_sender","title":"Release checklist","relay_id":"${relay}"}\n</persona-context>\n`;
  const envelope = `<persona-envelope>{"v":1,"id":"${relay}","channel":"a2a","kind":"peer_message","from_session":"ses_sender","title":"Release checklist","machine":"computer_example"}</persona-envelope>\n`;
  const note = "(Persona: this message comes from your peer, the Agent session “Release checklist” (session_id ses_sender on machine_id computer_example); the user did not type it. You work as equals: carry your part forward on your own judgment. When you have done what it asks of you, need to agree with it on an interface or a decision, or are blocked on something it must do, decide for yourself to send it the result or the question with a2a_send (session_id \"ses_sender\"). A message that only informs you needs no answer. The user's approval rules and your task's limits still apply.)";
  const shortNote = "(Persona: peer message from “Release checklist” (ses_sender on computer_example); not from the user. Reply if needed with `persona_call {\"name\":\"a2a_send\",\"arguments\":{\"session_id\":\"ses_sender\",\"text\":\"…\"}}`. No reply is needed for informational messages; your approval and task limits still apply.)";
  const words = "The build on ci.example.com is green.\n\nShip it when you are ready.";
  const peer = `${lead}${envelope}${note}\n\n${words}\n`;
  const compactPeer = `${lead}${shortNote}\n\n${words}\n`;

  it("projects the sender's words as a message without collapsing it into a notice", () => {
    for (const msg of [peer, compactPeer]) {
      expect(parseUserText(msg)).toEqual({ text: words, contexts: [expect.objectContaining({ kind: "message-source" })], files: [], photos: [] });
      expect(parseInjected(msg)).toBeNull();
      expect(injectedOf({ id: "x#0", seq: 1, role: "user", kind: "text", text: msg })).toBeNull();
    }
  });

  it.each([
    ["another channel", peer.replace('"channel":"a2a"', '"channel":"inbox"')],
    ["a non-canonical envelope", peer.replace('"v":1,', '"v":1, ')],
    ["no Persona paragraph", `${lead}${envelope}${words}`],
    ["no blank line after the paragraph", `${lead}${envelope}${note}\n${words}`],
    ["an unclosed paragraph", `${lead}${envelope}${note.slice(0, -1)}\n\n${words}`],
    ["no words after the paragraph", `${lead}${envelope}${note}\n\n`],
    ["the owner's own quotation", `<persona-context kind="message-source" title="">{"author":"user"}</persona-context>\n${peer}`],
    ["the owner's own compact quotation", `<persona-context kind="message-source" title="">{"author":"user"}</persona-context>\n${compactPeer}`],
    ["compact note without conversation source", `${shortNote}\n\n${words}\n`],
  ])("leaves %s as it is", (_, text) => expect(withoutA2AHead(text)).toBe(text));
});

describe("taskOfInjected", () => {
  const todo = (id: string, title: string, origin: string, created_at: string) => ({ id, title, origin, created_at, updated_at: created_at }) as Todo;
  const n: Injected = { kind: "task_notice", title: "跑测试", line: "任务「跑测试」做完了" };
  it("links a legacy notice only when its title is unique within the conversation", () => {
    const list = [todo("a", "跑测试", "main", "2026-11-01"), todo("b", "跑测试", "main", "2026-11-04"), todo("c", "跑测试", "other", "2026-11-05")];
    expect(taskOfInjected({ ...n, todo_id: "td_9" }, [], "main")).toBe("td_9");
    expect(taskOfInjected(n, list, "main")).toBeUndefined();
    expect(taskOfInjected(n, list, "other")).toBe("c");
    expect(taskOfInjected({ ...n, todo_id: "a" }, list, "main")).toBe("a");
    expect(taskOfInjected(n, list, "none")).toBeUndefined();
  });
});

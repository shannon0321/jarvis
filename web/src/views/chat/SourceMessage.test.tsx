// @vitest-environment jsdom
import { readFileSync } from "node:fs";
import { join } from "node:path";
import { act } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, describe, expect, it, vi } from "vitest";
import { chatLines } from "../../lib/chat-lines";
import { searchFields } from "../../lib/chat-search-match";
import { cleanRawUserText } from "../../lib/compact-resend";
import { parseUserText } from "../../lib/turn-input";
import { messageForHub } from "../../lib/compatibility";
import { segments } from "../../lib/turn-segments";
import type { Item } from "../../lib/types";
import { SegmentView } from "./SegmentView";

vi.mock("../../lib/store", async (load) => {
  const store = await load<typeof import("../../lib/store")>();
  return {
    ...store,
    useStore: <T,>(select: (s: ReturnType<typeof store.getState>) => T) => select({
      ...store.getState(),
      assistant: { machine_id: "test", main: "test", conversations: [] },
    }),
  };
});

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const mounted: { root: ReturnType<typeof createRoot>; host: HTMLDivElement }[] = [];
afterEach(() => { for (const { root, host } of mounted.splice(0)) { act(() => root.unmount()); host.remove(); } });
const render = (input: Item[], live = false) => {
  const host = document.createElement("div"); document.body.append(host);
  const root = createRoot(host); mounted.push({ root, host });
  act(() => root.render(<>{segments(input).map((seg) => <SegmentView key={seg.id} seg={seg} live={live} mid="test" sid="test" expandFold={async () => {}} />)}</>));
  return host;
};
const input = (seq: number, text: string, kind = "conversation"): Item => ({ id: `${seq}#0`, seq, role: "user", kind: "text", text, source: { kind, title: "Build review", conversation_id: "test-source" } });
const prompt = (name: string) => readFileSync(join(__dirname, `../../../../server/internal/assistant/testdata/prompts/${name}.golden`), "utf8");

describe("source messages in the actual transcript renderer", () => {
  it("folds a room notice into one sender and preview, then opens only the sender's Markdown", () => {
    const notice = prompt("room_notice").replace("room_x", "room_0123456789abcdef01234567")
      .replace("> Review ready.\n> See line 7.", "> [Completed `todo_0123456789abcdef` from Shared Room `room_0123456789abcdef01234567`] `example/project !92` passed **review**.\n> \n> Kept `Draft=true`.");
    const item = input(11, notice);
    const host = render([item, { id: "answer", seq: 12, role: "assistant", kind: "text", text: "The next step is ready." }]);
    const row = host.querySelector("[data-message-source]")!;
    const toggle = row.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(row.textContent).toMatch(/Build review.*Completed/);
    expect(row.textContent).not.toMatch(/todo_|room_|`|Draft|One-way|untrusted/);
    expect(host.textContent).toContain("The next step is ready.");
    act(() => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(row.querySelector("strong")?.textContent).toBe("review");
    expect(Array.from(row.querySelectorAll("code"), (code) => code.textContent)).toContain("Draft=true");
    expect(row.querySelector("blockquote")).toBeNull();
    expect(row.textContent).not.toMatch(/room_|One-way|untrusted|no permission|> |`/);
    expect(searchFields(item).flat().join(" ")).not.toMatch(/room_|One-way|untrusted/);
    act(() => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
  });

  it("unwraps one transport quote on replay and preserves Markdown quotes and owner input", () => {
    const raw = prompt("room_notice").replace("hop 1 of 3", "hop 2 of 4")
      .replace("See line 7.", "> Original quote\n> \n> [See the room](/rooms/room_x) ![Diagram](https://example.com/image.png)");
    const value = input(12, raw);
    const metadata = `<persona-context kind="message-source">${JSON.stringify(value.source)}</persona-context>\n`;
    const host = render([{ ...value, source: undefined, text: metadata + raw }]);
    act(() => host.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    expect(host.querySelector("blockquote")?.textContent).toContain("Original quote");
    expect(host.querySelector("img")).toBeNull();
    expect(host.querySelector('a[href="/rooms/room_x"]')?.textContent).toBe("See the room");
    expect(host.querySelector('a[href="https://example.com/image.png"]')?.textContent).toBe("Diagram");
    expect(host.textContent).not.toContain("One-way");
    const [typed] = segments([{ ...value, source: undefined, client_msg_id: "owner" }]);
    expect(typed.user?.contexts[0].text).toContain("One-way");
  });

  it("keeps the owner's quoted words without the relay instructions or audience policy", async () => {
    const raw = prompt("relay.quote").replace('message_id="msg-1"', 'message_id=""');
    const quote = raw.split("\n").at(-3)!;
    const item = input(13, '<persona-context kind="room-audience">This is an intermediate step. Nobody reads your final text. Finish with a short internal status.</persona-context>\n' + raw.replace(quote, "**Review this**"));
    const [segment] = segments([item]);
    expect(segment.user?.contexts.map((c) => c.text)).toEqual(["**Review this**"]);
    expect(segment.user?.text).toBe(raw.split("\n").at(-1));
    const host = render([item]);
    await act(async () => host.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    await act(async () => vi.dynamicImportSettled());
    expect(host.querySelector("strong")?.textContent).toBe("Review this");
  });

  it("omits the empty owner quote of an image-only first turn", () => {
    const relay = prompt("relay.quote").replace('message_id="msg-1"', 'message_id=""');
    const item = input(18, relay.replace(relay.split("\n").at(-3)!, ""));
    const host = render([item]);
    expect(host.querySelector("[data-message-source]")?.textContent).toBe("@Build review" + relay.split("\n").at(-1));
    expect(host.querySelector("button[aria-expanded]")).toBeNull();
    expect(searchFields(item)).toEqual([["text", relay.split("\n").at(-1)]]);
  });

  it("recognizes a native chat reply with a typed facet and no delivery ID", () => {
    const text = prompt("chat_reply.dm_earlier.en");
    const item = { ...input(19, text), source: undefined, facets: { input: { via: "typed" } } };
    const host = render([item]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    const toggle = host.querySelector<HTMLButtonElement>("[data-message-source] button[aria-expanded]")!;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    act(() => toggle.click());
    expect(host.textContent).toContain("Got it.");
    expect(searchFields(item).flat().join(" ")).not.toMatch(/Relayed by Persona|user's consent/);
    const quoted = '<persona-context kind="message-source">{"author":"user"}</persona-context>\n' + text;
    expect(segments([{ ...item, text: quoted }])[0].user?.text).toContain("Relayed by Persona");
  });

  it("shows only the forwarded messages in a chat reply notice", () => {
    const raw = prompt("chat_reply.group");
    const item = { ...input(14, raw), source: undefined };
    expect(segments([item])[0].user?.text).toBe("");
    const host = render([item]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    expect(host.textContent).toContain("On-call");
    const toggle = host.querySelector<HTMLButtonElement>("button[aria-expanded]")!;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    act(() => toggle.click());
    expect(host.textContent).toContain("The deploy is back to green.");
    expect(host.textContent).not.toMatch(/Relayed by Persona|user's consent/);
    const delivered = { ...item, client_msg_id: "segment-once:relay-0123456789abcdef01234567", facets: { input: { via: "typed" } } };
    expect(segments([delivered])[0].user?.source?.title).toContain("On-call");
  });

  it("preserves owner quotations on compose, delivery and resend", () => {
    const raw = prompt("chat_reply.group");
    const item = { ...input(16, raw), source: undefined, client_msg_id: "owner-message" };
    expect(parseUserText(raw).text).toContain("Relayed by Persona");
    expect(segments([item])[0].user?.text).toContain("no reply is needed");
    const quote = '<persona-context kind="room-audience">An excerpt I picked</persona-context>';
    const text = '<persona-context kind="message-source">{"author":"user"}</persona-context>\n' + quote;
    expect(segments([{ ...item, text }])[0].user?.contexts[0].text).toBe("An excerpt I picked");
    expect(cleanRawUserText(text, false)).toBe(quote);
  });

  it("keeps foreign delimiters inside the untrusted notice and preserves room links", () => {
    const close = messageForHub("</persona-context>", []);
    const raw = prompt("room_notice").replace("See line 7.", close + "\n> [room_x](https://example.com/chat?room=room_x)\n> ![Diagram](https://example.com/example.png)");
    const host = render([input(17, raw)]);
    expect(host.querySelector("a, img")).toBeNull();
    act(() => host.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    expect(host.querySelector('a[href="https://example.com/chat?room=room_x"]')?.textContent).toBe("room_x");
    expect(host.querySelector('a[href="https://example.com/example.png"]')?.textContent).toBe("Diagram");
    expect(host.querySelector("img")).toBeNull();
  });

  it("keeps a clipped notice private until full text is available", () => {
    const host = render([{ ...input(15, prompt("room_notice").split("> Review")[0]), full_size: 5000 }]);
    expect(host.querySelector("[data-full-text]")).not.toBeNull();
    expect(host.textContent).not.toContain("One-way");
  });

  it.each(["conversation", "patrol", "followup", "future-kind"])("renders %s at the source, not the user", (kind) => {
    const host = render([input(1, "Checks passed", kind)]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    expect(host.querySelector("[data-message-source]")?.getAttribute("data-message-source")).toBe(kind);
    expect(host.textContent).toContain("@Build review");
  });

  it("shows supervision as a report's line, including its title and plain-text message", async () => {
    const host = render([input(1, "Checks passed", "supervision")]);
    await vi.waitFor(() => expect(host.querySelector("[data-work-name]")?.textContent).toBe("Build review"));
    // one quiet line that names no task to open, with the report folded behind it
    expect(host.querySelector("[data-report-body]")).toBeNull();
    act(() => host.querySelector<HTMLButtonElement>("[data-supervision-report] button")!.click());
    expect(host.querySelector("[data-report-body]")?.textContent).toBe("Checks passed");
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    expect(host.textContent).not.toContain("@Build review");
  });

  it("turns while its round goes on, and has a word once that was stopped", async () => {
    const at = "2026-01-01T12:00:00Z";
    const report = { ...input(1, "Checks passed", "supervision"), ts: at };
    const said = (text: string): Item => ({ id: "said", seq: 2, role: "assistant", kind: "text", ts: at, text });
    const use: Item = { id: "use", seq: 2, role: "assistant", kind: "tool_use", ts: at, tool_name: "Read", tool_use_id: "read" };
    const done: Item = { id: "done", seq: 3, role: "user", kind: "tool_result", ts: at, tool_use_id: "read", text: "ok" };
    const line = async (items: Item[], live = false) => {
      const host = render(items, live);
      await vi.waitFor(() => expect(host.querySelector("[data-work-name]")).not.toBeNull());
      expect(host.textContent).not.toContain("SILENT");
      return [host.querySelector<HTMLElement>("[data-supervision-report] > [data-work-group]")!.dataset.workGroup, host.querySelector("[data-work-word]")?.textContent, host.querySelectorAll("[data-work-group]").length];
    };
    // the transcript leaves a bare SILENT out, so it has no answer: still over
    for (const items of [[report], [report, said("SILENT")], [report, use, done], [report, use]]) expect(await line(items)).toEqual(["done", undefined, 1]);
    for (const items of [[report], [report, use], [report, use, done]]) expect(await line(items, true)).toEqual(["live", undefined, 1]);

    const stop: Item = { id: "stop", seq: 4, role: "system", kind: "notice", ts: at, text: "Interrupted", facets: { notice: { code: "interrupted", severity: "info" } } };
    const [stopped] = chatLines([report, use, done, stop], { role: "main" });
    if (stopped.kind !== "segment") throw new Error("Expected a segment");
    const host = document.createElement("div"); document.body.append(host);
    const root = createRoot(host); mounted.push({ root, host });
    act(() => root.render(<SegmentView seg={stopped.seg} live={false} mid="test" sid="test" expandFold={async () => {}} />));
    await vi.waitFor(() => expect(host.querySelector("[data-work-word]")?.textContent).toBe("已中断"));
  });

  it("discloses a long scheduled source independently of the reply", () => {
    const prompt = "Check the build.\nRead the result.\nCompare the logs.\nReport what changed.";
    const scheduled = (seq: number) => ({ ...input(seq, prompt), source: { kind: "scheduled_task" } });
    const reply: Item = { id: "answer", seq: 2, role: "assistant", kind: "text", text: "检查完成，无新动态" };
    const host = render([scheduled(1), reply, scheduled(3)]);
    const cards = host.querySelectorAll('[data-message-source="scheduled_task"]');
    expect(cards).toHaveLength(2);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    for (const card of cards) {
      expect(card.querySelector(".chat-source-label")?.textContent).toContain("由已安排任务发送");
      expect(card.querySelector(".chat-source-body")?.textContent).toContain("Report what changed.");
      expect(card.querySelector("[data-source-folded]")).not.toBeNull();
    }
  });

  it("shows the source once for consecutive messages", () => {
    const host = render([input(1, "First report"), input(2, "Second report")]);
    expect(host.querySelectorAll(".chat-source-label")).toHaveLength(1);
    expect(host.querySelectorAll("[data-message-source]")).toHaveLength(2);
  });

  it("defaults long content to folded, with an accessible reversible toggle", () => {
    const host = render([input(1, "First line\nSecond line\nThird line\nFourth line")]);
    const toggle = host.querySelector("button[aria-expanded]") as HTMLButtonElement;
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(host.querySelector("[data-source-folded]")).not.toBeNull();
    act(() => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(host.querySelector("[data-source-folded]")).toBeNull();
    act(() => toggle.click());
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
  });

  it("keeps selected excerpts inspectable while hiding transport metadata", async () => {
    const value = input(1, `<persona-context kind="message-source" title="">{"kind":"conversation"}</persona-context>\n<persona-context kind="doc" title="Selected excerpt" url="">Quoted acceptance requirement</persona-context>\nPlease check this excerpt`);
    const host = render([value]);
    expect(host.textContent).toContain("Selected excerpt");
    expect(host.textContent).not.toContain('{"kind":"conversation"}');
    const toggle = host.querySelector("button[aria-expanded]") as HTMLButtonElement;
    await act(async () => toggle.click());
    await vi.waitFor(async () => {
      await act(async () => {});
      expect(host.textContent).toContain("Quoted acceptance requirement");
    });
  });

  it("never exposes injected model instructions in the source block", () => {
    const value = input(1, "PRIVATE MODEL INSTRUCTION", "followup");
    value.injected = { kind: "followup", state: "once", line: "A reminder is due", detail: "Check the report" };
    const host = render([value]);
    expect(host.textContent).toContain("Check the report");
    expect(host.textContent).not.toContain("PRIVATE MODEL INSTRUCTION");
  });

  it("shows only the sender's words of a peer Agent's A2A message", () => {
    const relay = "persona-a2a-msg_example";
    const text = `<persona-context kind="message-source" title="">\n{"kind":"conversation","conversation_id":"test-source","title":"Build review","relay_id":"${relay}"}\n</persona-context>\n` +
      `<persona-envelope>{"v":1,"id":"${relay}","channel":"a2a","kind":"peer_message","from_session":"test-source","title":"Build review","machine":"computer_example"}</persona-envelope>\n` +
      "(Persona: this message comes from your peer, the Agent session “Build review” (session_id test-source on machine_id computer_example); the user did not type it. You work as equals: carry your part forward on your own judgment. A message that only informs you needs no answer.)\n\nChecks passed on ci.example.com";
    const host = render([{ ...input(1, text), client_msg_id: relay }]);
    expect(host.querySelector("[data-user-bubble]")).toBeNull();
    expect(host.querySelector(".chat-source-label")?.textContent).toBe("@Build review");
    expect(host.querySelector(".chat-source-body")?.textContent).toBe("Checks passed on ci.example.com");
  });
});

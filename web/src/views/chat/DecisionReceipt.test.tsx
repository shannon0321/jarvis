// @vitest-environment jsdom
// The receipt of what the owner decided: one card, whoever says it: this page as the answer sets off, the hub's record of it, or the message Main
// hears it by. So nothing on screen changes as one takes the place of another, or as the page is loaded again.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import feedSamples from "../../../../spec/fixtures/wire/feed.json";
import itemSamples from "../../../../spec/fixtures/wire/items.json";
import { t } from "../../i18n";
import type { ResumedDecision } from "../../lib/continuity-wire";
import { clearEchoes, sendEcho, settleEcho } from "../../lib/decision-echo";
import type { FeedItem } from "../../lib/feed";
import { getState, reset } from "../../lib/store";
import type { UserMessage } from "../../lib/timeline-types";
import type { Todo } from "../../lib/todos";
import type { Item } from "../../lib/types";
import { FeedLineView } from "../assistant/Tasks";
import { DecisionEchoes } from "../cockpit/DecisionEchoes";
import { DecisionReceipt } from "./DecisionReceipt";
import { InjectedHint, ResumedDecisions } from "./Messages";
import { SEEN_MS } from "./receipt-arrival";

const opened = vi.hoisted(() => vi.fn());
vi.mock("../../lib/handoff", async (actual) => ({ ...await actual<object>(), openTask: opened }));

const sample = <T,>(samples: readonly { name: string; input: unknown }[], name: string) => (samples.find((s) => s.name === name)!.input as { items: T[] }).items;
const [asked, summed, decided] = sample<FeedItem>(feedSamples, "feed_answered_items"), [relayed, resumed] = sample<Item>(itemSamples, "items_answered_decisions");

let host: HTMLDivElement;
let root: Root;
const draw = (node: React.ReactNode) => act(async () => root.render(node));
const card = () => host.querySelector<HTMLElement>("[data-decision-receipt]")!;
const seen = (el: Element) => [...el.children].find((word) => word.getAttribute("aria-hidden") === "false")!.textContent;
const state = () => seen(card().querySelector("[role=status] .dr-swap")!);
const lines = () => [...card().querySelectorAll("[data-decision-lines] li")].map((li) => [...li.children].filter((el) => el.tagName === "SPAN").map((el) => el.textContent));
const toggle = () => card().querySelector<HTMLButtonElement>("header button[aria-expanded]")!;
/** What is drawn, but for what only an answer that is still coming in has, and the time that is known of it. */
const looks = () => {
  const copy = card().cloneNode(true) as HTMLElement;
  copy.removeAttribute("data-echo");
  copy.querySelector(".dr-rim")?.remove();
  for (const el of copy.querySelectorAll("[data-decision]")) el.removeAttribute("title");
  return copy.outerHTML;
};

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout", "performance"] });
  Object.assign(getState(), { todos: [{ id: "todo_example", title: "Ship the release", created_at: "2026-01-01T00:00:00Z", updated_at: "2026-01-01T00:00:00Z", agents: [] } as Todo] });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => { root.unmount(); clearEchoes(); });
  host.remove();
  reset();
  vi.useRealTimers();
});

describe("one answer", () => {
  const one: ResumedDecision = { id: "odc_logs", question: "Open the logs?", action_id: "approve", answer: "Approve for a week", todo_id: "todo_example" };

  it("is the same card on its way in, as the hub's record, as Main's message, and after a reload", async () => {
    await draw(<DecisionEchoes tail={1} />);
    let key = 0;
    await act(async () => { key = sendEcho([{ id: one.id, version: "v1", tells: [one] }]); });
    expect([card().dataset.decisionReceipt, state()]).toEqual(["sending", t("decisions.echo_sending")]);
    // however fast the hub is, it is seen on its way
    await act(async () => settleEcho(key, new Set()));
    expect(state()).toBe(t("decisions.echo_sending"));
    await act(async () => { vi.advanceTimersByTime(SEEN_MS); });
    expect([card().dataset.decisionReceipt, state()]).toEqual(["sent", t("decisions.echo_sent")]);
    const own = looks();
    expect(card().textContent).toContain("Open the logs?");
    await draw(<><FeedLineView item={{ ...decided, body: { items: [one] } }} /><DecisionEchoes tail={1} /></>);
    expect([host.querySelectorAll("[data-decision-receipt]").length, host.querySelector("[data-echo]")]).toEqual([1, null]);
    expect(looks()).toBe(own);
    await draw(<InjectedHint msg={{ id: relayed.id, text: "", images: [], injected: { ...relayed.injected!, line: "Decided" } } as unknown as UserMessage} sid="main" />);
    expect(looks()).toBe(own);
    // who asked can be gone by the time of an answer: only then the record says who has it
    await draw(<FeedLineView item={{ ...decided, body: { items: [one] } }} />);
    expect(host.querySelector("[data-passed-on]")).toBeNull();
    await draw(<FeedLineView item={{ ...decided, body: { items: [one], went: "main" } }} />);
    expect(host.querySelector("[data-passed-on]")!.textContent).toBe(t("decisions.receipt_passed_on"));
    // loaded again there is no arrival left to play
    await draw(null);
    clearEchoes();
    await draw(<InjectedHint msg={{ id: relayed.id, text: "", images: [], injected: { ...relayed.injected!, line: "Decided" } } as unknown as UserMessage} sid="main" />);
    expect(looks()).toBe(own);
  });

  it("stands on the owner's side with what was asked, what was chosen, and the way to its task", async () => {
    await draw(<ResumedDecisions notice={{ line: "Decided", decisions: [{ ...one, note: "Until the audit" }] }} />);
    expect(card().className).toContain("ml-auto");
    expect([card().querySelector("h4")!.textContent, card().querySelector("[data-decision-answer]")!.textContent]).toEqual([t("decisions.receipt"), "Approve for a week"]);
    expect(card().textContent).toContain(t("decisions.note_shown", { note: "Until the audit" }));
    expect(host.textContent).not.toContain("odc_logs");
    const task = card().querySelector<HTMLButtonElement>("[data-decision-todo]")!;
    expect(task.textContent).toBe("Ship the release");
    await act(async () => task.click());
    expect(opened).toHaveBeenCalledWith("todo_example");
  });

  it("is told apart from what somebody else settled, which is not the owner's word", async () => {
    await draw(<ResumedDecisions notice={{ line: "Decided", decisions: [{ id: "a", question: "Open the logs?", status: "cancelled", evidence: ["The request was withdrawn"] }] }} />);
    expect(card().className).toContain("mx-auto");
    expect([card().querySelector("h4")!.textContent, card().querySelector("[role=status]"), card().querySelector(".dr-dot")!.getAttribute("data-other")]).toEqual([t("decisions.receipt_other"), null, "true"]);
    expect(card().textContent).toContain(t("decisions.state_cancelled"));
    expect(card().textContent).toContain(t("decisions.resume_basis", { text: "The request was withdrawn" }));
  });

  it("says what was asked and chosen, and keeps the plan and the words added to the choice under them", async () => {
    await draw(<FeedLineView item={{ ...summed, body: { items: [{ question: "Approve this plan?\n# Move the index\n1. Write to both", answer: "Approved\nTell me before step 1" }] } }} />);
    const chosen = () => card().querySelector("[data-decision-answer]")!;
    expect([chosen().textContent, chosen().nextElementSibling!.textContent]).toEqual(["Approved", "Tell me before step 1"]);
    // the plan is a click away, never raw in the line that says what was asked
    expect(card().textContent).not.toContain("# Move the index");
    await act(async () => [...card().querySelectorAll("button")].find((b) => b.textContent === t("decisions.show_all"))!.click());
    expect(card().textContent).toContain("# Move the index");
    // the owner's own words are theirs as a whole
    await draw(<ResumedDecisions notice={{ line: "Decided", decisions: [{ ...one, action_id: "__custom__", answer: "Not yet.\nAsk again on Monday." }] }} />);
    expect(chosen().textContent).toBe("Not yet.\nAsk again on Monday.");
  });

  it("is still told where only a summary or a line was kept, and says nothing of an empty record", async () => {
    await draw(<FeedLineView item={summed} />);
    expect([card().querySelector("[data-decision-answer]")!.textContent, card().textContent!.includes("使用 Bash")]).toEqual(["批准了", true]);
    await draw(<ResumedDecisions notice={{ line: "Your choice is with the assistant" }} />);
    expect(card().textContent).toContain("Your choice is with the assistant");
    await draw(<FeedLineView item={{ ...summed, body: {} }} />);
    expect(card()).toBeNull();
  });
});

describe("several answers sent together", () => {
  const many = Array.from({ length: 7 }, (_, i): ResumedDecision => ({ id: `d${i}`, question: `Question ${i}`, answer: `Answer ${i}`, ...(i === 1 ? { note: "After lunch" } : {}) }));

  it("are one card, a line each, the same from the record and from the message, which opens to the whole of them", async () => {
    await draw(<FeedLineView item={decided} />);
    expect(host.querySelectorAll("[data-decision-receipt]")).toHaveLength(1);
    expect(lines()).toEqual([["Which port?", "8080"], ["Which day?", "Friday, after lunch"]]);
    expect(seen(card().querySelector("h4 .dr-swap")!)).toBe(t("decisions.receipt_sent", { count: 2 }));
    const folded = looks();
    await draw(<ResumedDecisions notice={{ line: "Decided", decisions: resumed.injected!.decisions! }} />);
    expect(looks()).toBe(folded);
    expect([toggle().getAttribute("aria-expanded"), card().textContent!.includes("Behind the proxy")]).toEqual(["false", false]);
    await act(async () => toggle().click());
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    expect([...card().querySelectorAll("[data-decision]")].map((el) => el.querySelector("[data-decision-answer]")!.textContent)).toEqual(["8080", "Friday, after lunch"]);
    expect(card().textContent).toContain("Behind the proxy");
    // it stays open as another tells it
    await draw(<FeedLineView item={decided} />);
    expect(toggle().getAttribute("aria-expanded")).toBe("true");
    await act(async () => toggle().click());
  });

  it("show the first ones of many and how many more there are", async () => {
    await draw(<DecisionReceipt decisions={many} />);
    expect(lines().map(([question]) => question)).toEqual(["Question 0", "Question 1", "Question 2", "Question 3"]);
    const more = [...card().querySelectorAll("button")].find((b) => b.textContent === t("decisions.more", { count: 3 }))!;
    await act(async () => more.click());
    expect(card().querySelectorAll("[data-decision]")).toHaveLength(7);
    await act(async () => toggle().click());
  });

  it("of an Agent's one card are told question by question", async () => {
    await draw(<FeedLineView item={asked} />);
    expect(lines()).toEqual([["第一步放在哪里？", "放到独立仓库（推荐）"], ["示例插件叫什么？", "example-plugin"]]);
    expect(card().querySelector("[data-decision-todo]")!.textContent).toBe("Ship the release");
  });
});

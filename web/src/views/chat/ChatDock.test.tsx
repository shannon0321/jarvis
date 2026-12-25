// @vitest-environment jsdom
// The chat's header and what sits under the chat on a phone (#1996), as markup.
import { afterEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { t } from "../../i18n";
import type { Interaction, Item, Session } from "../../lib/types";
import { getState, type AnsweredCard } from "../../lib/store";
import { Header } from "./ChatHeader";
import { Composer } from "./Composer";
import { PendingCards, permissionFrom } from "./Interactions";
import { AttachmentTray } from "../../ui/AttachmentTray";
import { parseAPIError } from "../../lib/api-errors";
import { ErrorBanner } from "./Lines";
import { setSideFold } from "../../lib/side-fold";
import { loadPages } from "../../lib/lazy-page";

await loadPages();

// stores without a server snapshot: renderToStaticMarkup needs one
vi.mock("../../lib/links", async (orig) => ({ ...(await orig<typeof import("../../lib/links")>()), useContexts: () => [] }));
vi.mock("../../lib/assistant-chat", async (orig) => ({ ...(await orig<typeof import("../../lib/assistant-chat")>()), usePickedLauncher: () => undefined }));

const session = {
  machine_id: "m",
  session_id: "s",
  title: "补齐网络层的单元测试",
  state: "needs_you",
  space_id: "sp",
  cwd: "/tmp/x",
} as unknown as Session;

const header = (extra: Partial<Parameters<typeof Header>[0]> = {}) =>
  renderToStaticMarkup(<Header session={session} title="补齐网络层的单元测试" machineName="MacBook" main={false} {...extra} />);

describe("Header", () => {
  it("is the name, which opens the menu, and nothing that stands under the box", () => {
    const html = header({ session: { ...session, branch: "feat/net-tests" } as Session });
    // one button: the sidebar's stands there on a narrow window only
    expect(html.match(/<button[^>]*>/g)!.filter((button) => !button.includes(`aria-label="${t("chat-chatview.sidebar")}"`))).toEqual([expect.stringMatching(/ data-chat-title="true" .*aria-haspopup="menu"/)]);
    expect(html).toMatch(/<h1 class="[^"]*text-\[14px\] font-medium/);
    for (const words of ["MacBook", "feat/net-tests"]) expect(html).not.toContain(words);
    // whose Agent it is, by its maker's logo; no state and no goal: the rail, the replies and the box say those
    expect(html).toContain("data-agent-mark");
    expect(html).not.toContain("status-mark");
    expect(header({ session: { ...session, goal: { objective: "让测试全绿", status: "active" } } as Session })).not.toContain("让测试全绿");
  });

  it("is the name alone while the conversation is not read yet", () => {
    const html = header({ session: undefined });
    expect(html).toContain('data-chat-title="true"');
    expect(html).not.toContain("aria-haspopup");
  });

  it("leads back from a terminal in the conversation's place, and marks that the conversation waits (#2419)", () => {
    const back = `aria-label="${t("chat-title.back_to_chat")}"`;
    expect(header({ view: "chat", onView: () => {} })).not.toContain(back);
    const term = header({ view: "term", onView: () => {} });
    expect(term).toContain(back);
    expect(term).not.toContain("data-chat-waits");
    expect(header({ view: "term", onView: () => {}, chatWaits: true })).toContain("data-chat-waits");
    // a terminal in its folder, for a conversation without one of its own
    expect(header({ onShell: () => {} })).not.toContain(back);
    expect(header({ onShell: () => {}, shellOpen: true })).toContain(back);
  });
});

const ix = (id: string, kind: Interaction["kind"], extra: Partial<Interaction> = {}) =>
  ({ id, machine_id: "m", session_id: "s", kind, tool_name: "Bash", ...extra }) as Interaction;
const three = [ix("a", "screen", { dialog: { options: [{ key: "1", label: "Yes" }] } as Interaction["dialog"] }), ix("b", "question", { questions: [{ question: "用哪个框架？", options: [{ label: "A" }] }] as Interaction["questions"] }), ix("c", "permission")];
const cards = (o: { narrow: boolean; keyboard?: boolean; interactions?: Interaction[]; answered?: AnsweredCard[]; offer?: boolean }) =>
  renderToStaticMarkup(<PendingCards interactions={o.interactions ?? three} answered={o.answered ?? []} offerNext={o.offer ? { mid: "m", sid: "s" } : undefined} narrow={o.narrow} keyboard={Boolean(o.keyboard)} onDismissKeyboard={() => {}} />);

describe("PendingCards", () => {
  it("says what an answered card was about when its answer is one word (允许 / 批准)", () => {
    const perm = ix("p", "permission", { tool_input: { command: "swift test" } });
    const html = cards({ narrow: false, interactions: [], answered: [{ ix: perm, resolution: { allow: true }, at: Date.now() }] });
    expect(html).toContain("data-answered-about");
    expect(html).toContain("swift test");
    expect(html).toContain("允许");
    const q = ix("q", "question", { questions: [{ question: "用哪个框架？", options: [{ label: "A" }] }] as Interaction["questions"] });
    // a question's about line is the question itself (the answer is the pick)
    const qHtml = cards({ narrow: false, interactions: [], answered: [{ ix: q, resolution: { answers: { "用哪个框架？": "A" } }, at: Date.now() }] });
    expect(qHtml).toContain("data-answered-about");
    expect(qHtml).toContain("用哪个框架？");
    // a terminal dialog with nothing to say: no "Terminal needs you" above its Yes
    const dialog = ix("d", "screen", { dialog: { options: [{ key: "1", label: "Yes" }] } as Interaction["dialog"] });
    const dialogHtml = cards({ narrow: false, interactions: [], answered: [{ ix: dialog, resolution: { option: "1" }, at: Date.now() }] });
    expect(dialogHtml).not.toContain("data-answered-about");
    expect(dialogHtml).not.toContain("终端等你确认");
    // handed back (#2450): nothing was decided, so no answer line repeats the head; the line says which request went back
    const handed = cards({ narrow: false, interactions: [], answered: [{ ix: perm, resolution: { dismiss: true }, at: Date.now() }] });
    expect(handed).toContain("data-answered-about");
    expect(handed).not.toContain("交回电脑处理");
  });

  it("says which subagent asks for a permission", () => {
    const html = cards({ narrow: false, interactions: [ix("p", "permission", { agent_id: "a1", agent_type: "code-reviewer", tool_input: { command: "npm test" } })] });
    expect(html).toMatch(/data-permission-from="true" title="来自子 Agent · code-reviewer" class="whitespace-pre-wrap break-words/);
    expect(cards({ narrow: false, interactions: [ix("p", "permission")] })).not.toContain("data-permission-from");
    // the main session's own card: `claude --agent reviewer` sets agent_type with no agent_id
    expect(cards({ narrow: false, interactions: [ix("p", "permission", { agent_type: "reviewer" })] })).not.toContain("data-permission-from");
    expect(cards({ narrow: false, interactions: [ix("p", "permission", { agent_id: "a1", agent_type: "main" })] })).not.toContain("data-permission-from");
  });

  it("keeps the subagent's type to one short line", () => {
    expect(permissionFrom({ agent_id: "a1", agent_type: "  code\n  reviewer  " })).toBe("来自子 Agent · code reviewer");
    const long = permissionFrom({ agent_id: "a1", agent_type: "x".repeat(80) });
    expect(long).toBe(`来自子 Agent · ${"x".repeat(47)}…`);
  });

  it("names a child session's card by the child's title, on its parent's page (#5120)", () => {
    expect(permissionFrom({ folded_under: "lead", session_title: "  Write the\n tests " })).toBe("来自子 Agent · Write the tests");
    expect(permissionFrom({ folded_under: "lead" })).toBe("来自子 Agent · 子 Agent 任务");
    expect(permissionFrom({ folded_under: "lead", session_title: "y".repeat(80) })).toBe(`来自子 Agent · ${"y".repeat(47)}…`);
    // a question card says it too, at its top; the session's own cards say nothing
    const questions = three[1].questions;
    const html = cards({ narrow: false, interactions: [ix("q", "question", { questions, folded_under: "lead", session_title: "Write the tests" })] });
    expect(html).toMatch(/data-permission-from="true" title="来自子 Agent · Write the tests"/);
    expect(cards({ narrow: false, interactions: [ix("q", "question", { questions })] })).not.toContain("data-permission-from");
  });

  it("names a lead's worker's card as the worker's, on the lead's page (#5180)", () => {
    expect(permissionFrom({ folded_under: "lead", folded_as: "worker", session_title: "Review the change" })).toBe("来自子 Agent · Review the change");
    const questions = three[1].questions;
    const html = cards({ narrow: false, interactions: [ix("q", "question", { questions, folded_under: "lead", folded_as: "worker", session_title: "Review" })] });
    expect(html).toMatch(/data-permission-from="true" title="来自子 Agent · Review"/);
  });

  it("names a side session's card as the side's, on its parent's page, once the hub folds sides (#7944)", () => {
    const card = { folded_under: "review", folded_as: "side" as const, session_title: "btw: can it merge" };
    expect(permissionFrom(card)).toBe("来自子 Agent · btw: can it merge");
    setSideFold(true);
    try {
      expect(permissionFrom(card)).toBe("来自分支会话 · btw: can it merge");
    } finally {
      setSideFold(false);
    }
  });

  it("shows only the first card on a wide screen, in no box of their own, with its position", () => {
    const html = cards({ narrow: false });
    expect(html).toContain("text-attention");
    expect(html).toContain("bg-surface");
    expect(html).not.toMatch(/\b(?:bg-red|bg-red-tint|text-red)\b/);
    expect(html).not.toContain("bg-danger-fill");
    expect(html).not.toContain("data-chat-cards=");
    expect(html).not.toContain("还有");
    expect(html).toContain("终端等你确认");
    expect(html).not.toContain("用哪个框架？");
    expect(html).not.toContain("允许使用 Bash？");
    expect(html).toContain("data-chat-cards-position");
    expect(html).toContain("1 / 3");
  });

  function stackFolds(html: string) {
    const stack = new DOMParser().parseFromString(html, "text/html").querySelector("[data-chat-cards]")!;
    return [...stack.querySelector("[data-pending-card-stack]")!.children];
  }

  it("scrolls them in a box of their own on a narrow one, the first open and its position chip for the rest", () => {
    const html = cards({ narrow: true });
    expect(html).toMatch(/data-chat-cards[^>]*overflow-y-auto/);
    expect(html).not.toContain("还有");
    expect(html).toContain("1 / 3");
    // the first card is open, the others are there with what was written on them, and nobody can reach them
    const folds = stackFolds(html);
    expect(folds).toHaveLength(3);
    expect(folds.map((fold) => fold.hasAttribute("hidden"))).toEqual([false, true, true]);
  });

  it("folds them into one line while the keyboard is up", () => {
    const html = cards({ narrow: true, keyboard: true });
    expect(html).toContain("bg-amber");
    expect(html).not.toContain("bg-red");
    expect(html).toContain("3 件待处理");
    expect(html).not.toContain("还有");
    const folds = stackFolds(html);
    expect(folds.every((f) => f.hasAttribute("hidden"))).toBe(true);
  });

  it("is one line on a phone on its side", () => {
    const html = renderToStaticMarkup(<PendingCards interactions={three} answered={[]} narrow short keyboard={false} onDismissKeyboard={() => {}} />);
    expect(html).toContain("3 件待处理");
    expect(html).not.toContain("还有");
  });

  it("is nothing without cards", () => {
    expect(cards({ narrow: true, interactions: [] })).toBe("");
  });

  // #3112: on a phone and in a side panel the open cards sit in folds; a fold that still clipped once open was the box
  // a card's sticky buttons stuck in, so a card taller than the cards' box (a long command) had its Allow / Deny below
  // the fold, out of sight.
  it("doesn't clip the open cards' folds on a narrow screen, so a tall card's buttons stick in view (#3112)", () => {
    const long = ix("p", "permission", { tool_input: { command: "python3 -c \"" + "print(1)\n".repeat(80) + "\"" } });
    const html = renderToStaticMarkup(<PendingCards interactions={[long, three[1]]} answered={[]} narrow keyboard={false} onDismissKeyboard={() => {}} />);
    const box = html.slice(html.indexOf("data-chat-cards"));
    // the first card's fold is open: it clips nothing, the card's footer sticky
    const folds = stackFolds(html);
    expect(folds[0].className).not.toMatch(/overflow/);
    expect(box).toMatch(/data-card-actions="[^"]*" class="sticky -bottom-1 /);
    expect(folds).toHaveLength(2);
  });
});

describe("PendingCards, the next card waiting elsewhere (#4091)", () => {
  const answered: AnsweredCard[] = [{ ix: ix("done", "question"), resolution: { answers: { q: "A" } }, at: Date.now() }];
  const other = ix("other", "question", { machine_id: "n", session_id: "t", session_title: "照片同步脚本支持 HEIC", questions: [{ question: "保存为哪种格式？", options: [] }] as Interaction["questions"] });
  // the store's cards: two of other chats, one of this chat (left out of the count)
  const seed = (list: Interaction[]) => Object.assign(getState(), { sessions: {}, interactions: list.map((card) => ({ created_at: "2026-11-01T00:00:00Z", ...card })) });
  afterEach(() => seed([]));

  it("says how many, which is next and what it asks under 已回答, linking to that chat", () => {
    seed([ix("mine", "permission"), other, ix("more", "permission", { machine_id: "n", session_id: "u" })]);
    for (const narrow of [false, true]) {
      const html = cards({ narrow, interactions: [], answered, offer: true });
      expect(html).toContain("已回答");
      expect(html).toContain("还有 2 件等你");
      expect(html).toContain("下一件：照片同步脚本支持 HEIC · 保存为哪种格式？");
      expect(html).toMatch(/<a href="[^"]*\/s\/n\/t"[^>]*data-chat-next-waiting/);
    }
  });
  it("leaves out what does not wait for you, and opens a script's request on its own page", () => {
    seed([
      { ...other, id: "held", supervisor_pending: true },
      { ...other, id: "over", expires_at: "2026-11-01T00:01:00Z" },
      ix("plan", "plan", { machine_id: "n", session_id: "p" }),
    ]);
    expect(cards({ narrow: false, interactions: [], answered, offer: true })).not.toContain("data-chat-next-waiting");
    seed([{ ...other, id: "held", supervisor_pending: true }, ix("script", "permission", { machine_id: "n", session_id: "", tool_name: "personad_ask", summary: "Publish the draft?" })]);
    const html = cards({ narrow: false, interactions: [], answered, offer: true });
    expect(html).toContain(t("chat-interactions.next_waiting", { count: 1 }));
    expect(html).toMatch(/<a href="[^"]*\/requests\/script"[^>]*data-chat-next-waiting/);
  });
  it("is not there while this chat still has a card, before anything is answered here, when not offered, or with nothing elsewhere", () => {
    seed([other]);
    expect(cards({ narrow: true, interactions: [three[2]], answered, offer: true })).not.toContain("data-chat-next-waiting");
    expect(cards({ narrow: true, interactions: [], answered: [], offer: true })).toBe("");
    expect(cards({ narrow: false, interactions: [], answered })).not.toContain("data-chat-next-waiting");
    seed([ix("mine", "permission")]);
    expect(cards({ narrow: false, interactions: [], answered, offer: true })).not.toContain("data-chat-next-waiting");
  });
});

describe("tap areas", () => {
  afterEach(() => vi.unstubAllGlobals());
  const hit = (html: string, label: string) => new RegExp(`<button[^>]*aria-label="${label}"[^>]*class="touch-hit `).test(html) || new RegExp(`<button[^>]*class="touch-hit [^"]*"[^>]*aria-label="${label}"`).test(html);

  it("caps the input at the visible height and keeps Add and Send tappable", () => {
    vi.stubGlobal("localStorage", { getItem: () => null });
    const html = renderToStaticMarkup(<Composer draftKey="t" placeholder="…" machineId="m" mention={{ self: "t", files: () => [] }} onSend={async () => true} />);
    expect(html).toMatch(/<textarea[^>]*style="max-height:min\(240px, calc\(var\(--kb-h\) \* 0.35\)\)"/);
    for (const label of ["添加文件、图片等", "发送"]) expect(hit(html, label), label).toBe(true);
  });

  it("covers a card's hand back, a question's options and its arrows", () => {
    expect(hit(cards({ narrow: false, interactions: [three[2]] }), "交给电脑处理")).toBe(true);
    const html = cards({ narrow: false, interactions: [three[1]] });
    expect(html).toMatch(/<button[^>]*aria-pressed="false"[^>]*class="touch-hit /);
    expect(hit(html, "下一题") || hit(html, "发送回答")).toBe(true);
  });

  it("covers an attachment's remove button", () => {
    const html = renderToStaticMarkup(<AttachmentTray attachments={[{ id: "a", name: "a.png", url: "blob:a" }]} onRemove={() => {}} />);
    // grown out of the tile's corner, not centred on it: the picture's middle stays the picture's (ui/AttachmentTray.test.tsx)
    expect(html).toMatch(/<button[^>]*aria-label="移除 a.png"[^>]*class="touch-hit-corner /);
    // its tile does not clip the area
    expect(html).not.toMatch(/group\/att relative overflow-hidden/);
  });

  it("covers the error banner's ✕ and its buttons (#5313)", () => {
    const text = "API Error: 529 overloaded";
    const item = { id: "e1", seq: 1, role: "assistant", kind: "text", text } as Item;
    const html = renderToStaticMarkup(<ErrorBanner line={{ kind: "apiError", id: "err-e1", item, info: parseAPIError(text)!, count: 1 }} isMain={false} onRetry={() => {}} onDismiss={() => {}} />);
    expect(hit(html, "关闭错误提示")).toBe(true);
    // 28 px tall, as cindy's: a height in className would not win over the button's own 32 px
    const retry = html.match(/<button[^>]*class="([^"]*)"[^>]*>(?:(?!<\/button>).)*重试<\/button>/)![1].split(" ");
    expect(retry).toEqual(expect.arrayContaining(["touch-hit", "h-7"]));
    expect(retry).not.toContain("h-8");
  });
});


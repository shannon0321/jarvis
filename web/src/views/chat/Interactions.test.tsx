// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { InteractionCard, PendingCards } from "./Interactions";
import { forgetAnswerFailures } from "../../lib/card-answer";
import { getState, reset, upsertSession, useStore } from "../../lib/store";
import type { Interaction, Session } from "../../lib/types";
import { loadPages } from "../../lib/lazy-page";
import wireInteractions from "../../../../spec/fixtures/wire/interactions.json";
import { initI18n, t } from "../../i18n";
import { isInteraction } from "../../lib/store-frame-values";
import { cardTapKey } from "../../lib/card-tap-key";
import { apiOp } from "../../lib/ops";
import { routeAt } from "../../lib/router";
import { dropElicitationDraft } from "../../lib/elicitation";
import { clearInteractionDrafts } from "../../lib/interaction-drafts";
import { resetChatTapGuardForTest } from "./card-tap-guard";
import { TrayCard } from "./interaction-card-context";
import { answerCard, PENDING_LINE_MS } from "../../lib/card-answer";
import { NOTE_MESSAGE, planClick } from "../../lib/notification-answer";
import { TAP_GUARD_ATTR } from "../../lib/tap-guard";
import { isolateBlock } from "../../test-support/shared-suite";

const mediaStub = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).installMediaStub());
const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
const cardKeysStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  cardKeysStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const calls = vi.hoisted(() => [] as { path: string; body: Record<string, unknown> }[]);
await loadPages();
const dispatchStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  dispatchStubs.matchMedia = ((query: string) => ({
    matches: false, media: query, addEventListener() {}, removeEventListener() {},
  }));
});
const elicitationStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  elicitationStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const manyQuestionsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  manyQuestionsStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const markdownStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  markdownStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const permissionStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  permissionStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const request = vi.hoisted(() => vi.fn<(path: string, init: { json: unknown }) => Promise<unknown>>());
const questionsStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  questionsStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const secretHandoffStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  secretHandoffStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const callsSecretHandoff = vi.hoisted(() => [] as { path: string; body: Record<string, unknown>; headers?: Record<string, string> }[]);
const tapGuardStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  tapGuardStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
const terminalInputStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  terminalInputStubs.matchMedia = ((query: string) => ({
    matches: false, media: query, addEventListener() {}, removeEventListener() {},
  }));
});
const terminalQuestionStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
vi.hoisted(() => {
  terminalQuestionStubs.matchMedia = ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false }));
});
vi.mock("../../lib/ops", () => swapped.mock("../../lib/ops", {}, ["apiOp"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Answering a waiting card from the keyboard (#1720): the shortcut's focus lands on the card, digits pick its options,
// Enter runs its main action (never a deny — a focused Deny button's Enter stays the button's own, which jsdom does not
// fire, so the card staying silent is exactly the yield), Esc hands focus back to the composer without answering, and
// the key hints (option digits, the Enter badge) show only while the card holds keyboard focus. Typing in the card's
// own fields and an IME composition keep their keys. The hub is faked (apiOp), as the free-text test's.
// a failure outlives the card that met it, and these reuse their ids
beforeEach(forgetAnswerFailures);

describe("card keys", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = cardKeysStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  beforeAll(() => {
    // jsdom gives elements no boxes; without this the composer would count as hidden and Esc would not find it
    Element.prototype.getClientRects = function () {
      return [{}] as unknown as DOMRectList;
    };
  });

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
  };

  const cardRoot = () => host.querySelector<HTMLElement>("[data-card-keys]")!;

  /** A keydown on the card's root, as a press with the card focused is; `at` picks another element inside it. */
  const press = (k: string, at?: string, mods: Partial<{ ctrlKey: boolean; altKey: boolean; shiftKey: boolean; isComposing: boolean }> = {}) =>
    act(() => {
      (at ? host.querySelector(at)! : cardRoot()).dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true, ...mods }));
    });

  const question = JSON.parse(
    '{"id":"q_1","machine_id":"m","session_id":"s","kind":"question","tool_name":"AskUserQuestion",' +
      '"questions":[{"question":"哪个框架？","header":"测试","multi_select":false,"options":[' +
      '{"label":"Swift Testing","description":"新代码统一用"},{"label":"XCTest","description":"和现有的一致"}]}]}',
  ) as Interaction;

  const threeQuestions = JSON.parse(
    '{"id":"q_3","machine_id":"m","session_id":"s","kind":"question","tool_name":"AskUserQuestion",' +
      '"questions":[{"question":"第一题","multi_select":false,"options":[{"label":"A"},{"label":"B"}]},' +
      '{"question":"第二题","multi_select":false,"options":[{"label":"C"}]},' +
      '{"question":"第三题","multi_select":false,"options":[{"label":"D"}]}]}',
  ) as Interaction;

  const permission = JSON.parse(
    '{"id":"p_1","machine_id":"m","session_id":"s","kind":"permission","tool_name":"Bash","tool_input":{"command":"npm test"},"summary":"跑测试"}',
  ) as Interaction;

  beforeEach(() => {
    calls.length = 0;
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s" } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  describe("a card answering from the keyboard", () => {
    it("Enter allows a permission: the main action, never a deny", async () => {
      act(() => root.render(<InteractionCard ix={permission} />));
      act(() => cardRoot().focus());
      await press("Enter");
      await flush();
      expect(calls).toEqual([{ path: "/interactions/p_1/resolve", body: { allow: true } }]);
    });

    it("Enter on a focused Deny button is the button's, not the card's: the card does not answer for it", async () => {
      act(() => root.render(<InteractionCard ix={permission} />));
      const deny = [...host.querySelectorAll("button")].find((b) => b.textContent === "拒绝")!;
      act(() => deny.focus());
      await press("Enter", "button");
      await flush();
      expect(calls).toEqual([]);
    });

    it("a digit chooses, and Enter sends it", async () => {
      act(() => root.render(<InteractionCard ix={question} />));
      act(() => cardRoot().focus());
      await press("1");
      const picked = [...host.querySelectorAll("button[aria-pressed]")].find((b) => b.textContent?.includes("Swift Testing"))!;
      expect(picked.getAttribute("aria-pressed")).toBe("true");
      await flush();
      expect(calls).toEqual([]);
      await press("Enter");
      await flush();
      expect(calls).toEqual([{ path: "/interactions/q_1/resolve", body: { answers: { "哪个框架？": "Swift Testing" } } }]);
    });

    it("Esc goes back to the composer and answers nothing", async () => {
      const composer = document.createElement("main");
      composer.innerHTML = '<div data-chat-dock><textarea data-composer-input></textarea></div>';
      document.body.append(composer);
      act(() => root.render(<InteractionCard ix={permission} />));
      act(() => cardRoot().focus());
      await press("Escape");
      await flush();
      expect(document.activeElement).toBe(composer.querySelector("textarea"));
      expect(calls).toEqual([]);
    });

    it("a digit then Enter right away advances one question, not two (the pick's own slide is cancelled)", async () => {
      vi.useFakeTimers();
      try {
        act(() => root.render(<InteractionCard ix={threeQuestions} />));
        act(() => cardRoot().focus());
        await press("1");
        await press("Enter");
        act(() => vi.advanceTimersByTime(400));
        expect(host.textContent).toContain("第二题");
        expect(host.textContent).not.toContain("第三题");
        // unanswered as it is, Enter sends nothing
        await press("Enter");
        await flush();
        expect(calls).toEqual([]);
      } finally {
        vi.useRealTimers();
      }
    });

    it("going to another question by its dot right after a pick stays there (the pick's slide is cancelled)", async () => {
      vi.useFakeTimers();
      try {
        act(() => root.render(<InteractionCard ix={threeQuestions} />));
        act(() => cardRoot().focus());
        await press("1");
        act(() => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-interactions.question_n", { n: 3 })}"]`)!.click());
        act(() => vi.advanceTimersByTime(400));
        expect(host.textContent).toContain(threeQuestions.questions![2].question);
      } finally {
        vi.useRealTimers();
      }
    });

    it("a card this page cannot answer (a disabled fieldset) takes no keys: nothing is picked, nothing sent", async () => {
      Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s", source_kind: "codex_history" } as Session] } });
      act(() => root.render(<InteractionCard ix={question} />));
      expect(host.querySelector("fieldset[disabled]")).toBeTruthy();
      act(() => cardRoot().focus());
      await press("1");
      await press("Enter");
      await flush();
      for (const b of host.querySelectorAll("button[aria-pressed]")) expect(b.getAttribute("aria-pressed")).toBe("false");
      expect(calls).toEqual([]);
    });

    it("keeps typing and IME composition to the fields: a digit in the card's input picks nothing", async () => {
      act(() => root.render(<InteractionCard ix={question} />));
      const field = host.querySelector("input")!;
      act(() => field.focus());
      await press("1", "input");
      await press("1", "input", { isComposing: true });
      await flush();
      for (const b of host.querySelectorAll("button[aria-pressed]")) expect(b.getAttribute("aria-pressed")).toBe("false");
      expect(calls).toEqual([]);
    });

    it("shows the key hints only while the card holds keyboard focus", async () => {
      act(() => root.render(<InteractionCard ix={question} />));
      const hints = () => [...host.querySelectorAll("button[aria-pressed]")].map((b) => b.querySelectorAll("kbd, [data-key-hint]").length);
      expect(hints().every((n) => n === 0)).toBe(true);
      act(() => cardRoot().focus());
      await press("2"); // a key first, so the hints' state has gone through a render
      expect(host.querySelectorAll("button[aria-pressed]")[0]!.querySelectorAll("[data-key-hint]").length).toBe(1); // the digit badge
      act(() => cardRoot().blur());
      await act(async () => { await Promise.resolve(); });
      expect(hints().every((n) => n === 0)).toBe(true);
    });

    it("shows the Enter badge by the send button only while the card holds keyboard focus", async () => {
      const multi = { ...question, id: "q_multi", questions: [{ ...question.questions![0], multi_select: true }] } as Interaction;
      act(() => root.render(<InteractionCard ix={multi} />));
      expect(host.querySelector("[data-card-actions] kbd")).toBeFalsy();
      act(() => cardRoot().focus());
      await press("1");
      expect(host.querySelector("[data-card-actions] kbd")).toBeTruthy();
      act(() => cardRoot().blur());
      await act(async () => { await Promise.resolve(); });
      expect(host.querySelector("[data-card-actions] kbd")).toBeFalsy();
    });
  });
});

describe("dispatch", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({ apiOp: vi.fn(async () => ({})) }))());
  });

  beforeAll(() => {
    mediaStub.use = dispatchStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const plan = wireInteractions.find(({ name }) => name === "interaction_plan")!.input.interaction as Interaction;

  const session: Session = { machine_id: plan.machine_id, session_id: plan.session_id, state: "needs_you" } as Session;

  let host: HTMLDivElement;

  let root: Root;

  beforeAll(async () => { await loadPages(); });

  beforeEach(() => {
    vi.mocked(apiOp).mockClear();
    getState().sessions = { [session.machine_id]: [session] };
    host = document.body.appendChild(document.createElement("div"));
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
  });

  it("shows a legacy plan with a link to its session's terminal", async () => {
    await act(async () => root.render(<InteractionCard ix={plan} />));
    const heading = plan.plan!.split("\n")[0].slice(3);
    await vi.waitFor(() => expect(host.querySelector("h2")?.textContent).toBe(heading));
    expect(host.textContent).toContain(t("chat-interactions.plan_terminal"));
    const link = host.querySelector("a")!;
    expect(link.textContent).toBe(t("chat-interactions.screen_open_terminal"));
    expect(routeAt(link.href)).toEqual({ name: "session", mid: plan.machine_id, sid: plan.session_id, view: "term" });
    expect(host.querySelector("input, [data-card-answer], [data-card-actions]")).toBeNull();
    expect(apiOp).not.toHaveBeenCalled();
  });

  it("shows the plan on a read-only session without offering a terminal it cannot open", async () => {
    getState().sessions = { [session.machine_id]: [{ ...session, source_kind: "runtime", capabilities: { read: true } } as Session] };
    await act(async () => root.render(<InteractionCard ix={plan} />));
    expect(host.textContent).toContain(t("chat-interactions.plan_terminal"));
    expect(host.querySelector("a, input, button")).toBeNull();
  });

  it("keeps an unfamiliar wire kind visible without interpreting its payload as terminal input", async () => {
    const ix = JSON.parse(`{
    "id": "future", "machine_id": "m1", "session_id": "s1", "kind": "future_request",
    "summary": "Review the migration findings", "interactive_terminal_id": "unrelated",
    "dialog": { "command": "npm test" }
  }`) as Interaction;
    await act(async () => root.render(<InteractionCard ix={ix} />));
    expect(host.textContent).toContain(ix.summary);
    expect(host.textContent).toContain(t("chat-interactions.unsupported_hint"));
    expect(host.querySelector("input, button, a, [data-card-actions]")).toBeNull();
    expect(apiOp).not.toHaveBeenCalled();
  });

  it.each(["future_request", "constructor"])("keeps an unfamiliar wire kind %s visible in the folded dock", async (kind) => {
    const ix = { ...plan, id: "future", kind: kind as Interaction["kind"], summary: undefined };
    await act(async () => root.render(
      <PendingCards interactions={[ix]} answered={[]} narrow keyboard onDismissKeyboard={() => {}} />,
    ));
    expect(host.querySelector("[data-chat-cards-fold]")?.textContent).toContain(t("app.title_request"));
  });

  it("keeps a malformed connection approval off generic permission and terminal controls", async () => {
    const ix: Interaction = {
      ...plan, kind: "screen", tool_name: "connection_approval", interactive_terminal_id: "unrelated",
      expires_at: new Date(Date.now() + 60_000).toISOString(),
    };
    await act(async () => root.render(<InteractionCard ix={ix} />));
    expect(host.querySelector('[role="alert"]')?.textContent).toBe(t("connections.unavailable"));
    expect(host.querySelector("input, button, a, [data-card-actions]")).toBeNull();
    expect(apiOp).not.toHaveBeenCalled();
  });
});

// An MCP form or link card (AGENTS/protocol/protocol.md "MCP elicitation") driven through the UI: a link is accepted only after it
// was opened from the card, and opens with noopener / noreferrer; a form sends what was typed (numbers as numbers),
// says what is missing, notes that a secret is not kept, and keeps a draft when the card is drawn anew; a schema outside
// the subset has no Submit; a session that can't approve can't open, submit or decline. The hub is faked (apiOp).
describe("elicitation", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = elicitationStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
  };

  const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label) as HTMLButtonElement | undefined;

  const click = async (el: Element | undefined) => {
    expect(el, "element").toBeTruthy();
    await act(async () => (el as HTMLElement).click());
    await flush();
  };

  function type(input: HTMLInputElement, value: string) {
    const set = Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!;
    act(() => {
      set.call(input, value);
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
  }

  const noNavigation = (e: Event) => e.preventDefault();

   // jsdom does not open tabs

  const session = (s: Partial<Session> = {}) => {
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s", ...s } as Session] }, interactions: [], answered: {} });
  };

  const LINK = "https://auth.example.com/authorize?state=1";

  const urlIx: Interaction = {
    id: "ix_url", machine_id: "m", session_id: "s", kind: "elicitation", mcp_server_name: "plugin_persona",
    elicitation: { mode: "url", message: "登录一下", url: LINK },
  };

  const formIx = (schema: Record<string, unknown>): Interaction => ({
    id: "ix_form", machine_id: "m", session_id: "s", kind: "elicitation", mcp_server_name: "example-mcp",
    elicitation: { mode: "form", message: "请填写", requested_schema: schema },
  });

  const schema = {
    type: "object",
    required: ["env", "count"],
    properties: {
      env: { type: "string", title: "环境" },
      count: { type: "integer", title: "数量", minimum: 1 },
      offset: { type: "integer", title: "偏移" },
      token: { type: "string", title: "令牌", format: "password" },
    },
  };

  const render = (ix: Interaction) => act(() => root.render(<InteractionCard ix={ix} />));

  const input = (label: string) => {
    const l = [...host.querySelectorAll("label")].find((x) => x.textContent?.startsWith(label));
    return document.getElementById(l!.htmlFor) as HTMLInputElement;
  };

  beforeEach(() => {
    calls.length = 0;
    session();
    document.addEventListener("click", noNavigation);
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    document.removeEventListener("click", noNavigation);
    dropElicitationDraft("ix_url");
    dropElicitationDraft("ix_form");
  });

  describe("MCP 链接卡片", () => {
    it("打开链接之前不能继续；链接不带 opener 和 referrer；服务器名同安卓", async () => {
      render(urlIx);
      expect(host.textContent).toContain("MCP 服务器：Persona");
      expect(button("已打开，继续")!.disabled).toBe(true);
      const link = host.querySelector<HTMLAnchorElement>("a[target=_blank]")!;
      expect(link.getAttribute("href")).toBe(LINK);
      expect(link.rel.split(" ").sort()).toEqual(["noopener", "noreferrer"]);
      await click(link);
      expect(button("已打开，继续")!.disabled).toBe(false);
      await click(button("已打开，继续"));
      expect(calls).toEqual([{ path: "/interactions/ix_url/resolve", body: { action: "accept" } }]);
    });

    it("重新画出来的卡片记得已经打开过", async () => {
      render(urlIx);
      await click(host.querySelector("a[target=_blank]")!);
      act(() => root.unmount());
      root = createRoot(host);
      render(urlIx);
      expect(button("已打开，继续")!.disabled).toBe(false);
    });

    it("拒绝、取消直接发出", async () => {
      render(urlIx);
      await click(button("拒绝"));
      render({ ...urlIx, id: "ix_url2" });
      await click(button("取消"));
      expect(calls.map((c) => c.body)).toEqual([{ action: "decline" }, { action: "cancel" }]);
    });

    it("does not open a link or submit a decision from a read-only session", async () => {
      session({ source_kind: "runtime", capabilities: { approve: false } } as Partial<Session>);
      await act(async () => root.render(<InteractionCard ix={urlIx} />));
      expect(host.querySelector("a[target=_blank]")).toBeNull();
      expect(host.querySelector("fieldset")!.disabled).toBe(true);
      for (const b of host.querySelectorAll("button")) expect(b.matches(":disabled")).toBe(true);
    });
  });

  describe("MCP 表单卡片", () => {
    it.each([
      [{ type: "string", format: "date-time" }, ["2026-02-30T12:00:00Z", "2026-01-01T24:00:00Z"], "2028-02-29T12:00:00+05:30", "2028-02-29T12:00:00+05:30"],
      [{ type: "integer" }, ["9007199254740993", "9007199254740990.5", "1e-400"], "2e3", 2000],
    ] as const)("blocks invalid scalar input without resolving and accepts a valid correction: %j", async (field, invalid, corrected, expected) => {
      render(formIx({ type: "object", required: ["value"], properties: { value: { ...field, title: "Value" } } }));
      for (const value of invalid) {
        type(input("Value"), value);
        expect(button(t("chat-interactions.submit"))!.disabled).toBe(true);
        expect(input("Value").getAttribute("aria-invalid")).toBe("true");
        await click(button(t("chat-interactions.submit")));
        expect(calls).toEqual([]);
      }
      type(input("Value"), corrected);
      expect(input("Value").hasAttribute("aria-invalid")).toBe(false);
      expect(button(t("chat-interactions.submit"))!.disabled).toBe(false);
      await click(button(t("chat-interactions.submit")));
      expect(calls).toEqual([{ path: "/interactions/ix_form/resolve", body: { action: "accept", content: { value: expected } } }]);
    });

    it("没填的必填项直接说出来，填好后发出数字和文字", async () => {
      render(formIx(schema));
      expect(button("提交")!.disabled).toBe(true);
      expect([...host.querySelectorAll("[role=alert]")].map((e) => e.textContent)).toEqual(["请填写这一项", "请填写这一项"]);
      expect(host.textContent).toContain("此项不会保存，离开后需重新填写");
      expect(input("数量").inputMode).toBe("numeric");
      expect(input("偏移").inputMode).toBe(""); // may be negative: the phone keypad has no minus
      type(input("环境"), "prod");
      type(input("数量"), "3");
      type(input("偏移"), "-2");
      expect(button("提交")!.disabled).toBe(false);
      await click(button("提交"));
      expect(calls).toEqual([{ path: "/interactions/ix_form/resolve", body: { action: "accept", content: { env: "prod", count: 3, offset: -2 } } }]);
    });

    it("重新画出来的卡片留着填过的，不留密码", () => {
      render(formIx(schema));
      type(input("环境"), "prod");
      type(input("令牌"), "secret");
      act(() => root.unmount());
      root = createRoot(host);
      render(formIx(schema));
      expect(input("环境").value).toBe("prod");
      expect(input("令牌").value).toBe("");
    });

    it("子集之外的表单没有提交，叫你到终端处理", () => {
      render(formIx({ type: "object", properties: { x: { type: "object" } } }));
      expect(button("提交")).toBeUndefined();
      expect(button("拒绝")).toBeTruthy();
      expect(host.textContent).toContain("终端");
    });
  });

  function expectSecretInput(el: HTMLInputElement) {
    expect(el.type).toBe("password");
    expect(el.autocomplete).toBe("one-time-code");
    expect(el.getAttribute("autocapitalize")).toBe("off");
    expect(el.getAttribute("autocorrect")).toBe("off");
    expect(el.getAttribute("spellcheck")).toBe("false");
    expect(el.getAttribute("data-1p-ignore")).toBe("true");
    expect(el.getAttribute("data-lpignore")).toBe("true");
    expect(el.getAttribute("data-bwignore")).toBe("true");
  }

  function expectOrdinaryInput(el: HTMLInputElement) {
    expect(el.type).toBe("text");
    expect(el.autocomplete).toBe("off");
    for (const attr of ["autocapitalize", "autocorrect", "spellcheck", "data-1p-ignore", "data-lpignore", "data-bwignore"]) {
      expect(el.hasAttribute(attr), attr).toBe(false);
    }
  }

  describe("secret input browser hints and removal", () => {
    it("keeps terminal input visible and clears a sensitive value on removal", () => {
      const ix: Interaction = { id: "ix_screen", machine_id: "m", session_id: "s", kind: "screen", secret: true };
      render(ix);
      const secret = host.querySelector("input")!;
      expect(secret.type).toBe("text");
      expect(secret.autocomplete).toBe("off");
      expect(secret.hasAttribute("data-1p-ignore")).toBe(true);
      type(secret, "synthetic-terminal-secret");
      expect(secret.value).toBe("synthetic-terminal-secret");
      act(() => root.render(null));
      expect(secret.value).toBe("");
      expect(secret.isConnected).toBe(false);

      render({ ...ix, secret: false });
      const ordinary = host.querySelector("input")!;
      expectOrdinaryInput(ordinary);
      type(ordinary, "public text");
      act(() => root.render(null));
      expect(ordinary.value).toBe("public text");
    });

    it("clears MCP secret fields on removal while leaving non-secret field behavior unchanged", () => {
      render(formIx({
        type: "object",
        properties: {
          code: { type: "string", title: "Code", format: "password" },
          hidden: { type: "string", title: "Hidden", writeOnly: true },
          name: { type: "string", title: "Name" },
        },
      }));
      const secrets = [input("Code"), input("Hidden")];
      for (const el of secrets) {
        expectSecretInput(el);
        type(el, "synthetic-mcp-secret");
      }
      const ordinary = input("Name");
      expectOrdinaryInput(ordinary);
      type(ordinary, "public name");
      act(() => root.render(null));
      for (const el of secrets) {
        expect(el.value).toBe("");
        expect(el.isConnected).toBe(false);
      }
      expect(ordinary.value).toBe("public name");
    });
  });
});

// A waiting card of five questions, four described options each, over the composer. On a compact dock (a phone, a
// phone-width panel) the dock's cards box is the one scroller: a scroll box of the card's own inside it, capped taller
// than that box and with overscroll-contain, took every swipe that started on the card, so the last options, the
// own-answer field and the answers stayed out of reach. On a wide dock the card keeps its capped box, and the wheel at
// its end goes on to the dock's box.
describe("many questions", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = manyQuestionsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const draft: Interaction = {
    id: "draft-question", machine_id: "m", session_id: "s", kind: "question",
    tool_name: "request_user_input",
    questions: [
      { question: "Which checks?", multi_select: true, options: [{ label: "Plans", description: "" }, { label: "Build", description: "" }] },
      { question: "Additional detail?", options: [] },
    ],
  };

  const COUNT = 5;

  const MULTI = 3;

  const ask: Interaction = {
    id: "five", machine_id: "m", session_id: "s", kind: "question", tool_name: "AskUserQuestion",
    questions: Array.from({ length: COUNT }, (_, i) => ({
      question: `Question ${i + 1}?`, header: `Part ${i + 1}`, multi_select: i + 1 === MULTI,
      options: ["A", "B", "C", "D"].map((x) => ({ label: `${i + 1}${x}`, description: "A description long enough to wrap on a phone." })),
    })),
  };

  const CAP = "max-h-[min(52dvh,420px)]";

  let host: HTMLDivElement;

  let root: Root;

  const draw = (narrow: boolean, ix = ask) => act(async () => root.render(<PendingCards interactions={[ix]} answered={[]} narrow={narrow} keyboard={false} onDismissKeyboard={() => {}} />));

  const card = () => host.querySelector<HTMLElement>("[data-card] [data-pending-card]")!;

  const field = () => card().querySelector<HTMLInputElement>(`input[aria-label="${t("chat-interactions.custom_answer")}"]`)!;

  /** The element's nearest ancestor drawn to scroll vertically (by its classes: jsdom lays nothing out). */
  const scroller = (el: Element) => {
    for (let p = el.parentElement; p; p = p.parentElement) if (/\boverflow-y-auto\b/.test(p.className)) return p;
    return null;
  };

  /** A real pointer or touch click: a press carries detail 1, unlike a keyboard or programmatic click. */
  const tap = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 })));

  const option = (label: string) => [...card().querySelectorAll<HTMLButtonElement>("button[aria-pressed]")].find((b) => b.textContent?.includes(label))!;

  const answerButton = (label: string) => [...card().querySelectorAll<HTMLButtonElement>("[data-card-actions] button")].filter((b) => b.getAttribute("aria-label") === label).at(-1)!;

  beforeEach(() => {
    vi.useFakeTimers();
    calls.length = 0;
    resetChatTapGuardForTest();
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s", assistant: true } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    clearInteractionDrafts();
    reset();
    vi.useRealTimers();
  });

  describe("a card of five questions", () => {
    it("moves scrolling from the card to the dock when compact and keeps answers in reach", async () => {
      const box = "[data-chat-cards]";
      await draw(false);
      expect(card().closest("[data-card]")?.getAttribute("data-card")).toBe(ask.id);
      expect(card().className).toContain(CAP);
      const body = card().querySelector<HTMLElement>("[data-docked-card-scroll]")!;
      expect(body.className).toContain("overflow-y-auto");
      expect(body.className).not.toContain("overscroll-contain");
      expect(scroller(field())).toBe(body);

      await draw(true);
      expect(card().closest("[data-card]")?.getAttribute("data-card")).toBe(ask.id);
      expect(card().className).not.toContain(CAP);
      expect(card().querySelector("[data-docked-card-scroll]")).toBeNull();
      // the own-answer field, the last option and the answers all scroll in the dock's box, nothing in between
      expect(scroller(field())).toBe(host.querySelector(box));
      expect(scroller(option("1D"))).toBe(host.querySelector(box));
      expect(card().querySelector("[data-card-actions]")!.className).toMatch(/^sticky -bottom-1 /);
      // the minimize button keeps its room on the card's top row either way
      expect(card().querySelector(".pe-12")).not.toBeNull();
    });

    it("takes each question's last option, the multi-select's Next and a written last answer, and sends all five", async () => {
      await draw(true);
      for (let n = 1; n < COUNT; n++) {
        expect(card().getAttribute("aria-label")).toBe(`Question ${n}?`);
        // a new option set is held for the mis-tap guard's window
        act(() => vi.advanceTimersByTime(500));
        tap(option(`${n}D`));
        expect(option(`${n}D`).getAttribute("aria-pressed")).toBe("true");
        if (n === MULTI) tap(answerButton(t("chat-interactions.next_question")));
        else act(() => vi.advanceTimersByTime(400)); // a single choice slides on by itself
      }
      expect(card().getAttribute("aria-label")).toBe(`Question ${COUNT}?`);
      act(() => {
        field().focus();
        Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(field(), "A written answer");
        field().dispatchEvent(new Event("input", { bubbles: true }));
      });
      const send = answerButton(t("chat-interactions.send_answer"));
      expect(send.disabled).toBe(false);
      act(() => vi.advanceTimersByTime(500));
      tap(send);
      await act(async () => {});
      expect(calls).toHaveLength(1);
      expect(calls[0].path).toBe("/interactions/five/resolve");
      expect(calls[0].body).toEqual({ answers: {
        "Question 1?": "1D", "Question 2?": "2D", "Question 3?": "3D", "Question 4?": "4D", "Question 5?": "A written answer",
      } });
    });
  });

  it("keeps the focused input through a dock layout change and restores a multi-question draft after remount", async () => {
    getState().sessions = { m: [{ machine_id: "m", session_id: "s" } as Session] };
    const page = (n: number) => [...host.querySelectorAll("button")].find((b) => b.ariaLabel === t("chat-interactions.question_n", { n }))!;
    await draw(false, draft);
    act(() => option("Plans").click());
    act(() => page(2).click());
    const input = field();
    act(() => {
      input.focus();
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "Detail to keep");
      input.dispatchEvent(new Event("input", { bubbles: true }));
      input.setSelectionRange(2, 8, "backward");
      input.dispatchEvent(new KeyboardEvent("keyup", { key: "ArrowLeft", bubbles: true }));
    });
    await draw(true, draft);
    expect(field()).toBe(input);
    expect(document.activeElement).toBe(input);
    expect([input.value, input.selectionStart, input.selectionEnd, input.selectionDirection]).toEqual(["Detail to keep", 2, 8, "backward"]);
    act(() => root.render(null));
    await draw(true, draft);
    expect(field().value).toBe("Detail to keep");
    expect([field().selectionStart, field().selectionEnd, field().selectionDirection]).toEqual([2, 8, "backward"]);
    act(() => page(1).click());
    expect(option("Plans").getAttribute("aria-pressed")).toBe("true");
    expect(calls).toHaveLength(0);
  });
});

// Script asks opt into the chat's Markdown renderer with format: "markdown" (#10857). Missing and unknown formats
// keep their literal card containers, and rendering a question never changes its original answer key.
describe("markdown", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = markdownStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const source = [
    "**Deploy** the release?",
    "",
    "- Run tests",
    "- Check logs",
    "",
    "| Step | State |",
    "| --- | --- |",
    "| Build | Ready |",
  ].join("\n");

  const permission = (format?: string): Interaction => ({
    id: "p_markdown", machine_id: "m", session_id: "s", kind: "permission", tool_name: "personad_ask",
    agent: "script", summary: source, ...(format === undefined ? {} : { format }),
  });

  const question = (format?: string): Interaction => ({
    id: "q_markdown", machine_id: "m", session_id: "s", kind: "question", tool_name: "personad_ask",
    agent: "script", questions: [{ question: source, multi_select: false, options: [{ label: "A" }, { label: "B" }] }],
    ...(format === undefined ? {} : { format }),
  });

  let host: HTMLDivElement;

  let root: Root;

  const show = (ix: Interaction) => act(() => root.render(<InteractionCard ix={ix} />));

  const card = () => host.querySelector<HTMLElement>("[data-card]")!;

  function expectChatMarkdown() {
    const rendered = card().querySelector<HTMLElement>(".prose-j");
    expect(rendered).not.toBeNull();
    expect(rendered!.querySelector("strong")?.textContent).toBe("Deploy");
    expect([...rendered!.querySelectorAll("ul > li")].map((li) => li.textContent)).toEqual(["Run tests", "Check logs"]);
    expect([...rendered!.querySelectorAll("table th")].map((th) => th.textContent)).toEqual(["Step", "State"]);
    expect([...rendered!.querySelectorAll("table td")].map((td) => td.textContent)).toEqual(["Build", "Ready"]);
  }

  function expectNoMarkdown() {
    expect(card().querySelector(".prose-j")).toBeNull();
    expect(card().querySelector("strong, ul, ol, table")).toBeNull();
  }

  beforeEach(() => {
    calls.length = 0;
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s" } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  it("renders Markdown only for an explicitly formatted permission summary", () => {
    const literal = () => {
      expect(card().querySelector("pre")?.textContent).toBe(source);
      expectNoMarkdown();
    };
    show(permission());
    literal();
    show(permission("markdown"));
    expectChatMarkdown();
    show(permission("html"));
    literal();
  });

  it("keeps the raw question as the answer key when its title switches to Markdown", async () => {
    const literal = () => {
      expect([...card().querySelectorAll("div")].some((el) => !el.children.length && el.textContent === source)).toBe(true);
      expectNoMarkdown();
    };
    show(question());
    literal();
    show(question("html"));
    literal();
    show(question("markdown"));
    expectChatMarkdown();
    const option = [...card().querySelectorAll<HTMLButtonElement>("button[aria-pressed]")].find((b) => b.textContent?.includes("A"))!;
    await act(async () => option.click());
    await act(async () => card().querySelector<HTMLButtonElement>(`[aria-label="${t("chat-interactions.send_answer")}"]`)!.click());
    expect(calls).toEqual([{ path: "/interactions/q_markdown/resolve", body: { answers: { [source]: "A" } } }]);
  });
});

describe("permission", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({ apiOp: request }))());
  });

  beforeAll(() => {
    mediaStub.use = permissionStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const permission = { id: "p_1", machine_id: "m", session_id: "s", kind: "permission", tool_name: "Bash", tool_input: { command: "npm test" }, summary: "Run the tests" } as Interaction;

  let host: HTMLDivElement;

  let root: Root;

  const holdAnswer = () => {
    let reject!: (error: Error) => void;
    request.mockImplementationOnce(() => new Promise((_, fail) => { reject = fail; }));
    return () => act(async () => reject(new Error("Synthetic refusal")));
  };

  const buttons = () => [...host.querySelectorAll<HTMLButtonElement>("[data-card] button")];

  const button = (label: string) => buttons().find((b) => b.textContent === label)!;

  const locked = (b: HTMLButtonElement) => b.disabled || !!b.closest("fieldset[disabled]");

  beforeEach(() => {
    request.mockReset().mockResolvedValue({ ok: true });
    upsertSession({ machine_id: "m", session_id: "s", title: "Demo", state: "needs_you" } as Session);
    Object.assign(getState(), { interactions: [permission], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  describe("an answer on its way", () => {
    it("keeps the card's answers disabled across a remount and says which answer waits to go", async () => {
      act(() => root.render(<InteractionCard ix={permission} />));
      expect(buttons().some(locked)).toBe(false);
      expect(host.querySelector("[data-card-pending]")).toBeNull();
      const refuse = holdAnswer();
      act(() => button(t("chat-interactions.allow")).click());
      // the chat is left and opened again: the card mounts afresh, its own busy state gone
      act(() => root.render(null));
      act(() => root.render(<InteractionCard ix={permission} />));
      const answers = [t("chat-interactions.deny"), t("chat-interactions.always_allow"), t("chat-interactions.allow"), t("chat-interactions.hand_back")];
      expect(answers.map((l) => locked(button(l)))).toEqual([true, true, true, true]);
      // the hub is not connected in this test: it goes once it is back
      expect(host.querySelector("[data-card-pending]")?.textContent).toBe(t("chat-interactions.pending_offline", { answer: t("lib-answered.allowed") }));
      act(() => button(t("chat-interactions.deny")).click());
      expect(request).toHaveBeenCalledExactlyOnceWith("/interactions/p_1/resolve", expect.objectContaining({ json: { allow: true } }));
      // refused for good (not a gap): the card can be answered again
      await refuse();
      expect(host.querySelector("[data-card-pending]")).toBeNull();
      expect(locked(button(t("chat-interactions.deny")))).toBe(false);
    });

    it("with the hub connected, says it only once the answer takes a moment: one delivered at once shows no line", async () => {
      vi.useFakeTimers();
      Object.assign(getState(), { conn: "online" });
      act(() => root.render(<InteractionCard ix={permission} />));
      const refuse = holdAnswer();
      act(() => button(t("chat-interactions.allow")).click());
      expect(locked(button(t("chat-interactions.deny")))).toBe(true);
      expect(host.querySelector("[data-card-pending]")).toBeNull();
      act(() => vi.advanceTimersByTime(PENDING_LINE_MS - 1));
      expect(host.querySelector("[data-card-pending]")).toBeNull();
      act(() => vi.advanceTimersByTime(1));
      expect(host.querySelector("[data-card-pending]")?.textContent).toBe(t("chat-interactions.pending_sending", { answer: t("lib-answered.allowed") }));
      await refuse();
      expect(host.querySelector("[data-card-pending]")).toBeNull();
    });
  });

  it("says on the card that its answer did not arrive, and sends that one again; a changed answer goes by its own button", async () => {
    request.mockRejectedValue(new Error("offline"));
    act(() => root.render(<InteractionCard ix={permission} />));
    await act(async () => button(t("chat-interactions.allow")).click());
    const note = () => host.querySelector<HTMLElement>("[data-answer-failed]");
    const retry = () => host.querySelector<HTMLButtonElement>('[data-testid="answer-retry"]');
    expect(note()?.textContent).toBe(t("chat-interactions.not_delivered") + t("ui-errornotice.details") + t("app.retry"));
    // what got in the way is a press away
    expect(note()!.querySelector("[data-error-details]")).toBeNull();
    act(() => note()!.querySelector<HTMLButtonElement>("button[aria-expanded]")!.click());
    expect(note()!.querySelector("[data-error-details]")!.textContent).toBe("offline");
    // still there when the card is closed and opened again
    act(() => root.render(null));
    act(() => root.render(<InteractionCard ix={permission} />));
    expect(note()).not.toBeNull();
    request.mockResolvedValue({ ok: true });
    await act(async () => retry()!.click());
    expect(request.mock.calls.map(([, init]) => (init as { json: unknown }).json)).toEqual([{ allow: true }, { allow: true }]);
    expect(note()).toBeNull();
  });

  it("says it beside the buttons in the tray, in sight however long the card is", async () => {
    request.mockRejectedValue(new Error("offline"));
    act(() => root.render(<TrayCard.Provider value={{ sends: "card" }}><InteractionCard ix={permission} /></TrayCard.Provider>));
    await act(async () => button(t("chat-interactions.allow")).click());
    expect([...host.querySelectorAll("[data-answer-failed]")].map((note) => note.closest("[data-card-actions]") !== null)).toEqual([true]);
    expect(host.querySelector("[data-card-actions]")!.textContent).toContain(t("chat-interactions.not_delivered") + t("ui-errornotice.details") + t("app.retry"));
  });

  /** The chat's dock as ChatView feeds it: this session's pending cards and the ones just answered here. */
  function Dock() {
    const interactions = useStore((s) => s.interactions);
    const answered = useStore((s) => Object.values(s.answered));
    return <PendingCards interactions={interactions} answered={answered} narrow={false} keyboard={false} onDismissKeyboard={() => {}} />;
  }

  it("hands a request back once from below the body and replaces it with a named receipt", async () => {
    const ask = vi.spyOn(window, "confirm");
    act(() => root.render(<Dock />));
    const card = host.querySelector<HTMLElement>("[data-card]")!;
    const frame = card.querySelector<HTMLElement>("[data-pending-card]")!;
    const footer = frame.querySelector("[data-card-actions]")!;
    expect(frame.classList.contains("bg-surface")).toBe(true);
    expect(frame.classList.contains("shadow-card")).toBe(true);
    expect(footer.classList.contains("border-line")).toBe(true);
    expect(footer.classList.contains("bg-inset")).toBe(true);
    expect(frame.querySelector(".text-attention")?.textContent).toContain(t("chat-interactions.permission_kicker"));
    expect(frame.querySelector(".bg-green-tint, .bg-orange-tint, .bg-ai-tint, .bg-red-tint, .text-red")).toBeNull();
    const dismiss = card.querySelector<HTMLButtonElement>("button[data-card-answer]")!;
    expect(dismiss.textContent).toBe(t("chat-interactions.hand_back"));
    expect(dismiss.getAttribute("aria-label")).toBe(t("chat-interactions.hand_back"));
    const head = card.querySelector("[data-card-keys] > div > div")!;
    expect(head.contains(dismiss)).toBe(false);
    expect(head.querySelector("button")).toBeNull();
    await act(async () => dismiss.click());
    expect(ask).not.toHaveBeenCalled();
    expect(request).toHaveBeenCalledExactlyOnceWith("/interactions/p_1/resolve", expect.objectContaining({ json: { dismiss: true } }));
    expect(host.querySelector("[data-card]")).toBeNull();
    const receipt = host.querySelector<HTMLElement>('[data-answered="p_1"]')!;
    expect(receipt.textContent).toBe(t("chat-interactions.handed_back") + "Run the tests");
    expect(receipt.querySelector("[data-answered-about]")?.textContent).toBe("Run the tests");
    expect(getState().answered.p_1).toMatchObject({ handedBack: true });
  });

  it.each(["en", "zh-Hans"])("renders the published permission scope and sends only an explicit choice in %s", async (lang) => {
    await initI18n(lang);
    try {
      const sample = wireInteractions.find(({ name }) => name === "interaction_permission")!.input.interaction;
      if (!isInteraction(sample)) throw new Error("missing permission sample");
      const card = { ...permission, always_scope: sample.always_scope, always_honored: sample.always_honored };
      const show = (ix: Interaction) => {
        getState().interactions = [ix];
        act(() => root.render(<InteractionCard ix={ix} />));
        return host.querySelector("[data-card-note]")?.textContent;
      };
      const always = t("chat-interactions.always_allow");
      expect(show(card)).toBe(t("chat-interactions.always_scope_commands"));
      const file = { ...card, agent: "example", tool_name: "Write", always_scope: "directory" };
      expect(show(file)).toBe(t("chat-interactions.always_scope_directory"));
      const tool = { ...file, always_scope: "tool", tool_name_title: "Example" };
      expect(cardTapKey(tool)).not.toBe(cardTapKey(file));
      expect(show({ ...tool, always_honored: false, always_label: "Example" })).toBeUndefined();
      expect(button(always)).toBeUndefined();
      expect(show(tool)).toBe(t("chat-interactions.always_scope_tool", { tool: "Example" }));
      expect(request).not.toHaveBeenCalled();
      await act(async () => button(always).click());
      expect(request).toHaveBeenCalledExactlyOnceWith("/interactions/p_1/resolve", expect.objectContaining({ json: { allow: true, always: true } }));
    } finally {
      await initI18n("zh-Hans");
    }
  });

  it("updates Always allow as support changes and preserves the default for legacy cards", () => {
    const show = (ix: Interaction) => {
      getState().interactions = [ix];
      act(() => root.render(<InteractionCard ix={ix} />));
    };
    const card = { ...permission, tool_name: "computer_run", tool_input: { command: "pwd" }, tool_title: "iPhone control" };
    const always = t("chat-interactions.always_allow");
    show({ ...card, always_honored: false });
    expect(button(always)).toBeUndefined();
    expect(button(t("chat-interactions.allow"))).toBeDefined();
    expect(host.textContent).not.toContain(t("chat-interactions.always_scope_tool", { tool: "computer_run" }));
    expect(host.textContent).toContain(t("chat-interactions.permission_title", { tool: "iPhone control" }));
    show({ ...card, always_honored: true });
    expect(button(always)).toBeDefined();
    act(() => root.render(null));
    show(permission);
    expect(button(always)).toBeDefined();
    expect(host.textContent).toContain(t("chat-interactions.permission_title", { tool: "Bash" }));
  });

  it("shows the conversation and original message, with raw internal fields only on demand", () => {
    const ix = {
      id: "ix_lark", machine_id: "m", session_id: "s", kind: "permission", tool_name: "ex",
      summary: "以你的身份在飞书上回复「发布群」里 Example User 的消息（话题回复）\n原消息：Can we ship on Friday?\n正文：\nI will check the build",
      tool_input: { text: "I will check the build", clientId: "internal-client", expectedSenderId: "internal-sender" },
    } as Interaction;
    getState().interactions = [ix];
    act(() => root.render(<InteractionCard ix={ix} />));
    const text = host.textContent ?? "";
    expect(text).toContain("发布群");
    expect(text).toContain("Example User");
    expect(text).toContain("Can we ship on Friday?");
    expect(text).toContain("I will check the build");
    expect(text).not.toContain("internal-client");
    expect(text).not.toContain("expectedSenderId");
    expect(text).not.toContain("clientId");
    const show = Array.from(host.querySelectorAll("button")).find((b) => b.textContent === t("chat-interactions.show_input"));
    expect(show).toBeDefined();
    act(() => show!.click());
    expect(host.textContent).toContain("internal-client");
    expect(host.textContent).toContain("expectedSenderId");
  });
});

// A single-question, single-choice card sends on the first option tap. Multiple questions still paginate, and a
// multi-select still waits for its send arrow.
describe("questions", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = questionsStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  // A nil options slice on the wire still offers a write-in field.
  const freeText = JSON.parse(
    '{"id":"cxq_1","machine_id":"m","session_id":"s","kind":"question","agent":"codex","tool_name":"request_user_input",' +
      '"questions":[{"question":"What should the release branch be called?","header":"Branch","multi_select":false,"options":null}]}',
  ) as Interaction;

  const single = {
    id: "q_single", machine_id: "m", session_id: "s", kind: "question", tool_name: "AskUserQuestion",
    questions: [{ question: "Which library?", multi_select: false, options: [{ label: "A" }, { label: "B" }] }],
  } as Interaction;

  const multiple = {
    id: "q_multiple", machine_id: "m", session_id: "s", kind: "question", tool_name: "AskUserQuestion",
    questions: [
      { question: "First question", multi_select: false, options: [{ label: "A" }, { label: "B" }] },
      { question: "Second question", multi_select: false, options: [{ label: "C" }, { label: "D" }] },
    ],
  } as Interaction;

  const multi = {
    id: "q_multi", machine_id: "m", session_id: "s", kind: "question", tool_name: "AskUserQuestion",
    questions: [{ question: "Which libraries?", multi_select: true, options: [{ label: "A" }, { label: "B" }] }],
  } as Interaction;

  let host: HTMLDivElement;

  let root: Root;

  const write = (value: string) => act(() => {
    const input = customAnswer();
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, value);
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });

  const option = (label: string) => [...host.querySelectorAll<HTMLButtonElement>("button[aria-pressed]")].find((b) => b.textContent?.includes(label))!;

  const sendButton = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-interactions.send_answer")}"]`)!;

  const customAnswer = () => host.querySelector<HTMLInputElement>(`input[aria-label="${t("chat-interactions.custom_answer")}"]`)!;

  beforeEach(() => {
    calls.length = 0;
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s" } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    clearInteractionDrafts();
    vi.useRealTimers();
  });

  describe("question card submission", () => {
    it("submits a free-text answer on Enter when the wire sends null options", async () => {
      act(() => root.render(<InteractionCard ix={freeText} />));
      expect(host.textContent).toContain("What should the release branch be called?");
      write("release/2026-11");
      await act(async () => {
        customAnswer().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true }));
      });
      expect(calls).toEqual([{ path: "/interactions/cxq_1/resolve", body: { answers: { "What should the release branch be called?": "release/2026-11" } } }]);
    });

    it("a choice only sets the answer, which can still be changed, and the button sends it once", async () => {
      act(() => root.render(<InteractionCard ix={single} />));
      expect(sendButton().disabled).toBe(true);
      await act(async () => option("A").click());
      expect(option("A").getAttribute("aria-pressed")).toBe("true");
      await act(async () => option("B").click());
      expect(option("A").getAttribute("aria-pressed")).toBe("false");
      expect(calls).toEqual([]);
      const send = sendButton();
      await act(async () => { send.click(); send.click(); });
      expect(calls).toEqual([{ path: "/interactions/q_single/resolve", body: { answers: { "Which library?": "B" } } }]);
    });

    it("submits an Antigravity question pair through the standard interaction endpoint", async () => {
      const ix: Interaction = {
        ...multiple, id: "agy-question", agent: "agy", tool_name: "ask_question",
        questions: [
          { question: "Which lane?", recommend: "Blue, primary", options: [{ label: "Blue, primary" }, { label: "Green" }] },
          { question: "Which add-ons?", multi_select: true, options: [{ label: "Logs" }, { label: "Metrics" }] },
        ],
      };
      act(() => root.render(<InteractionCard ix={ix} />));
      act(() => option("Blue, primary").click());
      expect(calls).toEqual([]);
      act(() => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-interactions.question_n", { n: 2 })}"]`)!.click());
      act(() => option("Logs").click());
      act(() => option("Metrics").click());
      expect(option("Logs").getAttribute("aria-pressed")).toBe("true");
      expect(option("Metrics").getAttribute("aria-pressed")).toBe("true");
      await act(async () => sendButton().click());
      expect(calls).toEqual([{ path: "/interactions/agy-question/resolve", body: { answers: {
        "Which lane?": "Blue, primary", "Which add-ons?": "Logs, Metrics",
      } } }]);
    });

    it("sends a written answer by the same button, trimmed", async () => {
      act(() => root.render(<InteractionCard ix={single} />));
      expect([...host.querySelectorAll("button")].some((b) => b.textContent === t("chat-interactions.hand_back"))).toBe(false);
      expect(sendButton().closest("[data-card-actions]")).not.toBeNull();
      write("  Custom library  ");
      expect(sendButton().disabled).toBe(false);
      await act(async () => sendButton().click());
      expect(calls).toEqual([{ path: "/interactions/q_single/resolve", body: { answers: { "Which library?": "Custom library" } } }]);
    });

    it("a choice takes the place of what was written", async () => {
      act(() => root.render(<InteractionCard ix={single} />));
      write("  Custom library  ");
      await act(async () => option("A").click());
      expect(customAnswer().value).toBe("");
      await act(async () => sendButton().click());
      expect(calls).toEqual([{ path: "/interactions/q_single/resolve", body: { answers: { "Which library?": "A" } } }]);
    });

    it("keeps a multi-select answer unsubmitted until the button", async () => {
      act(() => root.render(<InteractionCard ix={multi} />));
      await act(async () => option("A").click());
      expect(option("A").getAttribute("aria-pressed")).toBe("true");
      expect(calls).toEqual([]);
      await act(async () => sendButton().click());
      expect(calls).toEqual([{ path: "/interactions/q_multi/resolve", body: { answers: { "Which libraries?": "A" } } }]);
    });

    it("keeps multiple questions on their paginate-then-submit flow", async () => {
      vi.useFakeTimers();
      act(() => root.render(<InteractionCard ix={multiple} />));
      await act(async () => option("A").click());
      expect(calls).toEqual([]);
      act(() => vi.advanceTimersByTime(400));
      expect(host.textContent).toContain("Second question");
      await act(async () => option("C").click());
      expect(calls).toEqual([]);
      await act(async () => sendButton().click());
      expect(calls).toEqual([{
        path: "/interactions/q_multiple/resolve",
        body: { answers: { "First question": "A", "Second question": "C" } },
      }]);
    });
  });
});

// The hand-off card (`secret_handoff`) on the web: it says which fields an Agent stores, into which item, never a
// reference or a value. Only its own buttons approve it, and
// only their approval carries the card's feature (X-Persona-Features: secret_handoff), the hub's condition for letting it
// through; the quick paths (Overview's row, a notification's Allow) never take it, and an approval from anywhere else is
// refused before a request. A no goes from anywhere. The hub is faked (apiOp).
describe("secret handoff", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown>; headers?: Record<string, string> }) => {
        callsSecretHandoff.push({ path, body: init.json, headers: init.headers });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = secretHandoffStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
  };

  const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label) as HTMLButtonElement | undefined;

  const card = (extra: Partial<Interaction> = {}): Interaction => ({
    id: "ix_handoff", machine_id: "server", session_id: "s", session_title: "Persona", kind: "permission", tool_name: "secret_handoff",
    tool_title: "Store fields in 1Password",
    tool_input: {
      store_operation: "create",
      variables: [
        { name: "GITHUB_TOKEN", provider: "onepassword", provider_name: "1Password", title: "Dev › GitHub token" },
        { name: "NPM_TOKEN", provider: "onepassword", provider_name: "1Password", title: "Dev › npm" },
      ],
      agent: "Fix CI", machine_name: "MacBook", prompt: "Stored values never reach the assistant",
    },
    summary: "Fix CI on MacBook: create GitHub token in Dev (2 fields)",
    ...extra,
  });

  const session = () => {
    Object.assign(getState(), { sessions: { server: [{ machine_id: "server", session_id: "s" } as Session] }, interactions: [], answered: {} });
  };

  const render = (ix: Interaction) => act(() => root.render(<InteractionCard ix={ix} />));

  beforeEach(() => {
    callsSecretHandoff.length = 0;
    session();
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
  });

  describe("the hand-off card", () => {
    it("says what is stored where, never a reference", async () => {
      await render(card());
      const text = host.textContent ?? "";
      expect(text).toContain("GITHUB_TOKEN");
      expect(text).toContain("1Password › Dev › GitHub token");
      expect(text).toContain("create GitHub token in Dev");
      expect(host.querySelector("[data-handoff-prompt]")?.textContent).toBe("Stored values never reach the assistant");
      expect(text).not.toContain("op://");
      expect(host.querySelectorAll("[data-handoff-variable]")).toHaveLength(2);
    });

    it("approves only from its buttons, with the card's feature on that request", async () => {
      await render(card());
      await act(async () => button("允许")!.click());
      await flush();
      expect(callsSecretHandoff).toHaveLength(1);
      expect(callsSecretHandoff[0].body).toEqual({ allow: true });
      expect(callsSecretHandoff[0].headers).toEqual({ "X-Persona-Features": "secret_handoff" });
    });

    it("denies without the feature", async () => {
      await render(card());
      await act(async () => button("拒绝")!.click());
      await flush();
      expect(callsSecretHandoff).toHaveLength(1);
      expect(callsSecretHandoff[0].body).toEqual({ allow: false });
      expect(callsSecretHandoff[0].headers).toBeUndefined();
    });

    it("offers only Deny when it says nothing it hands over", async () => {
      await render(card({ tool_input: {} }));
      expect(button("允许")!.disabled).toBe(true);
      expect(button("拒绝")!.disabled).toBe(false);
    });

    it("is never approved from a quick path or another sender", async () => {
      const ix = card();
      expect(planClick({ type: NOTE_MESSAGE, ix: ix.id, action: "allow", until: Date.now() + 60_000 }, [ix], Date.now())).toBeUndefined();
      const r = await answerCard(card(), { allow: true });
      expect(r.ok).toBe(false);
      expect(callsSecretHandoff).toHaveLength(0);
      const no = await answerCard(card(), { allow: false });
      expect(no.ok).toBe(true);
      expect(callsSecretHandoff).toHaveLength(1);
      expect(callsSecretHandoff[0].headers).toBeUndefined();
    });
  });
});

// The mis-tap guard on the chat's waiting cards (#8161): a pointer tap that lands in the guard window of a card that
// appeared after the chat was already open answers nothing; once armed, Deny and Allow take one deliberate tap; the
// keyboard (Enter, digits) is never blocked; a changed option set (the next question in one card) re-arms, and an
// unrelated re-render of the same card does not. What the chat shows when it opens stays exempt, as the engine tests
// (lib/tap-guard.test.tsx) pin directly.
describe("tap guard", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = tapGuardStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const permission = { id: "p_1", machine_id: "m", session_id: "s", kind: "permission", tool_name: "Bash", tool_input: { command: "npm test" }, summary: "Run the tests" } as Interaction;

  const opener = { ...permission, id: "p_open" };

  const twoQuestions = {
    id: "q_2", machine_id: "m", session_id: "s", kind: "question", tool_name: "AskUserQuestion",
    questions: [
      { question: "first", options: [{ label: "A" }, { label: "B" }] },
      { question: "second", options: [{ label: "C" }, { label: "D" }] },
    ],
  } as Interaction;

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
  };

  /** A real pointer or touch click: a press carries detail 1, unlike a keyboard or programmatic click. */
  const tap = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 })));

  const cardRoot = () => host.querySelector<HTMLElement>("[data-card-keys]")!;

  const press = (k: string) => act(() => cardRoot().dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })));

  const findButton = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label)!;

  /** The chat has been open longer than the guard's open-grace: anything appearing from now on is a new card. */
  async function settleChat() {
    await act(async () => root.render(<InteractionCard ix={opener} />));
    act(() => vi.advanceTimersByTime(1100));
  }

  beforeEach(() => {
    vi.useFakeTimers();
    calls.length = 0;
    resetChatTapGuardForTest();
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s" } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
  });

  describe("a card appearing after the chat opened", () => {
    it("swallows an early pointer tap on Allow and Deny, then takes one deliberate tap once armed", async () => {
      await settleChat();
      await act(async () => root.render(<InteractionCard ix={permission} />));
      const allow = findButton("允许");
      const deny = findButton("拒绝");
      expect(allow.hasAttribute(TAP_GUARD_ATTR)).toBe(true);
      await tap(allow);
      await tap(deny);
      expect(calls).toEqual([]);
      act(() => vi.advanceTimersByTime(450));
      expect(allow.hasAttribute(TAP_GUARD_ATTR)).toBe(false);
      await tap(deny);
      await flush();
      expect(calls).toHaveLength(1);
      expect(calls[0].body).toMatchObject({ allow: false });
    });

    it("still answers from the keyboard (Enter) while the pointer guard is running", async () => {
      await settleChat();
      await act(async () => root.render(<InteractionCard ix={permission} />));
      act(() => cardRoot().focus());
      await press("Enter");
      await flush();
      expect(calls).toEqual([{ path: "/interactions/p_1/resolve", body: { allow: true } }]);
    });

    it("re-arms when the visible option set changes, not when the same card merely re-renders", async () => {
      await settleChat();
      await act(async () => root.render(<InteractionCard ix={permission} />));
      act(() => vi.advanceTimersByTime(300));
      // an unrelated re-render (output streaming above) keeps the window that was running
      await act(async () => root.render(<InteractionCard ix={permission} />));
      act(() => vi.advanceTimersByTime(200)); // 500 ms after the card appeared: the original window is over
      await tap(findButton("允许"));
      await flush();
      expect(calls).toHaveLength(1);

      calls.length = 0;
      await act(async () => root.render(<InteractionCard ix={twoQuestions} />));
      const option = () => [...host.querySelectorAll("button[aria-pressed]")].find((b) => b.textContent?.includes("A"))!;
      expect(option().hasAttribute(TAP_GUARD_ATTR)).toBe(true);
      await tap(option()); // 300 ms into the new card's window would already be swallowed; here it is fresh
      expect(calls).toEqual([]);
      // keyboard answers never wait: a digit picks, Enter advances to the second question
      act(() => cardRoot().focus());
      await press("1");
      await press("Enter");
      await flush();
      const second = () => [...host.querySelectorAll("button[aria-pressed]")].find((b) => b.textContent?.includes("C"))!;
      expect(second).toBeTruthy();
      // the next question is a new option set: its answers restart the guard
      expect(second().hasAttribute(TAP_GUARD_ATTR)).toBe(true);
      await tap(second());
      expect(calls).toEqual([]);
      act(() => vi.advanceTimersByTime(450));
      await tap(second()); // armed: the pointer pick now lands
      await press("Enter"); // Enter submits the two answers, and is never guarded
      await flush();
      expect(calls).toEqual([{ path: "/interactions/q_2/resolve", body: { answers: { first: "A", second: "C" } } }]);
    });
  });
});

describe("terminal input", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({ apiOp: vi.fn(async () => ({})) }))());
  });

  beforeAll(() => {
    mediaStub.use = terminalInputStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const ix: Interaction = {
    id: "scr_fixture", machine_id: "machine", session_id: "owner-session", kind: "screen",
    screen: "Continue?", interactive_terminal_id: "temporary-terminal", secret: true,
  };

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    reset();
    vi.mocked(apiOp).mockClear();
    Object.assign(getState(), {
      interactions: [ix],
      sessions: { machine: [{ machine_id: "machine", session_id: "owner-session", state: "needs_you", status: "blocked" } as Session] },
    });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    act(() => root.render(<InteractionCard ix={ix} />));
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
  });

  const button = (label: string) => [...host.querySelectorAll("button")].find((b) => b.textContent?.trim() === label);

  it("sends visible input without offering to close its Agent", async () => {
    expect(button(t("chat-interactions.close_agent"))).toBeUndefined();
    const input = host.querySelector("form input") as HTMLInputElement;
    expect(input.type).toBe("text");
    act(() => {
      Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "Example input");
      input.dispatchEvent(new Event("input", { bubbles: true }));
    });
    expect(input.value).toBe("Example input");
    await act(async () => button(t("chat-interactions.send"))!.click());
    expect(apiOp).toHaveBeenCalledWith("/interactions/scr_fixture/resolve", expect.objectContaining({
      method: "POST", json: { text: "Example input", keys: ["enter"] },
    }));
    expect(getState().interactions).toEqual([]);
  });

  it("ends nothing at the first press, nor at the second tap of a double one, and Cancel takes it back", async () => {
    const tap = (label: string) => act(async () => { button(label)!.dispatchEvent(new MouseEvent("click", { bubbles: true, cancelable: true, detail: 1 })); });
    const later = performance.now() + 1000; // the card has stood there for a while
    const now = vi.spyOn(performance, "now").mockReturnValue(later);
    try {
      expect(host.textContent).toContain(t("chat-interactions.terminal_title"));
      await tap(t("chat-interactions.terminal_terminate"));
      expect(button(t("chat-interactions.terminal_terminate"))).toBeUndefined();
      now.mockReturnValue(later + 200);
      await tap(t("chat-interactions.terminal_terminate_confirm"));
      expect(apiOp).not.toHaveBeenCalled();
      await act(async () => button(t("common.cancel"))!.click());
      expect(button(t("chat-interactions.terminal_terminate"))).toBeDefined();
      expect(apiOp).not.toHaveBeenCalled();
      expect(getState().interactions).toEqual([ix]);
    } finally {
      now.mockRestore();
    }
  });

  it("terminates the terminal through its card once that is confirmed, and keeps the Agent session", async () => {
    await act(async () => button(t("chat-interactions.terminal_terminate"))!.click());
    await act(async () => button(t("chat-interactions.terminal_terminate_confirm"))!.click());
    expect(apiOp).toHaveBeenCalledExactlyOnceWith("/interactions/scr_fixture/resolve", expect.objectContaining({
      method: "POST", json: { action: "terminate_terminal" },
    }));
    expect(getState().interactions).toEqual([]);
    expect(getState().sessions.machine?.[0]?.session_id).toBe("owner-session");
  });
});

// A question on a terminal's screen (a CLI in a pane) is drawn as an agent's own question is: option rows, the write-in
// row, the button that sends. Nothing beside the answers puts the question away or closes the Agent; a
// screen the hub could not read into options keeps both (Interactions.close.test.tsx).
describe("terminal question", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/ops", await (() => ({
      apiOp: vi.fn(async (path: string, init: { json: Record<string, unknown> }) => {
        calls.push({ path, body: init.json });
        return {};
      }),
    }))());
  });

  beforeAll(() => {
    mediaStub.use = terminalQuestionStubs.matchMedia as typeof mediaStub.use;
    return () => { mediaStub.use = mediaStub.none; };
  });

  const question = {
    id: "screen_q", machine_id: "m", session_id: "s", kind: "screen", screen: "",
    dialog: {
      question: "Question 4/4: Which banner?",
      rev: "r1",
      options: [{ key: "1", label: "Red", detail: "Warm" }, { key: "2", label: "Blue" }, { key: "3", label: "Type something.", kind: "type_something" }],
    },
  } as Interaction;

  const multi = {
    id: "screen_m", machine_id: "m", session_id: "s", kind: "screen", screen: "",
    dialog: {
      question: "Which platforms?",
      rev: "r2",
      multi: true,
      options: [{ key: "1", label: "Phone" }, { key: "2", label: "Watch", checked: true }, { key: "3", label: "Type something", kind: "type_something" }],
    },
  } as Interaction;

  let host: HTMLDivElement;

  let root: Root;

  const flush = async () => {
    for (let i = 0; i < 5; i++) await act(async () => { await Promise.resolve(); });
  };

  const buttons = () => [...host.querySelectorAll<HTMLButtonElement>("button")];

  const labelled = (label: string) => buttons().find((b) => b.textContent?.trim() === label || b.getAttribute("aria-label") === label);

  const option = (label: string) => buttons().find((b) => b.hasAttribute("aria-pressed") && b.textContent?.includes(label))!;

  const type = (el: HTMLInputElement, text: string) => act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(el, text);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });

  beforeEach(() => {
    calls.length = 0;
    // blocked on its question: the state in which an unread screen's card offers to close the Agent
    Object.assign(getState(), { sessions: { m: [{ machine_id: "m", session_id: "s", agent: "agy", status: "blocked", state: "needs_you" } as Session] }, interactions: [], answered: {} });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    reset();
  });

  describe("a terminal question's card", () => {
    it("offers the answers and the button that sends one, and nothing else: no hand back, no close", () => {
      act(() => root.render(<InteractionCard ix={question} />));
      expect(labelled(t("chat-interactions.hand_back"))).toBeUndefined();
      expect(labelled(t("chat-interactions.close_agent"))).toBeUndefined();
      expect([...host.querySelectorAll("[data-card-actions] button")].map((b) => b.textContent)).toEqual([t("chat-interactions.send_answer")]);
      expect(host.textContent).not.toContain(t("chat-interactions.screen_hint"));
      expect(option("Red").textContent).toContain("Warm");
    });

    it("chooses by a click and sends by its key once the button is pressed", async () => {
      act(() => root.render(<InteractionCard ix={question} />));
      act(() => option("Blue").click());
      await flush();
      expect(option("Blue").getAttribute("aria-pressed")).toBe("true");
      expect(calls).toEqual([]);
      act(() => labelled(t("chat-interactions.send_answer"))!.click());
      await flush();
      expect(calls).toEqual([{ path: "/interactions/screen_q/resolve", body: { option: "2" } }]);
    });

    it("writes in through the write-in row, in place of a choice", async () => {
      act(() => root.render(<InteractionCard ix={{ ...question, id: "screen_w" }} />));
      const field = host.querySelector<HTMLInputElement>(`input[aria-label="Type something."]`)!;
      expect(labelled(t("chat-interactions.send_answer"))!.disabled).toBe(true);
      act(() => option("Red").click());
      await type(field, "Green");
      expect(option("Red").getAttribute("aria-pressed")).toBe("false");
      act(() => labelled(t("chat-interactions.send_answer"))!.click());
      await flush();
      expect(calls).toEqual([{ path: "/interactions/screen_w/resolve", body: { option: "3", text: "Green" } }]);
    });

    it("discards the previous prompt's draft when a new revision arrives", async () => {
      const fields = () => host.querySelector<HTMLInputElement>('input[aria-label="Type something."]')!;
      act(() => root.render(<InteractionCard ix={question} />));
      type(fields(), "Green");
      const next: Interaction = { ...question, id: "screen_next", dialog: { ...question.dialog!, rev: "r2" } };
      act(() => root.render(<InteractionCard ix={next} />));
      expect(fields().value).toBe("");
      expect(labelled(t("chat-interactions.send_answer"))!.disabled).toBe(true);
      type(fields(), "Orange");
      act(() => labelled(t("chat-interactions.send_answer"))!.click());
      await flush();
      expect(calls).toEqual([{ path: "/interactions/screen_next/resolve", body: { option: "3", text: "Orange" } }]);
    });

    it("sends a multi-select question's ticks and text by the same button, with nothing that puts it away", async () => {
      act(() => root.render(<InteractionCard ix={multi} />));
      expect(labelled(t("chat-interactions.hand_back"))).toBeUndefined();
      expect(option("Watch").getAttribute("aria-pressed")).toBe("true");
      act(() => option("Phone").click());
      await type(host.querySelector<HTMLInputElement>(`input[aria-label="${t("chat-interactions.other_answer")}"]`)!, "Car");
      const arrow = host.querySelector<HTMLButtonElement>(`[data-card-actions] button[aria-label="${t("chat-interactions.send_answer")}"]`)!;
      act(() => arrow.click());
      await flush();
      expect(calls).toEqual([{ path: "/interactions/screen_m/resolve", body: { options: ["1", "2"], text: "Car" } }]);
    });
  });
});

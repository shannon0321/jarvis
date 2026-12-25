// @vitest-environment jsdom
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import type { Item } from "../../lib/types";
import { segments } from "../../lib/turn-segments";
import type { Segment, UserMessage } from "../../lib/timeline-types";
import type { Todo } from "../../lib/work-groups";
import { emptyTaskIndex } from "../../lib/tasks";
import { ChatContext, type ChatContextValue } from "./chat-context";
import { forgetExpanded } from "./expanded";
import { useEscapeClose } from "../../ui/overlay";
import { latestPlan, usePlanClosed, usePlanOutOfView } from "./latest-plan";
import { PlanCard, PlanPill } from "./PlanCard";
import { SegmentView } from "./SegmentView";
import { isolateBlock, patched } from "../../test-support/shared-suite";

const viewStubs = vi.hoisted(() => ({}) as Record<string, unknown>);
const observers = vi.hoisted(() => ({
  io: undefined as undefined | { cb: IntersectionObserverCallback; root: Element | Document | null | undefined; targets: Set<Element> },
  ro: undefined as undefined | ResizeObserverCallback,
}));
vi.hoisted(() => {
  // jsdom has no CSS namespace
  viewStubs.CSS = { escape: (s: string) => s.replace(/["\\]/g, "\\$&") };
  viewStubs.ResizeObserver = class {
    constructor(cb: ResizeObserverCallback) {
      observers.ro = cb;
    }
    observe() {}
    unobserve() {}
    disconnect() {}
  };
  viewStubs.IntersectionObserver = class {
    private me: { cb: IntersectionObserverCallback; root: Element | Document | null | undefined; targets: Set<Element> };
    constructor(cb: IntersectionObserverCallback, opts?: IntersectionObserverInit) {
      this.me = { cb, root: opts?.root, targets: new Set() };
      observers.io = this.me;
    }
    observe(t: Element) {
      this.me.targets.add(t);
    }
    unobserve(t: Element) {
      this.me.targets.delete(t);
    }
    disconnect() {
      this.me.targets.clear();
    }
    takeRecords() {
      return [];
    }
  };
});

// The plan as cindy draws it (#5156): the card opens and closes in place (open first, a bar when closed), the pill above
// the composer says which step of how many, its flyout opens on hover and stays on a click (a second click, a press
// outside or Esc closes it), and Close Plan hides the pill until the plan changes.
describe("interact", () => {
  isolateBlock();

  const todos: Todo[] = [
    { content: "读代码", status: "completed" },
    { content: "改实现", status: "completed" },
    { content: "补测试", status: "in_progress" },
    { content: "跑一遍集成测试", status: "pending" },
    { content: "更新文档", status: "pending" },
  ];

  const allDone = todos.map((todo) => ({ ...todo, status: "completed" as const }));

  let host: HTMLDivElement;

  let root: Root;

  const render = (ui: React.ReactNode) => act(() => root.render(ui));

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
    vi.restoreAllMocks();
  });

  const head = () => host.querySelector<HTMLButtonElement>("[data-plan-card] button")!;

  const chevron = () => [...head().querySelectorAll("svg")].at(-1)!;

  const pill = () => host.querySelector<HTMLButtonElement>("[data-plan-pill]");

  const flyout = () => document.querySelector<HTMLElement>("[data-plan-flyout]");

  const closeButton = () => document.querySelector<HTMLButtonElement>("[data-plan-close]");

  const click = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("click", { bubbles: true })));

  // React's onMouseEnter / onMouseLeave come from mouseover / mouseout
  const enter = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("mouseover", { bubbles: true, relatedTarget: document.body })));

  const leave = (el: Element) => act(() => el.dispatchEvent(new MouseEvent("mouseout", { bubbles: true, relatedTarget: document.body })));

  const press = (el: Element) => act(() => el.dispatchEvent(new Event("pointerdown", { bubbles: true })));

  const key = (k: string, at: Element = document.body) => act(() => at.dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })));

  // Complete the animation frame and the fallback for a missing transitionend in jsdom.
  const settle = async () => {
    act(() => vi.advanceTimersToNextFrame());
    await act(async () => vi.advanceTimersByTimeAsync(450));
  };

  /** The Collapse around `sel`: open is a 1fr row; closed, 0fr and inert. */
  const fold = (sel: string) => host.querySelector(sel)?.closest<HTMLElement>(".grid");

  describe("the plan card", () => {
    it("starts open: the head, then every step with its mark", async () => {
      await render(<PlanCard id="p" todos={todos} />);
      expect(head().getAttribute("aria-expanded")).toBe("true");
      expect(host.innerHTML).not.toContain("更新了待办");
      expect(host.innerHTML).not.toContain("侧栏");
      expect(host.querySelector("[data-plan-card]")?.getAttribute("data-plan-id")).toBe("p");
      // a checklist card as Codex draws it: its mark, "Plan" and how far along, the chevron at the end pointing up while open
      expect(head().textContent).toContain("计划");
      expect(chevron().classList.contains("[--turn:180deg]")).toBe(true);
      expect(host.querySelector("[data-plan-count]")!.textContent).toBe("2/5");
      // the step in progress: said where the folded card has room for it, hidden while the list shows it
      expect(host.querySelector("[data-plan-head]")!.textContent).toBe("补测试");
      expect(host.querySelector("[data-plan-head]")!.className).toContain("invisible");
      const rows = [...host.querySelectorAll("[data-plan-list] [data-todo]")];
      expect(rows.map((r) => [r.getAttribute("data-todo"), r.textContent])).toEqual(todos.map((todo) => [todo.status, todo.content]));
      // done ones quiet and struck through, the one in progress medium, pending ones in the second ink
      expect(rows[0].querySelector("span")!.className).toContain("text-tool-ink");
      expect(rows[0].lastElementChild!.className).toContain("line-through");
      expect(rows[2].lastElementChild!.className).toContain("font-medium");
      expect(rows[3].lastElementChild!.className).toContain("text-ink-2");
      expect(host.querySelector("[data-plan-progress]")).toBeNull();
    });

    it("updates a streamed task row in place and stops its spinner when the turn ends", async () => {
      const steps: Todo[] = [
        { id: "read", content: "Read example", status: "completed" },
        { id: "edit", content: "Edit example", status: "pending" },
      ];
      await render(<PlanCard id="p" todos={steps} live />);
      const row = host.querySelector('[data-todo="pending"]')!;
      expect(row.querySelector("circle")?.getAttribute("stroke-dasharray")).toBeTruthy();
      expect(host.querySelector('[data-todo="completed"] path')).not.toBeNull();
      const updated: Todo[] = [steps[0], { ...steps[1], content: "Update example", status: "in_progress" }];
      await render(<PlanCard id="p" todos={updated} live />);
      expect(host.querySelector('[data-todo="in_progress"]')).toBe(row);
      expect(row.textContent).toBe("Update example");
      const arc = row.querySelector<SVGSVGElement>("[data-plan-arc]")!;
      expect(arc.dataset.planArc).toBe("turning");
      expect(arc.classList).toContain("state-turns");
      // unlike the spinners it stands still with reduced motion, whatever busy-motion says
      expect(arc.classList).toContain("motion-reduce:animate-none!");
      await render(<PlanCard id="p" todos={updated} />);
      const still = host.querySelector<SVGSVGElement>("[data-plan-arc]")!;
      expect(still.dataset.planArc).toBe("still");
      expect(still.classList).not.toContain("state-turns");
    });

    it("closes in place (Collapse) to its head and a bar of how many are done, and opens again", async () => {
      vi.useFakeTimers();
      await render(<PlanCard id="p" todos={todos} />);
      expect(fold("[data-plan-list]")!.style.gridTemplateRows).toBe("1fr");
      await click(head());
      expect(head().getAttribute("aria-expanded")).toBe("false");
      expect(chevron().classList.contains("[--turn:180deg]")).toBe(false);
      expect(host.querySelector("[data-plan-head]")!.className).not.toContain("invisible");
      // the list folds away with the height, then goes
      expect(fold("[data-plan-list]")!.style.gridTemplateRows).toBe("0fr");
      await settle();
      expect(host.querySelector("[data-plan-list]")).toBeNull();
      const bar = host.querySelector<HTMLElement>("[data-plan-progress] > div")!;
      expect(bar.parentElement!.className).toContain("h-0.5");
      expect(bar.style.width).toBe("40%");
      expect(fold("[data-plan-progress]")!.style.gridTemplateRows).toBe("1fr");
      await click(head());
      expect(head().getAttribute("aria-expanded")).toBe("true");
      await settle();
      expect(host.querySelector("[data-plan-progress]")).toBeNull();
      expect(fold("[data-plan-list]")!.style.gridTemplateRows).toBe("1fr");
    });

    it("names the last step when none is in progress", async () => {
      await render(<PlanCard id="p" todos={allDone} />);
      expect(host.querySelector("[data-plan-count]")!.textContent).toBe("5/5");
      expect(host.querySelector("[data-plan-head]")!.textContent).toBe("更新文档");
    });
  });

  describe("the plan pill", () => {
    it("shows the current step in the ring and all steps while hovering", async () => {
      await render(<PlanPill todos={todos} onClose={() => {}} />);
      expect(pill()!.textContent).toBe("第 3 / 5 步");
      const ring = pill()!.querySelector("[data-plan-ring] .state-share")!;
      // step 3 of 5, not 2 done of 5: three fifths of the ring's 100 are filled
      expect(Number(ring.getAttribute("stroke-dashoffset"))).toBeCloseTo(40);
      expect(flyout()).toBeNull();
      expect(pill()!.getAttribute("aria-expanded")).toBe("false");
      await enter(pill()!);
      expect(flyout()!.dataset.planFlyout).toBe("hover");
      expect(pill()!.getAttribute("aria-expanded")).toBe("true");
      expect(pill()!.getAttribute("aria-controls")).toBe(flyout()!.id);
      // drawn on the body: what holds the pill scrolls and would clip it
      expect(host.contains(flyout())).toBe(false);
      const rows = [...flyout()!.querySelectorAll("[data-todo]")];
      expect(rows.map((r) => r.textContent)).toEqual(todos.map((todo) => todo.content));
      expect(rows[2].lastElementChild!.className).toContain("font-semibold");
      await leave(pill()!);
      expect(flyout()).toBeNull();
    });

    it("has a dot on its ring only while the turn runs, and its share either way", async () => {
      // the ring's track and what is filled of it; a third circle is the dot, somebody at work
      const ring = () => [pill()!.querySelectorAll("[data-plan-ring] circle").length, pill()!.querySelector("[data-plan-ring] .state-share")!.getAttribute("stroke-dashoffset")];
      await render(<PlanPill todos={todos} />);
      expect(ring()).toEqual([2, "40"]);
      await render(<PlanPill todos={todos} live />);
      expect(ring()).toEqual([3, "40"]);
    });

    it("stays open once clicked, until a second click", async () => {
      await render(<PlanPill todos={todos} />);
      await enter(pill()!);
      await click(pill()!);
      expect(flyout()!.dataset.planFlyout).toBe("pinned");
      await leave(pill()!);
      expect(flyout()!.dataset.planFlyout).toBe("pinned");
      await click(pill()!);
      expect(flyout()).toBeNull();
    });

    it("pinned, closes on a press outside but not on one inside the flyout", async () => {
      await render(<PlanPill todos={todos} />);
      await click(pill()!);
      await press(flyout()!.querySelector("[data-todo]")!);
      expect(flyout()).not.toBeNull();
      await press(document.body);
      expect(flyout()).toBeNull();
    });

    it("Esc closes an overlay opened over the pinned flyout first", async () => {
      function Over({ open, onClose }: { open: boolean; onClose: () => void }) {
        useEscapeClose(open, onClose);
        return open ? <div data-over /> : null;
      }
      const closeOver = vi.fn();
      await render(<PlanPill todos={todos} />);
      await enter(pill()!);
      expect(document.querySelector("[role=dialog]")).toBeNull();
      await click(pill()!);
      const dialog = document.querySelector("[role=dialog]");
      expect(dialog).toBe(flyout());
      expect(dialog!.getAttribute("aria-labelledby")).toBe(pill()!.id);
      await render(<><PlanPill todos={todos} /><Over open onClose={closeOver} /></>);
      await key("Escape");
      expect(closeOver).toHaveBeenCalledTimes(1);
      expect(flyout()!.dataset.planFlyout).toBe("pinned");
      await render(<><PlanPill todos={todos} /><Over open={false} onClose={closeOver} /></>);
      await key("Escape");
      expect(flyout()).toBeNull();
      expect(document.querySelector("[role=dialog]")).toBeNull();
    });

    it("Tab goes from the pill to Close Plan while the flyout shows", async () => {
      await render(<PlanPill todos={todos} onClose={() => {}} />);
      await click(pill()!);
      pill()!.focus();
      await key("Tab", pill()!);
      expect(document.activeElement).toBe(closeButton());
      await key("Tab", closeButton()!);
      expect(document.activeElement).toBe(pill());
    });

    it("Close Plan is the flyout's ✕, labelled", async () => {
      const onClose = vi.fn();
      await render(<PlanPill todos={todos} onClose={onClose} />);
      await enter(pill()!);
      expect(closeButton()!.getAttribute("aria-label")).toBe("关闭计划");
      expect(closeButton()!.title).toBe("关闭计划");
      await click(closeButton()!);
      expect(onClose).toHaveBeenCalledTimes(1);
    });
  });

  describe("Close Plan", () => {
    /** What ChatView does with it: the pill shows unless this plan was closed. */
    function Dock({ chat, plan }: { chat: string; plan: { id: string; todos: Todo[] } }) {
      const [closed, close] = usePlanClosed(chat, plan);
      return closed ? null : <PlanPill key={plan.id} todos={plan.todos} onClose={close} />;
    }

    it("hides the pill for this plan; a change to it or a new plan brings it back", async () => {
      const plan = { id: "tw#0", todos };
      await render(<Dock chat="m/a" plan={plan} />);
      await enter(pill()!);
      await click(closeButton()!);
      expect(pill()).toBeNull();
      expect(flyout()).toBeNull();
      // the same plan drawn again (a push that changed something else) stays closed
      await render(<Dock chat="m/a" plan={{ id: "tw#0", todos: todos.map((todo) => ({ ...todo })) }} />);
      expect(pill()).toBeNull();
      // the agent moved on a step: back
      const next = todos.map((todo, i) => (i === 2 ? { ...todo, status: "completed" as const } : i === 3 ? { ...todo, status: "in_progress" as const } : todo));
      await render(<Dock chat="m/a" plan={{ id: "tw#0", todos: next }} />);
      expect(pill()!.textContent).toBe("第 4 / 5 步");
      // closed again, then a new plan: back
      await enter(pill()!);
      await click(closeButton()!);
      expect(pill()).toBeNull();
      await render(<Dock chat="m/a" plan={{ id: "tw2#0", todos: next }} />);
      expect(pill()).not.toBeNull();
    });

    it("is kept per chat", async () => {
      await render(<Dock chat="m/b" plan={{ id: "tw#0", todos }} />);
      await enter(pill()!);
      await click(closeButton()!);
      expect(pill()).toBeNull();
      await render(<Dock chat="m/c" plan={{ id: "tw#0", todos }} />);
      expect(pill()).not.toBeNull();
      await render(<Dock chat="m/b" plan={{ id: "tw#0", todos }} />);
      expect(pill()).toBeNull();
    });
  });

  const planNotice = (id: string, seq: number, list: Todo[]): Item => ({
    id, seq, role: "assistant", kind: "notice",
    facets: { plan: { mode: "replace", entries: list.map(({ id, content, status }) => ({ id, title: content, status })) } },
  });

  describe("an exchange's execution plan", () => {
    it("shows an inline checklist at its first event and updates it without opening the work group", async () => {
      forgetExpanded();
      const first = planNotice("start", 1, todos.slice(0, 2));
      const command: Item = { id: "command", seq: 2, role: "assistant", kind: "tool_use", tool_name: "Bash", tool_input: { command: "echo 1" } };
      const next = planNotice("update", 3, todos);
      const ctx: ChatContextValue = { tasks: emptyTaskIndex(), subagents: [], scope: "plan:", lineStyle: "agents" };
      const draw = (items: Item[]) => render(
        <ChatContext.Provider value={ctx}><SegmentView seg={segments(items)[0]} live mid="m" sid="s" expandFold={async () => {}} /></ChatContext.Provider>,
      );
      await draw([first, command]);
      await act(async () => { await vi.dynamicImportSettled(); });
      const card = host.querySelector("[data-plan-card]");
      expect(card?.getAttribute("data-plan-id")).toBe("start");
      expect(card?.querySelectorAll("[data-todo]")).toHaveLength(2);
      expect(host.querySelector("[data-work-group] > button")?.getAttribute("aria-expanded")).toBe("false");
      await draw([first, command, next]);
      expect(host.querySelectorAll("[data-plan-card]")).toHaveLength(1);
      expect(host.querySelector("[data-plan-card]")).toBe(card);
      expect(card?.querySelectorAll("[data-todo]")).toHaveLength(5);
    });
  });

  describe("latestPlan", () => {
    const user = (id: string, extra: Partial<UserMessage> = {}): UserMessage => ({ id, text: "做", images: [], contexts: [], ...extra });
    const planSeg = (id: string, u?: UserMessage): Segment => ({
      id,
      user: u,
      steps: segments([planNotice(`${id}-tw#0`, 1, todos)])[0].steps,
      tools: 1,
      thoughts: 0,
      replies: 0,
      folds: [],
    });
    const plain = (id: string, u?: UserMessage, supervision?: Segment["supervision"]): Segment => ({ id, user: u, steps: [], tools: 0, thoughts: 0, replies: 0, folds: [], supervision });

    it("uses a single-step snapshot and hides the dock plan when the channel clears it", () => {
      const plan = planNotice("plan", 1, todos.slice(0, 1));
      expect(latestPlan(segments([plan]))).toMatchObject({ id: "plan", todos: [{ content: "读代码", status: "completed" }] });
      expect(latestPlan(segments([plan, planNotice("clear", 2, [])]))).toBeUndefined();
    });

    it("is an earlier turn's once a message of the user's came after it (cindy's ownership boundary)", () => {
      expect(latestPlan([planSeg("a", user("u1"))])?.superseded).toBe(false);
      expect(latestPlan([planSeg("a", user("u1")), plain("b", user("u2"))])).toMatchObject({ id: "a-tw#0", superseded: true });
      // what Persona typed in, another session's message, a supervision round or a queued message start no turn of the user's
      expect(latestPlan([planSeg("a", user("u1")), plain("b", user("u2", { injected: { kind: "task_notice", line: "任务完成" } }))])?.superseded).toBe(false);
      expect(latestPlan([planSeg("a", user("u1")), plain("b", user("u2", { from: "reviewer" }))])?.superseded).toBe(false);
      expect(latestPlan([planSeg("a", user("u1")), plain("b", user("u2"), "show-input")])?.superseded).toBe(false);
      expect(latestPlan([planSeg("a", user("u1")), plain("b", user("u2", { queued: true }))])?.superseded).toBe(false);
      // a newer plan in the later turn is that turn's own
      expect(latestPlan([planSeg("a", user("u1")), planSeg("b", user("u2"))])).toMatchObject({ id: "b-tw#0", superseded: false });
    });
  });
});

// The plan pill's "is the plan card out of view" (usePlanOutOfView): an IntersectionObserver rooted at the chat's scroller
// says so, so scrolling the chat queries no DOM and reads no layout; the body's ResizeObserver, a new body, or a scroll that
// finds the watched card no longer in the DOM, looks for it again. Without IntersectionObserver it measures on every scroll.
describe("view", () => {
  isolateBlock();

  beforeAll(() => patched(globalThis, "CSS", () => {
    (globalThis as unknown as Record<string, unknown>).CSS ??= viewStubs.CSS;
  }));

  beforeAll(() => patched(globalThis, "ResizeObserver", () => {
    (globalThis as unknown as Record<string, unknown>).ResizeObserver = viewStubs.ResizeObserver;
  }));

  beforeAll(() => patched(globalThis, "IntersectionObserver", () => {
    (globalThis as unknown as Record<string, unknown>).IntersectionObserver = viewStubs.IntersectionObserver;
  }));

  const rows = Array.from({ length: 200 }, (_, i) => <div key={i} data-row>row {i}</div>);

  const seen: boolean[] = [];

  /** A chat body of 200 rows with the plan cards `cards` under them (a new `gen` draws them again; a new `box` draws the
   *  body again, a new `frame` the scroller), and the hook watching card `id`. */
  function Chat({ id, cards, gen = 0, box = 0, frame = 0, bare = false }: { id?: string; cards: string[]; gen?: number; box?: number; frame?: number; bare?: boolean }) {
    const scroller = useRef<HTMLDivElement>(null);
    seen.push(usePlanOutOfView(scroller, id));
    return (
      <div key={frame} ref={scroller} data-scroller>
        {!bare && <div key={box}>
          {rows}
          {cards.map((id) => <div key={id + ":" + gen} data-plan-id={id} />)}
        </div>}
      </div>
    );
  }

  let host: HTMLDivElement;

  let root: Root;

  const render = (props: { id?: string; cards: string[]; gen?: number; box?: number; frame?: number; bare?: boolean }) => act(() => root.render(<Chat {...props} />));

  const scroller = () => host.querySelector<HTMLElement>("[data-scroller]")!;

  const card = (id: string) => host.querySelector(`[data-plan-id="${id}"]`)!;

  const out = () => seen[seen.length - 1];

  const intersect = (target: Element, isIntersecting: boolean) =>
    act(() => observers.io!.cb([{ target, isIntersecting } as unknown as IntersectionObserverEntry], {} as IntersectionObserver));

  const resize = () => act(() => observers.ro!([], {} as ResizeObserver));

  beforeEach(() => {
    (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
    host = document.createElement("div");
    document.body.appendChild(host);
    root = createRoot(host);
    seen.length = 0;
    observers.io = undefined;
    observers.ro = undefined;
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.restoreAllMocks();
  });

  describe("usePlanOutOfView", () => {
    it("queries nothing and reads no layout while the chat scrolls or grows", async () => {
      await render({ id: "p1", cards: ["p1"] });
      const sc = scroller();
      expect(observers.io?.root).toBe(sc);
      expect([...observers.io!.targets]).toEqual([card("p1")]);
      const query = vi.spyOn(Element.prototype, "querySelector");
      const rect = vi.spyOn(Element.prototype, "getBoundingClientRect");
      const calls = () => ({ querySelector: query.mock.calls.length, getBoundingClientRect: rect.mock.calls.length });
      for (let i = 0; i < 10; i++) await act(() => sc.dispatchEvent(new Event("scroll")));
      expect(calls()).toEqual({ querySelector: 0, getBoundingClientRect: 0 });
      // streaming: the body grows while the card stays where it is
      for (let i = 0; i < 10; i++) await resize();
      expect(calls()).toEqual({ querySelector: 0, getBoundingClientRect: 0 });
    });

    it("is out exactly while the card does not intersect the view", async () => {
      await render({ id: "p1", cards: ["p1"] });
      expect(out()).toBe(false);
      await intersect(card("p1"), false);
      expect(out()).toBe(true);
      await intersect(card("p1"), true);
      expect(out()).toBe(false);
    });

    it("is out once the card is gone, and finds it again when it is back", async () => {
      await render({ id: "p1", cards: ["p1"] });
      await render({ id: "p1", cards: [] }); // the hub folded it away with the work around it
      await resize();
      expect(out()).toBe(true);
      expect(observers.io!.targets.size).toBe(0);

      await render({ id: "p1", cards: ["p1"] });
      await resize();
      expect([...observers.io!.targets]).toEqual([card("p1")]);
      await intersect(card("p1"), true);
      expect(out()).toBe(false);
    });

    it("is out at once when the card is not drawn, and a scroll looks for nothing then", async () => {
      await render({ id: "p1", cards: [] });
      expect(out()).toBe(true);
      const sc = scroller();
      const query = vi.spyOn(Element.prototype, "querySelector");
      for (let i = 0; i < 10; i++) await act(() => sc.dispatchEvent(new Event("scroll")));
      expect(query).not.toHaveBeenCalled();
    });

    it("follows a card redrawn at the same size, which the body's ResizeObserver does not see", async () => {
      await render({ id: "p1", cards: ["p1"] });
      const old = card("p1");
      await render({ id: "p1", cards: ["p1"], gen: 1 }); // React draws the card again, in a new element
      expect(card("p1")).not.toBe(old);
      // the observer's last report of the old element: gone, so not intersecting
      await intersect(old, false);
      expect(out()).toBe(false);
      expect([...observers.io!.targets]).toEqual([card("p1")]);
      await intersect(card("p1"), false);
      expect(out()).toBe(true);
    });

    it("follows a card redrawn at the same size while out of view on the next scroll", async () => {
      await render({ id: "p1", cards: ["p1"] });
      await intersect(card("p1"), false);
      expect(out()).toBe(true);
      const old = card("p1");
      // redrawn in a new element of the same size while out of view: the body's ResizeObserver does not fire, and the
      // browser reports nothing for the old element, which was not intersecting before it left and is not after
      await render({ id: "p1", cards: ["p1"], gen: 1 });
      const fresh = card("p1");
      expect(fresh).not.toBe(old);
      expect(out()).toBe(true);
      const sc = scroller();
      const query = vi.spyOn(Element.prototype, "querySelector");
      const rect = vi.spyOn(Element.prototype, "getBoundingClientRect");
      await act(() => sc.dispatchEvent(new Event("scroll")));
      // toEqual would match the old element too (same markup): compare identity
      expect(observers.io!.targets.size).toBe(1);
      expect(observers.io!.targets.has(fresh)).toBe(true);
      // the new card scrolled into view: the pill goes away
      await intersect(fresh, true);
      expect(out()).toBe(false);
      // it looked once and read no layout; scrolls after it look for nothing
      expect(query).toHaveBeenCalledTimes(1);
      for (let i = 0; i < 10; i++) await act(() => sc.dispatchEvent(new Event("scroll")));
      expect(query).toHaveBeenCalledTimes(1);
      expect(rect).not.toHaveBeenCalled();
    });

    it("follows a new plan, and ignores what the old card reports", async () => {
      await render({ id: "p1", cards: ["p1"] });
      const old = card("p1");
      await render({ id: "p2", cards: ["p1", "p2"] });
      expect([...observers.io!.targets]).toEqual([card("p2")]);
      await intersect(old, false);
      expect(out()).toBe(false);
      await intersect(card("p2"), false);
      expect(out()).toBe(true);
      await render({ id: "p2", cards: ["p2"] }); // the old plan's card is gone with it
      await intersect(card("p2"), true);
      expect(out()).toBe(false);
      const sc = scroller();
      const query = vi.spyOn(Element.prototype, "querySelector");
      for (let i = 0; i < 3; i++) await act(() => sc.dispatchEvent(new Event("scroll")));
      // a scroll listener left from p1 would find its card gone, look for p1, find none and show the pill
      expect(out()).toBe(false);
      expect(query).not.toHaveBeenCalled();
    });

    it("follows a body drawn again in a new element, which its ResizeObserver no longer sees", async () => {
      await render({ id: "p1", cards: [] }); // inside a folded summary
      expect(out()).toBe(true);
      // the page draws the chat again (a view switch that wraps it differently), this time with the summary open
      await render({ id: "p1", cards: ["p1"], box: 1 });
      await act(async () => {}); // the MutationObserver's report
      expect([...observers.io!.targets]).toEqual([card("p1")]);
      await intersect(card("p1"), true);
      expect(out()).toBe(false);
    });

    it("watches a scroller with nothing in it yet, and finds the card once its content box comes", async () => {
      await render({ id: "p1", cards: [], bare: true });
      expect(out()).toBe(true); // not drawn
      await render({ id: "p1", cards: ["p1"] });
      await act(async () => {}); // the MutationObserver's report
      expect([...observers.io!.targets]).toEqual([card("p1")]);
      await intersect(card("p1"), true);
      expect(out()).toBe(false);
    });

    it("follows a scroller drawn again in a new element", async () => {
      await render({ id: "p1", cards: ["p1"] });
      const old = scroller();
      await render({ id: "p1", cards: ["p1"], frame: 1 });
      expect(scroller()).not.toBe(old);
      expect(observers.io!.root).toBe(scroller());
      await intersect(card("p1"), true);
      expect(out()).toBe(false);
    });

    it("is not out without a plan", async () => {
      await render({ cards: ["p1"] });
      expect(out()).toBe(false);
      expect(observers.io).toBeUndefined();
    });

    it("measures on scroll where there is no IntersectionObserver", async () => {
      const g = globalThis as Record<string, unknown>;
      const saved = g.IntersectionObserver;
      g.IntersectionObserver = undefined;
      try {
        let cardTop = 100;
        vi.spyOn(Element.prototype, "getBoundingClientRect").mockImplementation(function (this: Element) {
          const top = this.hasAttribute("data-scroller") ? 0 : cardTop;
          const height = this.hasAttribute("data-scroller") ? 600 : 40;
          return { top, bottom: top + height, left: 0, right: 0, width: 0, height, x: 0, y: top, toJSON() {} } as DOMRect;
        });
        await render({ id: "p1", cards: ["p1"] });
        expect(out()).toBe(false);
        cardTop = -500; // scrolled past
        await act(() => scroller().dispatchEvent(new Event("scroll")));
        expect(out()).toBe(true);
        cardTop = 600; // the card's top on the view's bottom edge still counts as in view
        await act(() => scroller().dispatchEvent(new Event("scroll")));
        expect(out()).toBe(false);
      } finally {
        g.IntersectionObserver = saved;
      }
    });
  });
});

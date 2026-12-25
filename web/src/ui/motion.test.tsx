// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { ENTER_MS, TWEEN_MS, useAnimatedPresence, useArrivals, useTween } from "./motion";
import { isolateBlock } from "../test-support/shared-suite";

vi.hoisted(() => {
  window.matchMedia = ((query: string) => ({
    get matches() {
      return query.includes("reduce") && (globalThis as { __reduce?: boolean }).__reduce === true;
    },
    media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false,
  })) as unknown as typeof window.matchMedia;
});
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// The shared motion hooks (#3434): a value on its way to the next one, and the rows that just came in. Frames are
// driven by hand.
describe("basics", () => {
  isolateBlock();

  let frames = new Map<number, FrameRequestCallback>();

  let nextFrame = 0;

  let clock = 0;

  let host: HTMLDivElement;

  let root: Root;

  beforeEach(() => {
    frames = new Map();
    nextFrame = 0;
    clock = 0;
    (globalThis as { __reduce?: boolean }).__reduce = false;
    vi.stubGlobal("requestAnimationFrame", (f: FrameRequestCallback) => {
      frames.set(++nextFrame, f);
      return nextFrame;
    });
    vi.stubGlobal("cancelAnimationFrame", (id: number) => frames.delete(id));
    vi.useFakeTimers({ toFake: ["setTimeout", "clearTimeout"] });
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    vi.useRealTimers();
    vi.unstubAllGlobals();
  });

  const tick = (ms: number) =>
    act(() => {
      clock += ms;
      const due = [...frames.values()];
      frames.clear();
      due.forEach((f) => f(clock));
    });

  function Count({ n }: { n: number }) {
    return <span>{Math.round(useTween([n], "count")?.[0] ?? n)}</span>;
  }

  function Rows({ keys }: { keys: string[] }) {
    const fresh = useArrivals(keys);
    return <span>{[...fresh].join(",")}</span>;
  }

  describe("useTween", () => {
    it("goes to the new value and lands on it", () => {
      act(() => root.render(<Count n={100} />));
      act(() => root.render(<Count n={1100} />));
      expect(host.textContent).toBe("100");
      tick(0);
      tick(TWEEN_MS / 2);
      expect(Number(host.textContent)).toBeGreaterThan(600); // fast, then settling
      expect(Number(host.textContent)).toBeLessThan(1100);
      tick(TWEEN_MS);
      expect(host.textContent).toBe("1100");
      expect(frames.size).toBe(0);
    });

    it("is there at once under reduced motion", () => {
      (globalThis as { __reduce?: boolean }).__reduce = true;
      act(() => root.render(<Count n={1} />));
      act(() => root.render(<Count n={900} />));
      expect(host.textContent).toBe("900");
    });
  });

  describe("useArrivals", () => {
    it("names only the keys that came after the first draw, for a moment", () => {
      act(() => root.render(<Rows keys={["a", "b"]} />));
      expect(host.textContent).toBe("");
      act(() => root.render(<Rows keys={["a", "b", "c"]} />));
      expect(host.textContent).toBe("c");
      act(() => vi.advanceTimersByTime(ENTER_MS + 50));
      expect(host.textContent).toBe("");
    });

    it("names none with reduced motion", () => {
      (globalThis as { __reduce?: boolean }).__reduce = true;
      act(() => root.render(<Rows keys={["a"]} />));
      act(() => root.render(<Rows keys={["a", "b"]} />));
      expect(host.textContent).toBe("");
    });
  });
});

describe("useAnimatedPresence", () => {
  let host: HTMLDivElement;
  let root: Root;
  /** The exits playing: each ends when its `finish` is called. */
  let exits: { finish: () => Promise<void>; cancelled: boolean }[];

  function Pill({ present }: { present: boolean }) {
    const { mounted, leaving, ref } = useAnimatedPresence(present);
    return mounted ? <div ref={ref} data-pill inert={leaving}>Jump to latest</div> : null;
  }
  const show = (present: boolean) => act(() => root.render(<Pill present={present} />));
  const pill = () => host.querySelector<HTMLElement>("[data-pill]");

  beforeEach(() => {
    (globalThis as { __reduce?: boolean }).__reduce = false;
    exits = [];
    Element.prototype.animate = () => {
      let done!: () => void;
      const finished = new Promise<void>((r) => { done = r; });
      const exit = { cancelled: false, finish: () => act(async () => { done(); await finished; }) };
      exits.push(exit);
      return { finished, cancel: () => { exit.cancelled = true; } } as unknown as Animation;
    };
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
  });

  afterEach(() => {
    act(() => root.unmount());
    host.remove();
    delete (Element.prototype as { animate?: unknown }).animate;
  });

  it("stays, out of reach, until it has left", async () => {
    show(true);
    const el = pill()!;
    expect(el.hasAttribute("inert")).toBe(false);
    show(false);
    expect(pill()).toBe(el);
    expect(el.hasAttribute("inert")).toBe(true);
    await exits[0].finish();
    expect(pill()).toBeNull();
  });

  it("is simply there again when wanted on the way out", async () => {
    show(true);
    const el = pill()!;
    show(false);
    show(true);
    expect(pill()).toBe(el);
    expect(el.hasAttribute("inert")).toBe(false);
    expect(exits[0].cancelled).toBe(true);
    await exits[0].finish();
    expect(pill()).toBe(el);
  });

  it("goes at once under reduced motion", () => {
    show(true);
    (globalThis as { __reduce?: boolean }).__reduce = true;
    show(false);
    expect(pill()).toBeNull();
    expect(exits).toEqual([]);
  });
});

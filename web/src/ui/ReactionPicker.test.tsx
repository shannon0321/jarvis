// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import type { MessageReactions } from "../lib/reactions";
import { ReactionPicker } from "./ReactionPicker";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const value: MessageReactions = {
  reactions: [{ emoji: "👍", actors: ["me"] }],
  mine: (emoji) => emoji === "👍",
  toggle: vi.fn(),
  room: undefined,
};
const close = vi.fn();
let host: HTMLDivElement;
let anchor: HTMLButtonElement;
let root: Root;
let anchorTop: number;
let viewport: EventTarget & { height: number; offsetTop: number; scale: number };

beforeEach(() => {
  vi.useFakeTimers();
  close.mockClear();
  vi.stubGlobal("innerWidth", 1440);
  vi.stubGlobal("innerHeight", 820);
  viewport = Object.assign(new EventTarget(), { height: 820, offsetTop: 0, scale: 1 });
  vi.stubGlobal("visualViewport", viewport);
  host = document.body.appendChild(document.createElement("div"));
  anchor = host.appendChild(document.createElement("button"));
  root = createRoot(host.appendChild(document.createElement("div")));
  anchorTop = 350;
  vi.spyOn(anchor, "getBoundingClientRect").mockImplementation(() => new DOMRect(40, anchorTop, 24, 24));
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(56);
  vi.spyOn(HTMLElement.prototype, "offsetWidth", "get").mockReturnValue(276);
  act(() => root.render(<ReactionPicker anchor={anchor} value={value} onClose={close} />));
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
  vi.useRealTimers();
});

const picker = () => document.querySelector<HTMLElement>("[data-reaction-picker]")!;

it.each(["nested scroll", "window resize", "visual viewport resize"])("repositions the open picker after %s", (change) => {
  const panel = picker();
  expect(panel.style.top).toBe("380px");
  act(() => {
    if (change === "nested scroll") {
      anchorTop -= 60;
      host.dispatchEvent(new Event("scroll"));
    } else if (change === "window resize") {
      anchorTop -= 60;
      window.dispatchEvent(new Event("resize"));
    } else {
      viewport.height = 400;
      viewport.dispatchEvent(new Event("resize"));
    }
    vi.advanceTimersToNextFrame();
  });
  expect(close).not.toHaveBeenCalled();
  expect(picker()).toBe(panel);
  expect(panel.style.top).toBe(change === "visual viewport resize" ? "288px" : "320px");
});

it("keeps its last position when the anchor detaches before repositioning", () => {
  const panel = picker();
  expect([panel.style.left, panel.style.top]).toEqual(["40px", "380px"]);

  act(() => {
    window.dispatchEvent(new Event("resize"));
    anchor.remove();
    vi.mocked(anchor.getBoundingClientRect).mockReturnValue(new DOMRect());
    vi.advanceTimersToNextFrame();
  });

  expect([panel.style.left, panel.style.top]).toEqual(["40px", "380px"]);
  expect(close).not.toHaveBeenCalled();
});

it("draws the pressed choice with the pill's accent border", () => {
  const selected = picker().querySelector('button[aria-pressed="true"]')!;
  expect(selected.textContent).toBe("👍");
  expect([...selected.classList]).toEqual(expect.arrayContaining(["border", "border-accent/50"]));
  expect(picker().querySelector('button[aria-pressed="false"]')?.classList.contains("border-accent/50")).toBe(false);
});

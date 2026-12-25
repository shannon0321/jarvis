// @vitest-environment jsdom
// Stop takes Send's place the moment a message goes: what is left of a double click must not stop the Agent just told.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { ComposerActions } from "./ComposerActions";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement;
let root: Root;
const stop = vi.fn();
const send = vi.fn();
const draw = (sent: boolean) => act(() => root.render(
  <ComposerActions roundVoice={false} editingPrompt={false} onStop={sent ? stop : undefined} nudge={0} steer canSend={!sent} onSend={send} />));
/** `detail` as the browser counts it: 0 a key, 1 a click, 2 the second of a double click. */
const press = (detail: number) => act(() => { host.querySelector("button")!.dispatchEvent(new MouseEvent("click", { bubbles: true, detail })); });

beforeEach(() => {
  vi.useFakeTimers({ toFake: ["performance"] });
  stop.mockClear();
  send.mockClear();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  draw(false);
  press(1);
  draw(true);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

it("goes on clicking where Send was without stopping anything", () => {
  expect(send).toHaveBeenCalledOnce();
  expect(host.querySelector('[data-testid="composer-stop"]')).not.toBeNull();
  press(2);
  press(3);
  // a finger's second tap counts from one again
  press(1);
  // a slow double click, by a mouse set up for one
  vi.advanceTimersByTime(700);
  press(2);
  expect(stop).not.toHaveBeenCalled();
});

it("takes no key for a stop that was still meant for Send, held or pressed twice", () => {
  const button = host.querySelector("button")!;
  const key = new KeyboardEvent("keydown", { key: "Enter", repeat: true, bubbles: true, cancelable: true });
  act(() => { button.dispatchEvent(key); });
  expect(key.defaultPrevented).toBe(true);
  press(0);
  expect(stop).not.toHaveBeenCalled();
});

it("stops on a click or a key of its own, and at once where no message went just before", () => {
  vi.advanceTimersByTime(700);
  press(0);
  press(1);
  expect(stop).toHaveBeenCalledTimes(2);
  act(() => root.render(null));
  draw(true);
  press(1);
  expect(stop).toHaveBeenCalledTimes(3);
});

it("is one button all the way, so that the arrow becomes the square and the keyboard keeps its place", () => {
  const button = host.querySelector("button")!, icon = button.querySelector("svg")!;
  expect(icon.hasAttribute("data-on")).toBe(true);
  act(() => root.render(<ComposerActions roundVoice={false} editingPrompt={false} onStop={stop} stopping nudge={0} steer canSend={false} onSend={send} />));
  expect(button.disabled).toBe(true);
  expect(button.querySelectorAll("svg")).toHaveLength(2);
  draw(false);
  expect(host.querySelector("button")).toBe(button);
  expect(button.querySelector("svg")).toBe(icon);
  expect(icon.hasAttribute("data-on")).toBe(false);
});

it("is Stop from the press that sends, with nothing to stop until the turn begins, and Send again once the owner writes on", () => {
  const onItsWay = (canSend: boolean) => act(() => root.render(<ComposerActions roundVoice={false} editingPrompt={false} sending nudge={0} steer={false} canSend={canSend} onSend={send} />));
  onItsWay(false);
  const button = host.querySelector("button")!;
  expect(button.dataset.testid).toBe("composer-stop");
  expect(button.disabled).toBe(true);
  // no paler than the Stop it is about to be
  expect(button.className).toContain("bg-ink");
  expect(button.className).not.toContain("opacity-45");
  onItsWay(true);
  expect(button.dataset.testid).toBe("composer-send");
  expect(button.disabled).toBe(false);
});

it("draws the arrow only on a blocked button that leads somewhere", () => {
  const blocked = (onClick?: () => void) => act(() => root.render(<ComposerActions roundVoice={false} editingPrompt={false} blocked={{ label: "不可用", onClick }} nudge={0} steer={false} canSend={false} onSend={send} />));
  blocked();
  const button = () => host.querySelector<HTMLButtonElement>('[data-testid="composer-blocked"]')!;
  expect(button().disabled).toBe(true);
  expect(button().textContent).toBe("不可用");
  expect(button().querySelector("svg")).toBeNull();
  blocked(stop);
  expect(button().disabled).toBe(false);
  expect(button().querySelector("svg")).not.toBeNull();
});

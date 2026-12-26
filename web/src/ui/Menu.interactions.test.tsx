// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, onTestFinished, vi } from "vitest";
import { Menu } from "./atoms/Menu";
import type { MenuItem } from "./menu-model";

let root: Root;
let host: HTMLDivElement;
let trigger: HTMLButtonElement;
let narrow: boolean;

beforeEach(() => {
  narrow = false;
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  vi.stubGlobal("CSS", { escape: (s: string) => s.replace(/[^\w-]/g, (c) => `\\${c}`) });
  vi.stubGlobal("matchMedia", (query: string) => ({
    matches: narrow && query.includes("max-width"), media: query, addEventListener() {}, removeEventListener() {},
  }));
  host = document.createElement("div");
  trigger = document.createElement("button");
  document.body.append(trigger, host);
  root = createRoot(host);
  trigger.focus();
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  trigger.remove();
  vi.unstubAllGlobals();
});

function open(items: MenuItem[]) {
  const onClose = vi.fn();
  function Open() {
    const [shown, setShown] = useState(true);
    return shown ? <Menu anchor={trigger} items={items} onClose={() => { onClose(); setShown(false); }} /> : null;
  }
  act(() => root.render(<Open />));
  return onClose;
}

const menu = () => document.querySelector("[role=menu]");
const rows = () => document.querySelectorAll<HTMLButtonElement>("[role=menuitem]");
const key = (key: string, options: KeyboardEventInit = {}) => {
  const e = new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true, ...options });
  act(() => void document.activeElement!.dispatchEvent(e));
  return e;
};
const copy = { key: "copy", label: "Copy", onSelect: () => {} };
const close = { key: "close", label: "Close", closes: true, confirm: "Close now", onSelect: () => {} };

it("closes on Back on a narrow screen without leaving the page", async () => {
  narrow = true;
  history.replaceState(null, "", "/t/m/w/tab/s1");
  const before = history.length;
  const onClose = open([copy]);
  expect(history.length).toBe(before + 1);
  expect(location.pathname).toBe("/t/m/w/tab/s1");
  await act(async () => {
    const popped = new Promise<void>((resolve) => window.addEventListener("popstate", () => resolve(), { once: true }));
    history.back();
    await popped;
  });
  expect(onClose).toHaveBeenCalledOnce();
  expect(menu()).toBeNull();
  expect(location.pathname).toBe("/t/m/w/tab/s1");
});

it("leaves desktop history alone and closes only for a press outside the trigger and menu", () => {
  const before = history.length;
  const onClose = open([copy]);
  expect(history.length).toBe(before);
  const press = (target: EventTarget) => act(() => void target.dispatchEvent(new PointerEvent("pointerdown", { bubbles: true })));
  press(trigger);
  press(rows()[0]);
  expect(onClose).not.toHaveBeenCalled();
  press(window); // An EventTarget outside the DOM.
  expect(onClose).toHaveBeenCalledOnce();
});

it.each([false, true])("leaves Tab to the browser from the trigger (Shift %s)", (shiftKey) => {
  open([copy, close]);
  key("ArrowDown");
  expect(key("Tab", { shiftKey }).defaultPrevented).toBe(false);
  expect(menu()).toBeNull();
  expect(document.activeElement).toBe(trigger);
});

it("closes once a dialog opened over it has the focus, and stays inside the one it was opened from", () => {
  const dialog = () => {
    const el = document.body.appendChild(document.createElement("div"));
    el.setAttribute("aria-modal", "true");
    const field = el.appendChild(document.createElement("input"));
    onTestFinished(() => el.remove());
    return { el, field };
  };
  const own = dialog();
  own.el.append(trigger);
  trigger.focus();
  const onClose = open([copy]);
  act(() => own.field.focus());
  expect(onClose).not.toHaveBeenCalled();
  act(() => dialog().field.focus());
  expect(onClose).toHaveBeenCalledOnce();
  expect(menu()).toBeNull();
});

it("returns focus to the trigger before tabbing away from a pending confirmation", () => {
  const run = vi.fn();
  open([copy, { ...close, onSelect: run }]);
  const row = rows()[1];
  row.focus();
  act(() => row.click());
  expect(row.textContent).toContain("Close now");
  expect(key("Tab").defaultPrevented).toBe(false);
  expect(menu()).toBeNull();
  expect(document.activeElement).toBe(trigger);
  expect(run).not.toHaveBeenCalled();
});

it("describes the consequence only while confirming and runs on the second click", () => {
  const push = vi.fn();
  const detail = "main goes to its upstream branch. Never forced.";
  open([{ key: "push", label: "Push", confirm: "Push now", confirmDetail: detail, onSelect: push }]);
  const row = rows()[0];
  expect(row.textContent).toBe("Push");
  act(() => row.click());
  expect(push).not.toHaveBeenCalled();
  expect(row.textContent).toContain("Push now");
  expect(row.textContent).toContain(detail);
  expect(document.getElementById(row.getAttribute("aria-describedby")!)?.textContent).toBe(detail);
  act(() => row.click());
  expect(push).toHaveBeenCalledOnce();
});

it("withdraws a keyboard confirmation on moving away and requires two fresh Backspaces", () => {
  const run = vi.fn();
  open([copy, { ...close, onSelect: run }]);
  key("Backspace");
  expect(rows()[1].textContent).toContain("Close now");
  key("Home");
  expect(rows()[1].textContent).not.toContain("Close now");
  key("Backspace");
  expect(run).not.toHaveBeenCalled();
  key("Backspace");
  expect(run).toHaveBeenCalledOnce();
  expect(menu()).toBeNull();
});

// Safari reports candidate selection with keyCode 229 even when isComposing is false.
const candidate = { keyCode: 229, isComposing: false };
it("leaves candidate keys to the input method without moving or selecting a row", () => {
  const select = vi.fn();
  open([{ ...copy, onSelect: select }, close]);
  expect(key("ArrowDown", candidate).defaultPrevented).toBe(false);
  expect(key("Enter", candidate).defaultPrevented).toBe(false);
  expect(select).not.toHaveBeenCalled();
  key("ArrowDown");
  key("Enter");
  expect(select).toHaveBeenCalledOnce();
});

function openRename() {
  const pin = vi.fn();
  const commit = vi.fn(async () => {});
  open([
    { key: "pin", label: "Pin", accel: "P", onSelect: pin },
    { key: "rename", label: "Rename", accel: "R", onSelect: () => {}, rename: { value: "旧名字", commit } },
  ]);
  return { pin, commit };
}

it("commits a changed name only after the input method has finished", async () => {
  const { commit } = openRename();
  act(() => rows()[1].click());
  const input = document.querySelector("input")!;
  expect(document.activeElement).toBe(input);
  act(() => {
    Object.getOwnPropertyDescriptor(HTMLInputElement.prototype, "value")!.set!.call(input, "新名字");
    input.dispatchEvent(new Event("input", { bubbles: true }));
  });
  key("Enter", candidate);
  expect(commit).not.toHaveBeenCalled();
  await act(async () => void key("Enter"));
  expect(commit).toHaveBeenCalledExactlyOnceWith("新名字");
  expect(document.activeElement).toBe(trigger);
});

it("returns focus on cancel, then closes the menu on the next Escape", () => {
  const { commit } = openRename();
  key("r");
  expect(document.activeElement?.tagName).toBe("INPUT");
  key("Escape");
  expect(document.querySelector("input")).toBeNull();
  expect(rows()[1].textContent).toBe("RenameR");
  expect(document.activeElement).toBe(trigger);
  key("Escape");
  expect(menu()).toBeNull();
  expect(document.activeElement).toBe(trigger);
  expect(commit).not.toHaveBeenCalled();
});

it("resumes keyboard navigation at Rename after Escape or accepting an unchanged name", () => {
  const { pin, commit } = openRename();
  const highlighted = () => menu()?.querySelector<HTMLElement>("span[aria-hidden]")?.style.opacity === "1";
  expect(highlighted()).toBe(false);
  key("r");
  key("Escape");
  expect(highlighted()).toBe(true);
  expect(key("Enter").defaultPrevented).toBe(true);
  expect(document.activeElement?.tagName).toBe("INPUT");
  key("Enter");
  expect(commit).not.toHaveBeenCalled();
  expect(document.activeElement).toBe(trigger);
  expect(highlighted()).toBe(true);
  key("ArrowUp");
  key("Enter");
  expect(pin).toHaveBeenCalledOnce();
});

it("places the highlight at once where it appears, and glides only between rows in sight", () => {
  open([copy, close]);
  const transition = () => menu()!.querySelector<HTMLElement>("span[aria-hidden]")!.style.transition;
  key("ArrowDown");
  expect(transition()).toMatch(/^opacity /);
  key("ArrowDown");
  expect(transition()).toMatch(/^transform .*height .*opacity /);
});

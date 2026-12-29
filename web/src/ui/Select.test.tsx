// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { Dialog } from "./atoms/Dialog";
import { Select, type SelectOption } from "./Select";

const options: SelectOption[] = [
  { value: "a", label: "Apple", group: "Fruit" },
  { value: "b", label: "Berry", disabled: true, group: "Fruit" },
  { value: "c", label: "Cherry", description: "Dark red", group: "Fruit" },
  { value: "d", label: "Carrot", group: "Vegetables" },
];
let host: HTMLDivElement;
let root: Root;
const change = vi.fn();
const field = (choices = options) => <Select id="food" aria-invalid aria-describedby="hint" options={choices} value="a" onChange={change} />;
const trigger = () => document.querySelector<HTMLButtonElement>('[role="combobox"]')!;
const list = () => document.querySelector<HTMLElement>('[role="listbox"]');
const active = () => document.getElementById(trigger().getAttribute("aria-activedescendant")!)!;
const key = (key: string) => act(() => { trigger().dispatchEvent(new KeyboardEvent("keydown", { key, bubbles: true, cancelable: true })); });

beforeEach(() => {
  vi.stubGlobal("IS_REACT_ACT_ENVIRONMENT", true);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  change.mockClear();
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.restoreAllMocks();
  vi.unstubAllGlobals();
});

it("opens from its label, names groups, and keeps the checked and highlighted rows separate", () => {
  act(() => root.render(<><label htmlFor="food">Food</label>{field()}<span id="hint">Choose fruit</span></>));
  act(() => host.querySelector("label")!.click());
  expect(document.activeElement).toBe(trigger());
  expect(trigger().getAttribute("aria-invalid")).toBe("true");
  expect(trigger().getAttribute("aria-describedby")).toBe("hint");
  expect(trigger().getAttribute("aria-controls")).toBe(list()!.id);
  expect(trigger().getAttribute("aria-expanded")).toBe("true");
  expect([...list()!.querySelectorAll('[role="group"]')].map((g) => g.ariaLabel)).toEqual(["Fruit", "Vegetables"]);
  expect(active().textContent).toBe("Apple");
  const unavailable = list()!.querySelector<HTMLElement>('[aria-disabled="true"]')!;
  act(() => unavailable.click());
  key("ArrowDown");
  expect(active().textContent).toBe("CherryDark red");
  expect(list()!.querySelector('[aria-selected="true"] [data-icon="check"]')?.parentElement?.textContent).toBe("Apple");
  expect(change).not.toHaveBeenCalled();
  key("Enter");
  expect(change.mock.calls).toEqual([["c"]]);
  expect(trigger().getAttribute("aria-expanded")).toBe("false");
  expect(document.activeElement).toBe(trigger());
});

it("tracks the keyed value through reordering and cancels if that option disappears", () => {
  act(() => root.render(field()));
  act(() => trigger().focus());
  key(" ");
  key("End");
  expect(active().textContent).toBe("Carrot");
  key("ArrowUp");
  expect(active().dataset.value).toBe("c");
  key("Home");
  expect(active().dataset.value).toBe("a");
  key("C");
  key("a");
  expect(active().dataset.value).toBe("d");
  act(() => root.render(field([...options].reverse())));
  expect(active().dataset.value).toBe("d");
  act(() => root.render(field(options.slice(0, 2))));
  expect(list()).toBeNull();
  expect(change).not.toHaveBeenCalled();
  key("Enter");
  key(" ");
  expect(change).not.toHaveBeenCalled();
});

it("uses the top Escape layer in a dialog and cancels without changing the value", () => {
  const close = vi.fn();
  act(() => root.render(<Dialog title="Menu" open onClose={close}>{field()}</Dialog>));
  act(() => trigger().click());
  key("End");
  key("Escape");
  expect(list()).toBeNull();
  expect(close).not.toHaveBeenCalled();
  expect(change).not.toHaveBeenCalled();
  expect(document.activeElement).toBe(trigger());
  key("Escape");
  expect(close).toHaveBeenCalledOnce();
});

it("clamps its portal above a low trigger, tracks a scrolling parent and closes outside", () => {
  vi.stubGlobal("innerWidth", 390);
  vi.stubGlobal("innerHeight", 520);
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockReturnValue(200);
  act(() => root.render(field()));
  const rect = vi.spyOn(trigger(), "getBoundingClientRect").mockReturnValue(new DOMRect(270, 454, 100, 44));
  act(() => trigger().click());
  expect(list()!.parentElement).toBe(document.body);
  expect(list()!.style.left).toBe("174px");
  expect(list()!.style.top).toBe("248px");
  rect.mockReturnValue(new DOMRect(20, 60, 350, 44));
  act(() => { host.dispatchEvent(new Event("scroll")); });
  expect(list()!.style.top).toBe("110px");
  expect(list()!.style.width).toBe("350px");
  act(() => { host.dispatchEvent(new Event("pointerdown", { bubbles: true })); });
  expect(list()).toBeNull();
  expect(change).not.toHaveBeenCalled();
});

it("keeps disabled fields closed and lets Tab move focus out without committing a preview", () => {
  act(() => root.render(<Select value="b" disabled options={options} onChange={change} />));
  act(() => trigger().click());
  expect(trigger().textContent).toBe("Berry");
  expect(list()).toBeNull();
  act(() => root.render(<>{field()}<input /></>));
  act(() => trigger().click());
  key("End");
  act(() => host.querySelector("input")!.focus());
  expect(list()).toBeNull();
  expect(change).not.toHaveBeenCalled();
});

it("starts a new search after a miss when a saved value is absent from the catalog", () => {
  act(() => root.render(<Select value="retired" options={options} onChange={change} />));
  act(() => trigger().focus());
  key("x");
  key("c");
  expect(active().dataset.value).toBe("c");
  key(" ");
  expect(change.mock.calls).toEqual([["c"]]);
});

it("keeps portal clicks inside the field when its parent card opens a page", () => {
  const navigate = vi.fn();
  act(() => root.render(<div onClick={navigate}>{field()}</div>));
  act(() => trigger().focus());
  key("End");
  act(() => active().click());
  expect(change.mock.calls).toEqual([["d"]]);
  expect(navigate).not.toHaveBeenCalled();
});

it("moves the highlight when an earlier row wraps without changing the order", () => {
  vi.spyOn(HTMLElement.prototype, "offsetTop", "get").mockImplementation(function (this: HTMLElement) {
    return this.dataset.value === "c" && list()?.textContent?.includes("Longer") ? 120 : 72;
  });
  act(() => root.render(field()));
  act(() => trigger().click());
  key("ArrowDown");
  const highlight = list()!.querySelector<HTMLElement>("span[aria-hidden]")!;
  expect(highlight.style.transform).toBe("translateY(72px)");
  act(() => root.render(field([{ ...options[0], label: "Longer name" }, ...options.slice(1)])));
  expect(active().dataset.value).toBe("c");
  expect(highlight.style.transform).toBe("translateY(120px)");
});

it("shows the stored value if a refreshed list no longer offers it", () => {
  act(() => root.render(field()));
  act(() => root.render(field(options.slice(1))));
  expect(trigger().textContent).toBe(trigger().value);
  expect(trigger().value).toBe("a");
  expect(change).not.toHaveBeenCalled();
});

it("keeps a manually scrolled list in place across refreshes until another navigation key", () => {
  const many = Array.from({ length: 30 }, (_, i) => ({ value: String(i), label: String(i) }));
  const render = () => act(() => root.render(<Select value="0" options={[...many]} onChange={change} />));
  render();
  act(() => trigger().click());
  const box = list()!;
  Object.defineProperties(box, { clientHeight: { value: 180 }, scrollHeight: { value: 1080 } });
  box.getBoundingClientRect = () => new DOMRect(0, 0, 240, 180);
  for (const row of box.querySelectorAll<HTMLElement>("[role=option]")) {
    row.getBoundingClientRect = () => new DOMRect(0, Number(row.dataset.value) * 36 - box.scrollTop, 240, 36);
  }
  box.scrollTop = 400;
  act(() => { box.dispatchEvent(new Event("scroll")); });
  render();
  expect(box.scrollTop).toBe(400);
  key("ArrowDown");
  expect(box.scrollTop).toBeLessThan(36);
});

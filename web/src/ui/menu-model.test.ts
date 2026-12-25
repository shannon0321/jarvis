import { describe, expect, it } from "vitest";
import { accelLabel, activation, edge, enabled, isContextKey, keyIntent, menuAtFromContext, renameCommit, rowLabel, step, type MenuItem } from "./menu-model";

const item = (key: string, extra: Partial<MenuItem> = {}): MenuItem => ({ key, label: key, onSelect: () => {}, ...extra });

const items: MenuItem[] = [
  item("copy", { accel: "c" }),
  item("off", { disabled: true, accel: "x" }),
  item("git", { accel: "g", children: [item("pull", { accel: "p" })] }),
  item("rename", { accel: "r", rename: { value: "build", commit: () => {} } }),
  item("close", { danger: true, closes: true, confirm: "确认关闭" }),
];

describe("moving through the rows", () => {
  it("skips rows that cannot be chosen and wraps round", () => {
    expect(step(items, -1, 1)).toBe(0);
    expect(step(items, -1, -1)).toBe(4);
    expect(step(items, 0, 1)).toBe(2);
    expect(step(items, 4, 1)).toBe(0);
    expect(step(items, 0, -1)).toBe(4);
    expect(step(items, 2, -1)).toBe(0);
  });
  it("stays put when no row can be chosen", () => {
    expect(step([item("a", { disabled: true })], -1, 1)).toBe(-1);
    expect(step([], 0, 1)).toBe(0);
  });
  it("finds the ends", () => {
    expect(edge(items, false)).toBe(0);
    expect(edge([item("a", { disabled: true }), item("b")], false)).toBe(1);
    expect(edge([item("a"), item("b", { disabled: true })], true)).toBe(0);
    expect(edge([], true)).toBe(-1);
  });
});

describe("keys in an open menu", () => {
  const key = (k: string, active = -1, depth = 0, list = items, mods: object = {}) => keyIntent({ key: k, ...mods }, list, active, depth);

  it("↓ ↑ move, Home End jump", () => {
    expect(key("ArrowDown", 0)).toEqual({ type: "move", index: 2 });
    expect(key("ArrowUp", -1)).toEqual({ type: "move", index: 4 });
    expect(key("Home", 3)).toEqual({ type: "move", index: 0 });
    expect(key("End", 0)).toEqual({ type: "move", index: 4 });
  });
  it("Enter chooses the highlighted row and nothing before one is", () => {
    expect(key("Enter", 3)).toEqual({ type: "choose", index: 3 });
    expect(key("Enter", -1)).toEqual({ type: "none" });
    expect(key("Enter", 1)).toEqual({ type: "none" }); // a disabled row
  });
  it("→ opens a submenu only on a row that has one; ← goes back only inside one", () => {
    expect(key("ArrowRight", 2)).toEqual({ type: "choose", index: 2 });
    expect(key("ArrowRight", 0)).toEqual({ type: "none" });
    expect(key("ArrowLeft", 0, 1)).toEqual({ type: "back" });
    expect(key("ArrowLeft", 0, 0)).toEqual({ type: "none" });
  });
  it("Esc closes", () => {
    expect(key("Escape", 2, 1)).toEqual({ type: "close" });
  });
  it("Tab leaves: the menu closes and the focus moves on, at any level and with a row highlighted or not", () => {
    expect(key("Tab", 2)).toEqual({ type: "leave" });
    expect(key("Tab", -1, 1)).toEqual({ type: "leave" });
    expect(key("Tab", 0, 0, items, { shiftKey: true })).toEqual({ type: "leave" });
    expect(key("Tab", 0, 0, items, { ctrlKey: true })).toEqual({ type: "none" }); // the browser's tab switching
  });
  it("a letter chooses its row, in either case, never a disabled one", () => {
    expect(key("c")).toEqual({ type: "choose", index: 0 });
    expect(key("G")).toEqual({ type: "choose", index: 2 });
    expect(key("x")).toEqual({ type: "none" });
    expect(key("z")).toEqual({ type: "none" });
    expect(key("rr")).toEqual({ type: "none" });
  });
  it("⌫ and Delete choose the close action", () => {
    expect(key("Backspace")).toEqual({ type: "choose", index: 4 });
    expect(key("Delete", 0)).toEqual({ type: "choose", index: 4 });
    expect(key("Backspace", -1, 0, [item("a")])).toEqual({ type: "none" });
    expect(key("Delete", -1, 0, [item("a", { closes: true, disabled: true })])).toEqual({ type: "none" });
  });
  it("leaves shortcuts with a modifier to the page", () => {
    expect(key("c", -1, 0, items, { ctrlKey: true })).toEqual({ type: "none" });
    expect(key("c", -1, 0, items, { metaKey: true })).toEqual({ type: "none" });
    expect(key("ArrowDown", -1, 0, items, { altKey: true })).toEqual({ type: "none" });
  });
});

describe("choosing a row", () => {
  const close = items[4];
  it("a danger row with a confirm label asks first, then runs", () => {
    expect(activation(close, null)).toBe("confirm");
    expect(rowLabel(close, null)).toBe("close");
    expect(activation(close, "copy")).toBe("confirm");
    expect(rowLabel(close, "copy")).toBe("close");
    expect(activation(close, "close")).toBe("run");
    expect(rowLabel(close, "close")).toBe("确认关闭");
  });
  it("rows with a submenu or a rename input open them, disabled ones do nothing", () => {
    expect(activation(items[2], null)).toBe("children");
    expect(activation(items[3], null)).toBe("rename");
    expect(activation(items[1], null)).toBe("none");
    expect(activation(undefined, null)).toBe("none");
    expect(activation(item("delete", { danger: true }), null)).toBe("run");
    expect(activation(item("plain"), null)).toBe("run");
  });
  it("shows the letter, or ⌫ on the close action", () => {
    expect(accelLabel(items[0])).toBe("C");
    expect(accelLabel(items[4])).toBe("⌫");
    expect(accelLabel(item("x"))).toBeUndefined();
  });
});

describe("inline rename", () => {
  it("commits only a changed, nonempty name after trimming", () => {
    expect(renameCommit("build", "  deploy ")).toBe("deploy");
    expect(renameCommit("build", "   ")).toBeNull();
    expect(renameCommit("build", "build")).toBeNull();
    expect(renameCommit(" build ", "build")).toBeNull();
  });
});

describe("opening on a row", () => {
  const row = {} as HTMLElement;
  it("anchors a keyboard context menu to the row and a right click to the pointer", () => {
    expect(menuAtFromContext({ clientX: 120, clientY: 48, currentTarget: row })).toEqual({ point: { x: 120, y: 48 } });
    expect(menuAtFromContext({ clientX: 0, clientY: 0, currentTarget: row })).toEqual({ anchor: row });
  });
  it("knows the keys that ask for a menu", () => {
    expect(isContextKey({ key: "ContextMenu" })).toBe(true);
    expect(isContextKey({ key: "F10", shiftKey: true })).toBe(true);
    expect(isContextKey({ key: "F10" })).toBe(false);
    expect(isContextKey({ key: "F10", shiftKey: true, ctrlKey: true })).toBe(false);
    expect(isContextKey({ key: "Enter" })).toBe(false);
  });
});

describe("note rows (#4054)", () => {
  it("are read, not chosen: the keys and the pointer pass over them", () => {
    const list = [item("a", { note: true }), item("b"), item("c", { note: true })];
    expect(enabled(list[0])).toBe(false);
    expect(step(list, -1, 1)).toBe(1);
    expect(step(list, 1, 1)).toBe(1);
    expect(edge(list, true)).toBe(1);
    expect(keyIntent({ key: "Enter" }, list, 0, 0)).toEqual({ type: "none" });
    expect(activation(list[0], null)).toBe("none");
  });
});

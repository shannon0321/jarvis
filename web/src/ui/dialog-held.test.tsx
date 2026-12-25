// @vitest-environment jsdom
// A dialog that holds something typed closes only on purpose: by its close button or its footer's buttons, never by a
// press outside, Escape or Back. One that holds nothing closes at once, as it always has.
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../i18n";
import { pressClose, pressEscape, pressOutside } from "../test-support/stray-close";
import { Dialog } from "./atoms";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let phone = false;
let host: HTMLDivElement;
let root: Root;
let hold: (on: boolean) => void;

function Page() {
  const [open, setOpen] = useState(true);
  const [held, setHeld] = useState(false);
  hold = setHeld;
  return <Dialog open={open} held={held} onClose={() => setOpen(false)} title="新建"><input aria-label="名称" /></Dialog>;
}

const shown = () => document.querySelector('[role="dialog"][aria-modal="true"]') !== null;
const back = () => act(async () => {
  const landed = new Promise((done) => addEventListener("popstate", done, { once: true }));
  history.back();
  await landed;
});

beforeEach(() => {
  phone = false;
  vi.stubGlobal("matchMedia", (q: string) => ({ get matches() { return q === "(max-width: 767px)" && phone; }, media: q, addEventListener() {}, removeEventListener() {} }));
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

describe("a dialog that holds something typed", () => {
  it("stays open on a press outside and on Escape, which is still its own and not the page's, and closes by its button", () => {
    let taken = false;
    const page = (e: KeyboardEvent) => { taken = e.defaultPrevented; };
    act(() => root.render(<Page />));
    act(() => hold(true));
    addEventListener("keydown", page);
    pressOutside();
    pressEscape();
    removeEventListener("keydown", page);
    expect(shown()).toBe(true);
    expect(taken).toBe(true);
    pressClose(t("ui-atoms.close"));
    expect(shown()).toBe(false);
  });

  it.each([["a press outside", pressOutside], ["Escape", pressEscape]])("closes at once on %s while it holds nothing", (_, press) => {
    act(() => root.render(<Page />));
    press();
    expect(shown()).toBe(false);
  });

  it.each([["a phone", true], ["a wide screen", false]])("stays open on Back on %s, every time, and Back closes it again once it holds nothing", async (_, narrow) => {
    phone = narrow;
    act(() => root.render(<Page />));
    act(() => hold(true));
    await back();
    await back();
    expect(shown()).toBe(true);
    act(() => hold(false));
    await back();
    expect(shown()).toBe(false);
  });
});

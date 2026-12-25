// @vitest-environment jsdom
// Leaving the side panel by its "‹" gives the keyboard focus back to the button that opened it, or to the message box when that
// button is gone, never to the page (#5155).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";

vi.mock("./session/FilesPanel", () => ({ FilesPanel: () => <PanelHeader title="Files" /> }));
import { registerComposer } from "../lib/links";
import { useColumn } from "../lib/entry";
import { closePanel, togglePanel } from "../lib/panel";
import { PanelHeader } from "../ui/PanelHeader";
import { ColumnPage } from "./cockpit/RailHost";
import { SidePanel } from "./SidePanel";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

/** The shell: the panel that is open, or none. */
function Host() {
  const column = useColumn();
  return <SidePanel panel={column.panel}>{(hidden) => <ColumnPage column={column} hidden={hidden} />}</SidePanel>;
}

let host: HTMLDivElement;
let root: Root;
let trigger: HTMLButtonElement;
const until = async (ok: () => boolean) => {
  for (let i = 0; i < 200 && !ok(); i++) await act(async () => { await new Promise((r) => setTimeout(r, 10)); });
};
const close = () => host.querySelector<HTMLButtonElement>("aside [data-page-back]");
const landed = (go: () => void) => act(async () => { const gone = new Promise((r) => addEventListener("popstate", r, { once: true })); go(); await gone; });

// the header's Files button, pressed from the keyboard (focused, then clicked, as Enter does)
async function openFromButton() {
  trigger.focus();
  act(() => trigger.click());
  await until(() => Boolean(close()));
  expect(close()).not.toBeNull();
}

// Tab to it and press it
async function pressClose() {
  const back = close()!;
  back.focus();
  expect(document.activeElement).toBe(back);
  await landed(() => back.click());
  expect(host.querySelector("aside")).toBeNull();
}

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  trigger = document.createElement("button");
  trigger.textContent = "文件";
  trigger.addEventListener("click", () => togglePanel({ kind: "files", mid: "m1", sid: "s1", cwd: "/work/demo" }));
  document.body.append(trigger);
  root = createRoot(host);
  act(() => root.render(<Host />));
});

afterEach(() => {
  act(() => root.unmount());
  history.pushState(null, "", "/");
  host.remove();
  trigger.remove();
});

describe("side panel focus on close", () => {
  it("gives the focus back to the button that opened the panel", async () => {
    await openFromButton();
    await pressClose();
    expect(document.activeElement).toBe(trigger);
  });

  it("gives it to the message box when that button is gone", async () => {
    const box = document.createElement("textarea");
    document.body.append(box);
    const unregister = registerComposer({ key: "m1/s1", send: async () => true, focus: () => box.focus() });
    try {
      await openFromButton();
      trigger.remove();
      await pressClose();
      expect(document.activeElement).toBe(box);
    } finally {
      unregister();
      box.remove();
    }
  });

  it("leaves the focus where the user put it when the panel closes from outside", async () => {
    const other = document.createElement("input");
    document.body.append(other);
    try {
      await openFromButton();
      other.focus();
      await landed(closePanel);
      expect(document.activeElement).toBe(other);
    } finally {
      other.remove();
    }
  });
});

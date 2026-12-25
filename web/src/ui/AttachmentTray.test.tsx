// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { AttachmentTray } from "./AttachmentTray";

// An attachment's ✕ on a phone (#11442): its tap area grows out of the tile's corner (touch-hit-corner) instead of
// being centred on it, so a tap on a picture's middle opens the picture rather than removing it.

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

const button = (label: string) => host.querySelector<HTMLButtonElement>(`button[aria-label="${label}"]`)!;

describe("AttachmentTray", () => {
  it("opens a picture from its middle and removes it only from its ✕", () => {
    const onOpen = vi.fn();
    const onRemove = vi.fn();
    act(() => root.render(<AttachmentTray attachments={[{ id: "a", name: "a.png", url: "blob:a" }]} onOpen={onOpen} onRemove={onRemove} />));
    act(() => button("编辑 a.png").click());
    expect(onOpen).toHaveBeenCalledWith("a");
    expect(onRemove).not.toHaveBeenCalled();
    act(() => button("移除 a.png").click());
    expect(onRemove).toHaveBeenCalledWith("a");
  });

  it("gives the ✕ the corner's tap area, reaching further into a file's tile only", () => {
    act(() => root.render(<AttachmentTray attachments={[{ id: "a", name: "a.png", url: "blob:a" }, { id: "b", name: "b.txt" }]} onRemove={() => {}} />));
    const pic = button("移除 a.png").classList;
    expect(pic.contains("touch-hit-corner")).toBe(true);
    expect(pic.contains("touch-hit")).toBe(false);
    expect([...pic].some((c) => c.startsWith("[--hit-in"))).toBe(false);
    const file = button("移除 b.txt").classList;
    expect(file.contains("touch-hit-corner")).toBe(true);
    expect([...file]).toEqual(expect.arrayContaining(["[--hit-in-x:8px]", "[--hit-in-y:24px]"]));
  });
});

// @vitest-environment jsdom
// A file list's rows stand flush with the left edge of the box that scrolls them, so the keyboard's ring is drawn inside
// each: in the tree (wide screens) and in the drill-in list (narrow ones).
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setToken } from "../../../lib/api";
import { FilesPanel } from "../FilesPanel";
import { FilesTree } from "./FilesTree";

vi.mock("../../../lib/use-fs-live", () => ({ useFsLive: () => {} }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
HTMLElement.prototype.scrollTo ??= () => {};
let narrow = false;
window.matchMedia = ((media: string) => ({ get matches() { return narrow && media.includes("max-width"); }, media, addEventListener() {}, removeEventListener() {} })) as unknown as typeof window.matchMedia;

const ROWS = ["/w/src", "/w/notes.txt"];

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  narrow = false;
  localStorage.clear();
  setToken("synthetic");
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const u = new URL(String(input), "http://local.invalid");
    if (u.pathname.endsWith("/git/status")) return Response.json({ is_repo: false, files: [], commits: [] });
    if (u.pathname.endsWith("/fs")) return Response.json({ path: "/w", entries: [{ name: "src", dir: true, size: 0 }, { name: "notes.txt", dir: false, size: 5 }], truncated: false });
    return Response.json({});
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  setToken("");
  vi.unstubAllGlobals();
});

const draw = async (node: React.ReactNode) => {
  await act(async () => root.render(node));
  for (let i = 0; i < 10; i++) await act(async () => { await Promise.resolve(); });
};

describe("file rows", () => {
  it("rings a tree row inward", async () => {
    await draw(<FilesTree mid="m" sid="s" cwd="/w" root="/w" reveal={[]} showHidden={false} git={null} reloads={0} onOpenFile={() => {}} onShowHidden={() => {}} />);
    for (const path of ROWS) expect(host.querySelector(`[role=treeitem] button[title="${path}"]`)?.classList).toContain("focus-ring-inset");
  });

  it("rings a drill-in row inward on a narrow screen", async () => {
    narrow = true;
    await draw(<FilesPanel mid="m" sid="s" cwd="/w" />);
    expect(host.querySelector("[role=tree]")).toBeNull();
    for (const path of ROWS) expect(host.querySelector(`button[title="${path}"]`)?.classList).toContain("focus-ring-inset");
  });
});

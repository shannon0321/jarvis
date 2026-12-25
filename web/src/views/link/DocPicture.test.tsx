// @vitest-environment jsdom
// A picture in a Feishu document, and a whiteboard shown as one, opens in the page's viewer: a link to it would put this
// browser's token in the address bar and the history.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = (q: string) => ({ matches: false, media: q, addEventListener() {}, removeEventListener() {} });
  g.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} };
});
vi.mock("../../ui/LazyImageViewer", () => ({ ImageViewer: ({ images }: { images: { src: string; label?: string }[] }) => <div data-viewer={images[0].src}>{images[0].label}</div> }));

import { setToken } from "../../lib/api";
import { DocTree } from "./DocContent";
import { LinkPanel } from "./LinkPanel";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const SRC = "/api/v1/lark/raw/media/x";
let host: HTMLDivElement;
let root: Root;
beforeEach(() => {
  setToken("jd_example");
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => { act(() => root.unmount()); host.remove(); vi.unstubAllGlobals(); });

/** The picture loads with the token, nothing leads to that address, and a press shows it in the viewer. */
function opensInPlace(label: string) {
  const img = host.querySelector("img")!;
  expect(img.getAttribute("src")).toContain("token=jd_example");
  expect([...host.querySelectorAll("a")].filter((a) => a.href.includes("token="))).toEqual([]);
  const opened = vi.spyOn(window, "open").mockReturnValue(null);
  act(() => img.closest("button")!.click());
  const viewer = host.querySelector<HTMLElement>("[data-viewer]")!;
  expect([viewer.textContent, viewer.dataset.viewer]).toEqual([label, img.getAttribute("src")]);
  expect(opened).not.toHaveBeenCalled();
  expect(location.href).not.toContain("token");
}

it("opens a picture of the text", () => {
  act(() => root.render(<DocTree doc={{ type: "doc", content: [{ type: "image", attrs: { src: SRC, alt: "Plan" } }] }} />));
  opensInPlace("Plan");
});

it("opens a whiteboard, which is a picture alone", async () => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(String(url).includes("/documents/read") ? { title: "Board", object: { kind: "whiteboard", image: SRC } } : {})));
  await act(async () => root.render(<LinkPanel url="https://example.feishu.cn/docx/Board1" />));
  await vi.waitFor(() => expect(host.querySelector("img")).not.toBeNull());
  opensInPlace("Board");
});

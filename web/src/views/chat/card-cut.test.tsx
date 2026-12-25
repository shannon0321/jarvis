// @vitest-environment jsdom
// A card that is folded away while another stands before it (hidden, without a size) is not "cut off below": the line that says so would be there
// for a frame as it opens, and the box with it a line too high.
import { act, useRef } from "react";
import { createRoot } from "react-dom/client";
import { afterEach, expect, it, vi } from "vitest";
import { useCardCut } from "./card-cut";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
afterEach(() => { vi.unstubAllGlobals(); vi.restoreAllMocks(); });

it("looks at a folded card only once it is opened, with the height its row has then", () => {
  let opened = false, tell: (entries: object[]) => void = () => {};
  const margins: string[] = [];
  vi.stubGlobal("IntersectionObserver", class { constructor(told: typeof tell, { rootMargin }: { rootMargin: string }) { tell = told; margins.push(rootMargin); } observe() {} disconnect() {} });
  vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(() => opened ? 44 : 0);
  const said: boolean[] = [];
  function Card() {
    const end = useRef<HTMLDivElement>(null), head = useRef<HTMLDivElement>(null), row = useRef<HTMLDivElement>(null);
    said.push(useCardCut(end, head, row).cut);
    return <div hidden={!opened}><div ref={head} /><div ref={end} data-end /><div ref={row} /></div>;
  }
  const host = document.createElement("div"), root = createRoot(host);
  act(() => root.render(<Card />));
  const below = (top: number) => act(() => tell([{ target: host.querySelector("[data-end]"), isIntersecting: false, boundingClientRect: { top }, rootBounds: { bottom: opened ? 556 : 0 } }]));
  below(0);
  expect(said.at(-1)).toBe(false);
  opened = true;
  act(() => root.render(<Card />));
  below(700);
  expect(margins).toEqual(["0px 0px -0px 0px", "0px 0px -44px 0px"]);
  expect(said.at(-1)).toBe(false);
  below(700);
  expect(said.at(-1)).toBe(true);
  act(() => root.unmount());
});

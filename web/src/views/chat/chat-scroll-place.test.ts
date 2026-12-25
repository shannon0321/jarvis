// @vitest-environment jsdom
import { afterEach, expect, it } from "vitest";
import { locatePlace, readingPlace } from "./chat-scroll-place";

/** Builds nested boxes whose places come from `data-box="top,height"`, in the scroller's own coordinates. */
function scroller(html: string): HTMLElement {
  const el = document.createElement("div");
  el.innerHTML = html;
  document.body.replaceChildren(el);
  const box = (node: Element) => {
    const [top, height] = (node.getAttribute("data-box") ?? "0,0").split(",").map(Number);
    return node === el ? new DOMRect(0, 0, 800, 600) : new DOMRect(0, top - el.scrollTop, 800, height);
  };
  for (const node of [el, ...el.querySelectorAll("*")]) node.getBoundingClientRect = () => box(node);
  return el;
}
afterEach(() => document.body.replaceChildren());

const TALL = `
  <div data-line="first"><section data-box="0,100"></section></div>
  <div data-line="long"><section data-box="100,5000">
    <div id="work" data-box="100,1000"></div>
    <div id="answer" data-box="1100,4000"><p id="read" data-box="1100,500"></p><p id="next" data-box="1600,500"></p></div>
  </section></div>
  <div data-line="last"><section data-box="5100,100"></section></div>`;

it("takes the first line that starts in view", () => {
  const el = scroller(TALL);
  el.scrollTop = 0;
  expect(readingPlace(el)).toMatchObject({ line: "first", offset: 0, lineOffset: 0, reading: true });
});

it("holds the paragraph being read inside a tall exchange, not the exchange's far-off top", () => {
  const el = scroller(TALL);
  el.scrollTop = 1400;
  const place = readingPlace(el);
  expect(place).toMatchObject({ line: "long", offset: -300, lineOffset: -1300 });
  expect(place.node).toBe(el.querySelector("#read"));
});

it("takes no row that is out of view: none is drawn there yet", () => {
  const el = scroller('<div data-line="far"><section data-box="4000,100"></section></div>');
  expect(readingPlace(el)).toEqual({ kind: "row", offset: 0, lineOffset: 0, reading: true });
});

it("finds the place by its line once the element was replaced", () => {
  const el = scroller(TALL);
  el.scrollTop = 1400;
  const place = readingPlace(el);
  el.querySelector("#read")!.remove();
  expect(locatePlace(el, place)).toEqual({ node: el.querySelector('[data-line="long"] > section'), offset: -1300 });
});

it("has no place once the work being read was folded away with it", () => {
  const el = scroller(TALL);
  el.scrollTop = 1400;
  const place = readingPlace(el);
  el.querySelector("#read")!.remove();
  el.querySelector('[data-line="long"] > section')!.setAttribute("data-box", "100,200");
  expect(locatePlace(el, place)).toBeUndefined();
});

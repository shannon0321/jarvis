// @vitest-environment jsdom
import { afterEach, describe, expect, it } from "vitest";
import { leaveAt, leftAt, locatePlace, readingPlace, type RowPlace } from "./chat-scroll-place";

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
afterEach(() => { document.body.replaceChildren(); sessionStorage.clear(); });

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

describe("a place come back to after a reload", () => {
  /** An exchange: a message, a stretch of work with its steps opened or not, and the reply under it. */
  const exchange = (opened: boolean) => {
    const work = opened ? 1030 : 30, steps = '<div data-items="call#0 result#0" data-box="530,500"></div>';
    return scroller(`<div data-line="seg"><section data-box="0,${work + 2100}">
      <div data-items="in#0" data-box="0,100"></div>
      <div data-group-id="work-7.0" data-box="100,${work}">${opened ? steps : ""}</div>
      <div data-items="out#0" data-box="${work + 100},2000"><p id="read" data-box="${work + 700},400"></p></div>
    </section></div>`);
  };
  /** Left at `top` with the work opened, and found again where it is folded. */
  const reopened = (top: number) => {
    const before = exchange(true);
    before.scrollTop = top;
    leaveAt("s", readingPlace(before));
    const after = exchange(false);
    return { after, at: locatePlace(after, leftAt("s") as RowPlace) };
  };

  it("has the words that were read where they were, with the work over them folded again", () => {
    const { after, at } = reopened(1750); // 20 px into the paragraph
    expect(at).toEqual({ node: after.querySelector('[data-items="out#0"]'), offset: -620 });
  });

  it("has the work whose steps were read, folded, at the top of the view", () => {
    const { after, at } = reopened(600);
    expect(at).toEqual({ node: after.querySelector("[data-group-id]"), offset: 0 });
  });

  it("ignores empty part names and rejects empty kept ids", () => {
    const el = scroller('<div data-line="seg"><section data-box="0,200"><div data-items="" data-box="0,200"><p data-box="0,200"></p></div></section></div>');
    expect(readingPlace(el).part).toBeUndefined();
    sessionStorage.setItem("persona.chatPlace.bad1", JSON.stringify({ line: "", offset: 0 }));
    sessionStorage.setItem("persona.chatPlace.bad2", JSON.stringify({ line: "seg", offset: 0, part: { name: "", offset: 0 } }));
    expect(leftAt("bad1")).toEqual({ kind: "end" });
    expect(leftAt("bad2")).toEqual({ kind: "end" });
  });
});

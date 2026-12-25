// @vitest-environment jsdom
import { expect, it } from "vitest";
import { bringIntoView } from "./chat-line-element";

const TOP = 100, VIEW = 700, FADE = 60, AT = 3000;

/** A message `height` px tall, 3,000 px into a chat whose lowest 60 px lie under a fade, as the browser places them. */
function land(height: number) {
  const scroller = document.createElement("div"), el = document.createElement("p");
  scroller.getBoundingClientRect = () => new DOMRect(0, TOP, 400, VIEW);
  el.getBoundingClientRect = () => new DOMRect(0, TOP + AT - scroller.scrollTop, 400, height);
  el.scrollIntoView = () => { scroller.scrollTop = AT + height / 2 - (VIEW - FADE) / 2; };
  bringIntoView(scroller, el);
  return el.getBoundingClientRect().top - TOP;
}

it("puts a short message in the middle of what is clear", () => {
  expect(land(40)).toBe(300);
});

it.each([["nearly as tall as the view", 690], ["taller than it", 1500]])("never cuts the first line of one %s", (_, height) => {
  expect(land(height)).toBe(20);
});

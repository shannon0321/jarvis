// @vitest-environment jsdom
// The key bar's caps: 44 px high on touch and no wider (what shows without scrolling stays in sight), their ring drawn
// inside them (the row scrolls sideways and would cut one drawn outside), and an armed key's ring in ink, which its own
// accent would hide.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it, vi } from "vitest";
import { KeyBar, type KeyFeed } from "./KeyBar";

const feed = {} as KeyFeed; // drawn only

function caps() {
  const host = document.createElement("div");
  host.innerHTML = renderToStaticMarkup(<KeyBar feed={feed} v={{ control: "active", mods: { ctrl: "locked", alt: "once", shift: "off" }, selection: true }} onEditShortcuts={() => {}} />);
  return [...host.querySelectorAll("button")];
}

const INK_RING = "[--focus-ring-color:var(--ink)]";

it("gives every key a touch-high cap with its ring inside, as wide as before", () => {
  const keys = caps();
  expect(keys).toHaveLength(15);
  for (const key of keys) {
    for (const name of ["focus-ring-inset", "pointer-coarse:h-11", "min-w-8"]) expect(key.classList).toContain(name);
    expect(key.className).not.toContain("pointer-coarse:min-w");
  }
});

it("rings an armed key in ink, the others in the accent", () => {
  const armed = caps().filter((key) => key.getAttribute("aria-pressed") === "true");
  expect(armed.map((key) => key.getAttribute("aria-label"))).toEqual(["Control", "Option"]);
  for (const key of armed) expect(key.classList).toContain(INK_RING);
  for (const key of caps().filter((key) => key.getAttribute("aria-pressed") !== "true")) expect(key.classList).not.toContain(INK_RING);
});

it("brings a focused key whole into the sideways row", () => {
  (globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
  const went: [Element, ScrollIntoViewOptions][] = [];
  Element.prototype.scrollIntoView = vi.fn(function (this: Element, to?: boolean | ScrollIntoViewOptions) { went.push([this, to as ScrollIntoViewOptions]); });
  const host = document.body.appendChild(document.createElement("div"));
  const root = createRoot(host);
  act(() => root.render(<KeyBar feed={feed} v={{ control: "active", mods: { ctrl: "off", alt: "off", shift: "off" }, selection: true }} onEditShortcuts={() => {}} />));
  const [ctrl, , , ctrlC] = host.querySelectorAll("button");
  act(() => ctrlC.focus());
  act(() => ctrl.focus());
  expect(went).toEqual([[ctrlC, { block: "nearest", inline: "nearest" }], [ctrl, { block: "nearest", inline: "nearest" }]]);
  act(() => root.unmount());
  host.remove();
});

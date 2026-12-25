// @vitest-environment jsdom
// A page turns once the browser has the old one's picture: until then the old page is what is drawn. The browser's
// transition is a stand-in whose picture is taken by hand.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { onOverlayEntry, openOverlay, useCloseOnBack } from "../lib/back-close";
import { useOpenTurn, usePageTurn } from "./page-turn";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
const reduced = vi.hoisted(() => ({ on: false }));
let host: HTMLDivElement, root: Root;
let pictures: (() => void)[], stopped: number;
beforeEach(() => {
  reduced.on = false;
  pictures = [];
  stopped = 0;
  vi.stubGlobal("matchMedia", (q: string) => ({ matches: q.includes("reduced-motion") && reduced.on, media: q, addEventListener() {}, removeEventListener() {} }));
  Element.prototype.animate = (() => ({ finished: new Promise(() => {}), cancel() {} })) as unknown as Element["animate"];
  Object.assign(document, { startViewTransition: (update: () => void) => { let over!: () => void; const finished = new Promise<void>((done) => { over = done; }); pictures.push(() => { update(); over(); }); return { finished, ready: finished, skipTransition: () => { stopped++; } }; } });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  delete (Element.prototype as Partial<Element>).animate;
  delete (document as Partial<Document>).startViewTransition;
  vi.unstubAllGlobals();
});

function Page({ on = true, n }: { on?: boolean; n: number }) {
  return <p>{usePageTurn(on, n, (from, to) => from === to ? undefined : to > from ? "on" : "back")}</p>;
}
const show = (n: number, on?: boolean) => act(async () => root.render(<Page n={n} on={on} />));
const picture = () => act(async () => pictures.shift()!());
const way = () => document.documentElement.dataset.turn;

it("draws the old page until its picture is taken, then the new one, on or back", async () => {
  await show(1);
  await show(2);
  expect([host.textContent, way()]).toEqual(["1", "on"]);
  await picture();
  expect([host.textContent, way()]).toEqual(["2", undefined]);
  await show(1);
  expect([host.textContent, way()]).toEqual(["2", "back"]);
  await picture();
  expect(host.textContent).toBe("1");
});

it("what changes again while it waits comes with it, in the one turn", async () => {
  await show(1);
  await show(2);
  await show(3);
  expect([host.textContent, pictures.length]).toEqual(["1", 1]);
  await picture();
  expect([host.textContent, pictures.length]).toEqual(["3", 0]);
});

it("a finger ends the turn it finds, and no other", async () => {
  const finger = () => dispatchEvent(new Event("pointerdown"));
  await show(1);
  finger();
  await show(2);
  finger();
  expect(stopped).toBe(1);
  await picture();
  finger();
  expect(stopped).toBe(1);
});

it("two that change together turn as one", async () => {
  const Two = ({ open }: { open: boolean }) => <>{String(useOpenTurn(true, open))}{String(useOpenTurn(true, !open))}</>;
  await act(async () => root.render(<Two open={false} />));
  await act(async () => root.render(<Two open />));
  expect([host.textContent, pictures.length]).toEqual(["falsetrue", 1]);
  await picture();
  expect(host.textContent).toBe("truefalse");
});

it("changes at once on a wide window, with reduced motion, and where the browser cannot turn it", async () => {
  await show(1, false);
  await show(2, false);
  expect(host.textContent).toBe("2");
  reduced.on = true;
  await show(3);
  expect(host.textContent).toBe("3");
  reduced.on = false;
  delete (document as Partial<Document>).startViewTransition;
  await show(4);
  expect([host.textContent, pictures.length]).toEqual(["4", 0]);
});

it("stays still when the browser has moved the page itself, and turns for a Back a button asked for", async () => {
  await show(2);
  const popped = (hasUAVisualTransition?: boolean) => dispatchEvent(Object.assign(new PopStateEvent("popstate"), { hasUAVisualTransition }));
  await act(async () => { popped(true); root.render(<Page n={1} />); });
  expect([host.textContent, pictures.length]).toEqual(["1", 0]);
  await act(() => new Promise((r) => setTimeout(r))); // it says so for that one change
  await show(2);
  await picture();
  await act(async () => { popped(false); root.render(<Page n={1} />); });
  expect([host.textContent, pictures.length]).toEqual(["2", 1]);
  await picture();
});

it("a page that comes a moment later still takes over the entry of what closed for it", async () => {
  const Panel = ({ open }: { open: boolean }) => <Held open={useOpenTurn(true, open)} />;
  const entries = history.length;
  await act(async () => root.render(<Panel open={false} />));
  const closeMenu = openOverlay(() => {});
  expect(history.length).toBe(entries + 1);
  await act(async () => { closeMenu(); root.render(<Panel open />); });
  await act(() => new Promise((r) => setTimeout(r, 30)));
  await picture();
  await act(() => new Promise((r) => setTimeout(r, 30)));
  expect([host.textContent, history.length, onOverlayEntry()]).toEqual(["open", entries + 1, true]);
});
function Held({ open }: { open: boolean }) {
  useCloseOnBack(open, () => {});
  return open ? "open" : null;
}

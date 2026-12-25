// @vitest-environment jsdom
// The first words of a conversation come together with the cards that stand between them, whose code is loaded as they are drawn: one
// that came after them would push the words away from the eye. They wait for it once, and not for long.
import { act, createRef, Suspense, type ComponentProps, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { lazyPage } from "../../lib/lazy-page";
import { ChatTimeline } from "./ChatTimeline";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

type Props = ComponentProps<typeof ChatTimeline>;
let host: HTMLDivElement, root: Root;
/** A card whose code comes when the test says so. */
function lateCard() {
  let come!: () => void;
  const Card = lazyPage(() => new Promise<() => ReactNode>((done) => { come = () => done(() => <p data-card />); }));
  return { card: <Suspense fallback={null}><Card /></Suspense>, come: () => act(async () => come()) };
}
const draw = (children: ReactNode, partial = false) => act(async () => {
  const scroller = scroll.scroller as { current: HTMLDivElement | null };
  root.render(<ChatTimeline mid="mac" sid="s" partial={partial} scroll={{ ...scroll, scrollRef: (el: HTMLDivElement | null) => { scroller.current = el; } }} actions={{} as Props["actions"]} jumpInDock={false}
    search={{ landing: false, picked: false, search: { open: false }, backToOrigin: () => {}, railSource: { ticks: [] }, navigationScope: "" } as unknown as Props["search"]}>{children}</ChatTimeline>);
});
let scroll: Props["scroll"];
const seen = () => !host.querySelector("[data-chat-content]")!.classList.contains("invisible");
const words = <div data-line="1">words</div>;

beforeEach(() => {
  vi.useFakeTimers();
  scroll = { onScroll: () => {}, viewport: { scroller: null } as unknown as Props["scroll"]["viewport"], scroller: createRef<HTMLDivElement>(), landRow: () => {}, scrollEl: null, away: false, newSince: false, toEnd: () => {} } as unknown as Props["scroll"];
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

it("shows words at once that nothing stands between", async () => {
  await draw(null);
  expect(seen()).toBe(true); // what says that it is loading, or that it is empty
  await draw(words);
  expect(seen()).toBe(true);
});

it("shows the first words together with the card between them", async () => {
  const { card, come } = lateCard();
  await draw(<>{words}{card}</>);
  expect(seen()).toBe(false);
  await come();
  expect(seen()).toBe(true);
  expect(host.querySelector("[data-card]")).not.toBeNull();
});

it("waits a quarter of a second at most", async () => {
  await draw(<>{words}{lateCard().card}</>);
  await act(async () => { await vi.advanceTimersByTimeAsync(240); });
  expect(seen()).toBe(false);
  await act(async () => { await vi.advanceTimersByTimeAsync(20); });
  expect(seen()).toBe(true);
});

it("waits for the other half of the conversation, and for the code of what that brings", async () => {
  const { card, come } = lateCard();
  await draw(words, true);
  expect(seen()).toBe(false);
  await draw(<>{words}{card}</>);
  expect(seen()).toBe(false);
  await come();
  expect(seen()).toBe(true);
});

it("shows them in the frame the other half comes in, where nothing else is missing", async () => {
  await draw(words, true);
  await draw(<>{words}{words}</>);
  expect(seen()).toBe(true);
});

it("hides nothing that was seen: a card that is new in a running conversation comes when it comes", async () => {
  await draw(words);
  await draw(<>{words}{lateCard().card}</>);
  expect(seen()).toBe(true);
});

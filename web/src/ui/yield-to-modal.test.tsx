// @vitest-environment jsdom
// What floats over the page gives way once a dialog or the palette over it has the focus: the cards here, the menus in
// Menu.interactions.test.tsx.
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, onTestFinished, vi } from "vitest";
import { PlanPill } from "../views/chat/PlanCard";
import { TurnUsage } from "../views/chat/TurnUsage";
import { OptionsPopover } from "../views/session/terminal/TerminalOptions";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
vi.mock("../lib/turn-cost", async (load) => ({ ...(await load<typeof import("../lib/turn-cost")>()), usePrices: () => ({ ready: true, price: () => ({ input: 4, output: 20 }) }) }));

const usage = JSON.stringify({ entries: [{ model: "m", in: 1200, out: 300 }] });
it.each<[string, (close: () => void) => React.ReactNode, string]>([
  ["the plan", () => <PlanPill todos={[{ content: "Build", status: "in_progress" }]} />, "[data-plan-flyout=pinned]"],
  ["what a reply used", () => <TurnUsage usage={usage} />, "[data-usage-card=pinned]"],
  ["the terminal's options", (close) => <OptionsPopover anchor={document.body} label="Options" onClose={close}>Size</OptionsPopover>, "[role=dialog]:not([aria-modal])"],
])("%s closes as soon as a dialog over it has the focus, and not before", (_, card, shown) => {
  vi.stubGlobal("matchMedia", (media: string) => ({ matches: false, media, addEventListener() {}, removeEventListener() {} }));
  const host = document.body.appendChild(document.createElement("div")), root = createRoot(host), close = vi.fn();
  const field = document.body.appendChild(document.createElement("input"));
  const modal = document.body.appendChild(Object.assign(document.createElement("div"), { tabIndex: -1 }));
  modal.setAttribute("aria-modal", "true");
  onTestFinished(() => { act(() => root.unmount()); host.remove(); field.remove(); modal.remove(); vi.unstubAllGlobals(); });
  act(() => root.render(card(close)));
  act(() => host.querySelector("button")?.click());
  const open = () => document.querySelector(shown) !== null && !close.mock.calls.length;
  expect(open()).toBe(true);
  act(() => field.focus());
  expect(open()).toBe(true);
  act(() => modal.focus());
  expect(open()).toBe(false);
});

// @vitest-environment jsdom
import { act, useState } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { Disclosure, DisclosurePanel, DisclosureTrigger } from "./Disclosure";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  vi.useFakeTimers();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.useRealTimers();
});

const trigger = () => host.querySelector("button")!;
const panel = () => document.getElementById(trigger().getAttribute("aria-controls")!)!;
const settle = () => act(() => vi.advanceTimersByTime(1000));

describe("Disclosure", () => {
  it("opens and closes by itself, and holds no content while closed", () => {
    act(() => root.render(
      <Disclosure className="disc-root">
        <DisclosureTrigger className="disc-btn">Show details</DisclosureTrigger>
        <DisclosurePanel className="disc-panel"><p>Expanded body</p></DisclosurePanel>
      </Disclosure>,
    ));
    expect(host.querySelector(".disc-root")).not.toBeNull();
    expect(trigger().className).toBe("disc-btn");
    expect(trigger().type).toBe("button");
    expect(trigger().getAttribute("aria-expanded")).toBe("false");
    expect(panel().className).toBe("disc-panel");
    expect(panel().textContent).toBe("");

    act(() => trigger().click());
    settle();
    expect(trigger().getAttribute("aria-expanded")).toBe("true");
    expect(panel().textContent).toBe("Expanded body");
    expect(panel().querySelector("[inert]")).toBeNull();

    act(() => trigger().click());
    expect(trigger().getAttribute("aria-expanded")).toBe("false");
    expect(panel().textContent).toBe("Expanded body"); // it goes down with the height
    settle();
    expect(panel().textContent).toBe("");
  });

  it("asks its owner when the state is held outside", () => {
    const asked = vi.fn();
    function Held() {
      const [open, setOpen] = useState(false);
      return (
        <Disclosure open={open} onOpenChange={(next) => { asked(next); if (next) setOpen(true); }}>
          <DisclosureTrigger>More files</DisclosureTrigger>
          <DisclosurePanel><span>file-a.ts</span></DisclosurePanel>
        </Disclosure>
      );
    }
    act(() => root.render(<Held />));
    act(() => trigger().click());
    settle();
    expect(asked).toHaveBeenLastCalledWith(true);
    expect(panel().textContent).toBe("file-a.ts");
    act(() => trigger().click());
    settle();
    expect(asked).toHaveBeenLastCalledWith(false);
    expect(trigger().getAttribute("aria-expanded")).toBe("true"); // the owner did not agree
  });

  it("keeps what is folded in the page, out of reach, when asked to", () => {
    act(() => root.render(
      <Disclosure>
        <DisclosureTrigger>Timeline</DisclosureTrigger>
        <DisclosurePanel keepMounted>Kept hidden</DisclosurePanel>
      </Disclosure>,
    ));
    expect(panel().textContent).toBe("Kept hidden");
    expect(panel().querySelector("[inert]")?.textContent).toBe("Kept hidden");
    act(() => trigger().click());
    settle();
    expect(panel().querySelector("[inert]")).toBeNull();
  });
});

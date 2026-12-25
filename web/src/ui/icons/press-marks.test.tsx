// @vitest-environment jsdom
// A press is answered on the button it was made on: the copy mark becomes a tick, the refresh arrow goes round and stops at the top.
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { copyText } from "../../lib/clipboard";
import { getToasts, removeToast } from "../../lib/toast";
import { Button, IconButton, Toasts } from "../atoms";
import { Icon } from "../icons";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
let host: HTMLDivElement, root: Root;
const write = vi.fn(async (_text: string) => {});
const render = (children: ReactNode) => act(() => root.render(<>{children}<Toasts /></>));
const press = (el: Element) => act(async () => { el.dispatchEvent(new MouseEvent("click", { bubbles: true })); await Promise.resolve(); });
const said = () => getToasts().map(({ text, tone, unseen }) => ({ text, tone, unseen: Boolean(unseen) }));

beforeEach(() => {
  vi.useFakeTimers();
  write.mockClear().mockResolvedValue(undefined);
  vi.stubGlobal("navigator", { ...navigator, clipboard: { writeText: write } });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(() => {
  act(() => { root.unmount(); getToasts().forEach((x) => removeToast(x.id)); });
  host.remove();
  vi.useRealTimers();
  vi.unstubAllGlobals();
});

describe("a button that copies", () => {
  const ticked = () => host.querySelector('[data-turn="copy-check"]')!.hasAttribute("data-on");

  it("is a tick for a moment, and only a screen reader is told in words", async () => {
    render(<IconButton icon="copy" label="Copy the path" onClick={() => void copyText("/work/app")} />);
    await press(host.querySelector("svg")!);
    expect(write).toHaveBeenCalledWith("/work/app");
    expect(ticked()).toBe(true);
    expect(said()).toEqual([{ text: t("ui-atoms.copied"), tone: "ok", unseen: true }]);
    expect(document.querySelector("[aria-live] .sr-only")!.textContent).toBe(t("ui-atoms.copied"));
    expect(document.querySelector("[data-toast-tone]")).toBeNull();
    // drawn again meanwhile, it stays one; pressed again, its time begins anew
    render(<IconButton icon="copy" label="Copy the path" onClick={() => void copyText("/work/app")} />);
    act(() => { vi.advanceTimersByTime(1000); });
    await press(host.querySelector("button")!);
    act(() => { vi.advanceTimersByTime(1000); });
    expect(ticked()).toBe(true);
    act(() => { vi.advanceTimersByTime(600); });
    expect(ticked()).toBe(false);
  });

  it("leaves it to a toast where the button is gone, has no copy mark, or has words of its own", async () => {
    const seen = (text = t("ui-atoms.copied")) => [{ text, tone: "ok", unseen: false }];
    const drop = () => act(() => getToasts().forEach((x) => removeToast(x.id)));
    render(<Button icon="copy" onClick={() => { void copyText("a"); root.render(<Toasts />); }}>Copy</Button>);
    await press(host.querySelector("button")!);
    expect(host.querySelector("button")).toBeNull();
    expect(said()).toEqual(seen());
    drop();
    render(<button type="button" onClick={() => void copyText("b")}><Icon name="copy" />Copy</button>);
    act(() => { vi.advanceTimersByTime(10_000); });
    await press(host.querySelector("button")!);
    expect(said()).toEqual(seen());
    drop();
    render(<Button icon="copy" onClick={() => void copyText("c", { done: "Copied; paste it over there" })}>Copy</Button>);
    await press(host.querySelector("button")!);
    expect(said()).toEqual(seen("Copied; paste it over there"));
    expect(ticked()).toBe(false);
  });

  it("never ticks what did not get there", async () => {
    write.mockRejectedValue(new Error("denied"));
    document.execCommand = () => false;
    render(<IconButton icon="copy" label="Copy" onClick={() => void copyText("a")} />);
    await press(host.querySelector("button")!);
    expect(ticked()).toBe(false);
    expect(said()).toEqual([{ text: t("ui-atoms.copy_failed"), tone: "error", unseen: false }]);
  });
});

describe("a button that loads again", () => {
  const round = () => host.querySelector(".i-refresh")!.classList.contains("i-round");
  const top = () => act(() => { host.querySelector(".i-refresh")!.dispatchEvent(new Event("animationiteration", { bubbles: true })); });

  it("goes round while what it loads is on its way, takes no second press, and stops at the top", () => {
    const draw = (busy: boolean) => render(<IconButton icon="retry" label="Refresh" busy={busy} />);
    draw(false);
    expect(round()).toBe(false);
    draw(true);
    expect(round()).toBe(true);
    expect(host.querySelector("button")!.disabled).toBe(true);
    expect(host.querySelector("button")!.getAttribute("aria-busy")).toBe("true");
    top();
    expect(round()).toBe(true);
    // it is there: the round it is on is finished first
    draw(false);
    expect(round()).toBe(true);
    expect(host.querySelector("button")!.disabled).toBe(false);
    top();
    expect(round()).toBe(false);
  });

  it("does so in a button with words too, in place of a second mark", () => {
    render(<Button icon="retry" busy>Try again</Button>);
    expect(round()).toBe(true);
    expect(host.querySelectorAll("svg")).toHaveLength(1);
  });
});

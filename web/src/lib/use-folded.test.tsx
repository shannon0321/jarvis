// @vitest-environment jsdom
// A fold is kept per browser and per key, and follows the key a mounted row is given.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { setAllFolded } from "./sidebar-api";
import { useFolded, useFolds } from "./use-folded";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  localStorage.clear();
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

// A mounted row whose key changes (a re-grouping, a renamed space) takes the new key's fold, not the old one's.
function Probe({ k, initial = false, holds = false }: { k: string; initial?: boolean; holds?: boolean }) {
  const [folded, toggle] = useFolded(k, initial, { holds });
  return <button data-k="probe" onClick={toggle}>{folded ? "folded" : "open"}</button>;
}

describe("changing the key", () => {
  const probe = () => host.querySelector<HTMLButtonElement>('[data-k="probe"]')!;

  it("uses the stored fold or the default for each new key and saves changes separately", () => {
    localStorage.setItem("fold:a", "1");
    localStorage.setItem("fold:b", "0");
    act(() => root.render(<Probe k="a" />));
    expect(probe().textContent).toBe("folded");
    act(() => root.render(<Probe k="b" />));
    expect(probe().textContent).toBe("open");
    act(() => probe().click());
    expect(probe().textContent).toBe("folded");
    expect(localStorage.getItem("fold:b")).toBe("1");
    expect(localStorage.getItem("fold:a")).toBe("1");

    act(() => root.render(<Probe k="new" initial={false} />));
    expect(probe().textContent).toBe("open");
    act(() => root.render(<Probe k="other" initial />));
    expect(probe().textContent).toBe("folded");
  });

  it("does not carry the old key's held-open state over", () => {
    localStorage.setItem("fold:a", "1");
    localStorage.setItem("fold:b", "1");
    act(() => root.render(<Probe k="a" holds />));
    expect(probe().textContent).toBe("open");
    act(() => root.render(<Probe k="a" holds={false} />));
    expect(probe().textContent).toBe("open");
    act(() => root.render(<Probe k="b" holds={false} />));
    expect(probe().textContent).toBe("folded");
  });
});

it("folds and unfolds, one and all, while the browser's storage takes nothing more", () => {
  const full = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("full", "QuotaExceededError"); });
  try {
    act(() => root.render(<><Probe k="a" /><Probe k="b" /></>));
    const said = () => [...host.querySelectorAll("[data-k]")].map((el) => el.textContent);
    act(() => host.querySelector<HTMLButtonElement>("[data-k]")!.click());
    expect(said()).toEqual(["folded", "open"]);
    act(() => setAllFolded(true));
    expect(said()).toEqual(["folded", "folded"]);
    act(() => setAllFolded(false));
    expect(said()).toEqual(["open", "open"]);
  } finally {
    full.mockRestore();
  }
});

it("keeps the folds of a list's groups by key, those too that nobody draws, and holds them on the page where nothing can be stored", () => {
  localStorage.setItem("fold:a", "1");
  let folds!: ReturnType<typeof useFolds>;
  const List = () => { folds = useFolds(); return null; };
  const read = () => [folds.folded("a"), folds.folded("b"), folds.folded("b", true)];
  act(() => root.render(<List />));
  expect(read()).toEqual([true, false, true]);
  act(() => folds.fold(["a", "b"], false));
  expect(read()).toEqual([false, false, false]);
  expect([localStorage.getItem("fold:a"), localStorage.getItem("fold:b")]).toEqual(["0", "0"]);
  const full = vi.spyOn(Storage.prototype, "setItem").mockImplementation(() => { throw new DOMException("full", "QuotaExceededError"); });
  act(() => folds.fold(["a"], true));
  full.mockRestore();
  expect([folds.folded("a"), localStorage.getItem("fold:a")]).toEqual([true, "0"]);
  // what another window folds is for the next page, not for the next time this one happens to be drawn
  localStorage.setItem("fold:b", "1");
  act(() => root.render(<List />));
  expect(folds.folded("b")).toBe(false);
});

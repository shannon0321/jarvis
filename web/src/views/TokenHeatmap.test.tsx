// @vitest-environment jsdom
// The usage popover's token heatmap: a year of days from GET /usage/days, a square a day in the neutral step without tokens and
// four orange steps by rank, a legend from less to more; hovering, focusing or tapping a day says its date, total and
// four kinds; the arrow keys move a day or a week; a read that fails says so with Retry, a hub without the route shows
// nothing, and a year without tokens still draws its days and says there are none.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { formatDate, formatNumber, t } from "../i18n";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const TODAY = "2026-11-18"; // a Wednesday
const hub = vi.hoisted(() => ({ calls: [] as string[], answer: "days" as "days" | "quiet" | "older" | "down", days: {} as Record<string, Record<string, number>> }));
vi.mock("../lib/api", async (orig) => {
  const real = await orig<typeof import("../lib/api")>();
  return {
    ...real,
    api: (path: string) => {
      hub.calls.push(path);
      if (hub.answer === "older") return Promise.reject(new real.ApiError(404, "not found", {}));
      if (hub.answer === "down") return Promise.reject(new real.ApiError(502, "bad gateway", {}));
      const days = Array.from({ length: 371 }, (_, i) => {
        const date = new Date(Date.UTC(2026, 10, 18 - 370 + i)).toISOString().slice(0, 10);
        return { date, ...(hub.answer === "quiet" ? {} : hub.days[date]) };
      });
      return Promise.resolve({ usage: { zone: "Asia/Shanghai", stored: true, days } });
    },
  };
});

import { TokenHeatmap } from "./TokenHeatmap";

let root: Root;
let host: HTMLDivElement;

beforeEach(() => {
  hub.calls = [];
  hub.answer = "days";
  hub.days = {
    "2026-11-02": { in: 100 },
    "2026-11-09": { out: 1_000 },
    "2026-11-11": { in: 2_000, out: 3_000, cache_write: 4_000, cache_read: 1_000 },
    "2026-11-16": { in: 1_000, out: 20_000, cache_write: 300_000, cache_read: 4_000_000 },
  };
  host = document.createElement("div");
  document.body.appendChild(host);
  root = createRoot(host);
  // room for the whole year
  vi.stubGlobal("ResizeObserver", class {
    constructor(private cb: ResizeObserverCallback) {}
    observe() {
      this.cb([{ contentRect: { width: 900 } } as ResizeObserverEntry], this as unknown as ResizeObserver);
    }
    disconnect() {}
    unobserve() {}
  });
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

async function show() {
  await act(async () => root.render(<TokenHeatmap />));
  await act(async () => {});
}

const grid = () => host.querySelector<HTMLElement>("[data-heat-grid]")!;
const cell = (date: string) => host.querySelector<HTMLElement>(`[data-day="${date}"]`)!;
const said = () => host.querySelector("[data-heat-said]")?.textContent ?? "";
const tips = () => [...document.querySelectorAll(".ui-tooltip-surface")].filter((el) => !el.closest("[hidden]")).map((el) => el.textContent);
const short = (n: number) => formatNumber(n, { notation: "compact", maximumSignificantDigits: 3 });
const dayName = (date: string) => formatDate(new Date(`${date}T00:00:00Z`), { year: "numeric", month: "short", day: "numeric", weekday: "short", timeZone: "UTC" });
const fire = (el: Element, type: string, init: MouseEventInit & { pointerType?: string } = {}) =>
  act(() => {
    const e = new MouseEvent(type, { bubbles: true, ...init });
    Object.defineProperty(e, "pointerType", { value: init.pointerType ?? "mouse" });
    el.dispatchEvent(e);
  });

describe("TokenHeatmap", () => {
  it("reads a year of days and draws a square for each, neutral without tokens and orange by rank, with a legend", async () => {
    await show();
    expect(hub.calls).toEqual(["/usage/days?days=371"]);
    expect(host.querySelectorAll("[data-day]")).toHaveLength(53 * 7 - 4); // this week's days still to come are left out
    expect(cell(TODAY).dataset.level).toBe("0");
    expect(["2026-11-02", "2026-11-09", "2026-11-11", "2026-11-16"].map((d) => cell(d).dataset.level)).toEqual(["1", "2", "3", "4"]);
    expect(cell("2026-11-16").style.background).toBe("var(--heat-4)");
    expect(cell("2026-11-17").style.background).toBe("var(--heat-0)");
    // Monday on top: today, a Wednesday, is the third square of the last week
    const squares = [...grid().children];
    expect(squares.indexOf(cell(TODAY)) % 7).toBe(2);
    const legend = host.querySelector("[data-heat-legend]")!;
    expect(legend.textContent).toBe(`${t("tokencalendar.less")}${t("tokencalendar.more")}`);
    expect([...legend.querySelectorAll("span")].map((s) => s.style.background)).toEqual([0, 1, 2, 3, 4].map((n) => `var(--heat-${n})`));
    expect(host.querySelector("[data-heat-none]")).toBeNull();
    expect(host.textContent).toContain(t("tokencalendar.title"));
  });

  it("says a hovered day's date, total and four kinds, and nothing once the pointer leaves", async () => {
    await show();
    fire(cell("2026-11-16"), "pointerover");
    expect(said()).toBe(
      `${t("tokencalendar.read_day", { day: dayName("2026-11-16"), tokens: short(4_321_000) })} ` +
        t("tokencalendar.kinds", { input: short(1_000), output: short(20_000), write: short(300_000), read: short(4_000_000) }),
    );
    // the one tooltip, over the square, says the same
    expect(tips()).toEqual([
      t("tokencalendar.day_line", { day: dayName("2026-11-16"), tokens: short(4_321_000) }) +
        t("tokencalendar.kinds", { input: short(1_000), output: short(20_000), write: short(300_000), read: short(4_000_000) }),
    ]);
    // the gap between squares keeps the day
    fire(grid(), "pointerover");
    expect(said()).toContain(dayName("2026-11-16"));
    fire(grid(), "pointerout", { relatedTarget: document.body });
    expect(said()).toBe("");
    expect(tips()).toEqual([]);
  });

  it("moves with the arrow keys from today, a day up and down and a week sideways, and Escape lets go", async () => {
    await show();
    act(() => grid().focus());
    expect(said()).toContain(dayName(TODAY));
    act(() => void grid().dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowLeft", bubbles: true })));
    expect(said()).toContain(dayName("2026-11-11"));
    expect(said()).toContain(t("tokencalendar.kinds", { input: short(2_000), output: short(3_000), write: short(4_000), read: short(1_000) }));
    act(() => void grid().dispatchEvent(new KeyboardEvent("keydown", { key: "ArrowUp", bubbles: true })));
    expect(said()).toContain(dayName("2026-11-10"));
    act(() => void grid().dispatchEvent(new KeyboardEvent("keydown", { key: "Escape", bubbles: true })));
    expect(said()).toBe("");
  });

  it("keeps a tapped day after the finger lifts, until a tap elsewhere", async () => {
    await show();
    fire(cell("2026-11-09"), "pointerover", { pointerType: "touch" });
    fire(grid(), "pointerout", { pointerType: "touch", relatedTarget: document.body });
    expect(said()).toContain(dayName("2026-11-09"));
    fire(document.body, "pointerdown", { pointerType: "touch" });
    expect(said()).toBe("");
  });

  it("draws a year without tokens in the neutral step and says there are none", async () => {
    hub.answer = "quiet";
    await show();
    expect(new Set([...host.querySelectorAll<HTMLElement>("[data-day]")].map((c) => c.dataset.level))).toEqual(new Set(["0"]));
    expect(host.querySelector("[data-heat-none]")?.textContent).toBe(t("tokencalendar.none"));
  });

  it("says a failed read with Retry, which reads again", async () => {
    hub.answer = "down";
    await show();
    expect(host.querySelector("[data-heat-grid]")).toBeNull();
    expect(host.textContent).toContain(t("tokencalendar.read_failed"));
    hub.answer = "days";
    await act(async () => host.querySelector<HTMLButtonElement>("[role=alert] button")!.click());
    await act(async () => {});
    expect(hub.calls).toHaveLength(2);
    expect(cell("2026-11-16").dataset.level).toBe("4");
  });

  it("shows nothing on a hub without the route", async () => {
    hub.answer = "older";
    await show();
    expect(host.innerHTML).toBe("");
  });
});

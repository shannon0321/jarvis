// @vitest-environment jsdom
import { renderToStaticMarkup } from "react-dom/server";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import { loadPages } from "../../lib/lazy-page";
import { arrangeOverview } from "../../lib/overview-cards";
import type { UIPlace } from "../../lib/extension-ui";
import { ExtensionNavPage } from "./ExtensionNavigation";
import { MachineExtensionSections, OverviewCards } from "./ExtensionSlots";
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { t } from "../../i18n";
import { OverviewBody } from "../OverviewBody";
import { isolateBlock } from "../../test-support/shared-suite";
import { parse } from "../../lib/router";

const swapped = await vi.hoisted(async () => (await import("../../test-support/shared-suite")).swappedModules());
type Place = { extension: string; id: string; title?: string; extension_name?: string; placement?: string; opens?: string };
const data = vi.hoisted(() => ({ place: undefined as Place | undefined, slots: {} as Record<string, Place[]> }));
const seen = vi.hoisted(() => [] as Array<Record<string, unknown>>);
type PlaceOverview = { extension: string; id: string; title: string; placement: string; opens?: string };
const dataOverview = vi.hoisted(() => ({ cards: [] as PlaceOverview[], drawn: [] as string[], known: true }));
vi.mock("../../lib/extension-slots", () => swapped.mock("../../lib/extension-slots", {}, ["useExtensionPlace","useExtensionSlot","useExtensionPlacesKnown"]));
vi.mock("../settings/ExtensionView", () => swapped.mock("../settings/ExtensionView", {}, ["ExtensionUI"]));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

describe("basics", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/extension-slots", await (() => ({ useExtensionPlace: () => data.place, useExtensionSlot: (slot: string) => data.slots[slot] ?? [] }))());
  });

  beforeAll(async () => {
    swapped.current.set("../settings/ExtensionView", await (() => ({
      ExtensionUI: ({ extension, ui, compact, remember }: Record<string, unknown>) => {
        if (compact) seen.push({ extension, ui, compact, remember });
        return null;
      },
    }))());
  });

  // the hub's cards with nothing arranged: the hub's order
  const row = () => <OverviewCards cards={arrangeOverview((data.slots.overview_card ?? []) as UIPlace[], [])} />;

  /** The page's top bar: its title, then the extension's name unless that only says the title again (#3115). */
  function header(place: typeof data.place) {
    data.place = place;
    const html = renderToStaticMarkup(<ExtensionNavPage extension="example" ui="usage" />);
    return html.slice(html.indexOf("<header"), html.indexOf("</header>"));
  }

  const count = (html: string, text: string) => html.split(text).length - 1;

  // the code views and the extension page are their own chunks (lib/lazy-page.ts, #1794): in before anything is drawn
  beforeAll(() => loadPages(), 60_000);

  describe("extension page top bar (#3115)", () => {
    it("shows distinct names after the title and suppresses duplicates regardless of case and spaces", () => {
      expect(count(header({ extension: "example", id: "usage", title: "示例", extension_name: "示例" }), "示例")).toBe(1);
      // the same apart from case and spaces around it
      expect(count(header({ extension: "example", id: "usage", title: "Usage", extension_name: " usage " }).toLowerCase(), "usage")).toBe(1);
      const html = header({ extension: "example", id: "usage", title: "Token 用量", extension_name: "模型用量" });
      expect(html).toContain("Token 用量");
      expect(html).toContain("模型用量");
    });
  });

  /** What a card or a section writes beside its title as its extension's name. */
  const names = (html: string) => [...html.matchAll(/<span data-extension-name[^>]*>(?:<svg[\s\S]*?<\/svg>)?(?:<span[^>]*>)?([^<]*)/g)].map((m) => m[1]);

  describe("the extension's name beside a title (#10940)", () => {
    it("keeps overview cards level and labels only distinct extension names (#11093, #11109)", () => {
      data.slots = {
        overview_card: [
          { extension: "markets", id: "card", title: "行情", extension_name: "行情", placement: "overview_card", opens: "watchlist" },
          { extension: "example", id: "today", title: "Token 用量", extension_name: "模型用量", placement: "overview_card" },
          { extension: "plain", id: "card", title: "Plain", placement: "overview_card" },
          { extension: "empty", id: "card", title: "Empty", extension_name: "", placement: "overview_card" },
        ],
      };
      const html = renderToStaticMarkup(row());
      expect(count(html, "data-extension-card=")).toBe(4);
      expect(names(html)).toEqual(["模型用量"]);
      expect(count(html, "行情")).toBe(1);
      const grid = html.match(/<div class="([^"]*)"/)![1]!.split(" ");
      expect(grid).toContain("grid");
      expect(grid).not.toContain("items-start");
    });

    it("asks for each Overview card's last view and marks its heading while that is on screen (#11091)", () => {
      data.slots = { overview_card: [{ extension: "a", id: "card", title: "A", placement: "overview_card" }] };
      seen.length = 0;
      const html = renderToStaticMarkup(row());
      expect(seen).toEqual([{ extension: "a", ui: "card", compact: true, remember: true }]);
      // the mark is in the card's heading, drawn only while the card holds a kept view (a CSS :has on the card)
      const mark = html.match(/<span[^>]*data-card-updating[^>]*>/)![0];
      expect(mark).toContain("hidden");
      expect(mark).toContain("group-has-[[data-kept-view]]/card:inline-flex");
      expect(mark).toContain('aria-hidden="true"');
      expect(html).toMatch(/data-extension-card="a\/card"[^>]*class="group\/card /);
    });

    it("names a machine section's extension only when its title does not", () => {
      data.slots = {
        machine_section: [
          { extension: "disks", id: "section", title: "Disks", extension_name: " disks ", placement: "machine_section" },
          { extension: "example", id: "gpu", title: "GPU", extension_name: "Example monitor", placement: "machine_section" },
        ],
      };
      const html = renderToStaticMarkup(<MachineExtensionSections mid="mac" heading={(title, right) => <h2>{title}{right}</h2>} />);
      expect(count(html, "data-extension-section=")).toBe(2);
      expect(names(html)).toEqual(["Example monitor"]);
    });
  });
});

// /overview draws the extensions' cards alone, and without any is Main. It clips a tall card only if it links to a page.
describe("overview", () => {
  isolateBlock({ swapped });

  beforeAll(async () => {
    swapped.current.set("../../lib/extension-slots", await (() => ({ useExtensionPlace: () => undefined, useExtensionPlacesKnown: () => dataOverview.known, useExtensionSlot: (slot: string) => (slot === "overview_card" ? dataOverview.cards : []) }))());
  });

  beforeAll(async () => {
    swapped.current.set("../settings/ExtensionView", await (() => ({
      ExtensionUI: ({ extension }: { extension: string }) => {
        dataOverview.drawn.push(extension);
        return <p data-drawn={extension} />;
      },
    }))());
  });

  let host: HTMLDivElement;

  let root: Root;

  const mount = async () => {
    host = document.createElement("div");
    document.body.append(host);
    root = createRoot(host);
    await act(async () => root.render(<OverviewBody />));
    await act(async () => { await vi.dynamicImportSettled(); });
  };

  const unmount = () => {
    act(() => root.unmount());
    host.remove();
  };

  const cards = () => host.querySelectorAll("[data-extension-card]").length;

  beforeEach(() => {
    localStorage.clear();
    history.replaceState(null, "", "/overview");
    dataOverview.known = true;
    dataOverview.cards = [
      { extension: "long", id: "card", title: "Long", placement: "overview_card", opens: "page" },
      { extension: "short", id: "card", title: "Short", placement: "overview_card", opens: "page" },
      { extension: "nopage", id: "card", title: "No page", placement: "overview_card" },
    ];
    dataOverview.drawn = [];
  });

  afterEach(() => {
    unmount();
    vi.restoreAllMocks();
    vi.unstubAllGlobals();
  });

  it("draws the cards and nothing else, and stays on /overview", async () => {
    await mount();
    expect(cards()).toBe(3);
    expect(host.querySelector("h1")?.textContent).toBe(t("app.title_home"));
    expect(new Set(dataOverview.drawn)).toEqual(new Set(["long", "short", "nopage"]));
    expect(location.pathname).toBe("/overview");
  });

  it("without cards waits until that is known, then goes to Main", async () => {
    dataOverview.cards = [];
    dataOverview.known = false;
    await mount();
    expect(location.pathname).toBe("/overview");
    dataOverview.known = true;
    await act(async () => root.render(<OverviewBody />));
    expect(parse(location.pathname)).toEqual({ name: "persona" });
    expect(host.querySelector("[data-overview-cards]")).toBeNull();
  });

  const card = (extension: string) => host.querySelector<HTMLElement>(`[data-extension-card="${extension}/card"]`)!;

  const cut = (extension: string) => card(extension).querySelector("[data-card-view]")!.hasAttribute("data-cut");

  const seeAll = (extension: string) => card(extension).querySelector<HTMLAnchorElement>("[data-card-see-all]");

  it("clips only overflowing cards with a destination and follows changes in height", async () => {
    const limit = 300;
    const heights: Record<string, number> = { long: 520, short: limit, nopage: 520 };
    const resize: Array<() => void> = [];
    // jsdom lays nothing out: the view is as tall as the test says, and its box as tall as the limit lets it be
    const of = (el: HTMLElement) => el.closest<HTMLElement>("[data-extension-card]")?.dataset.extensionCard?.split("/")[0] ?? "";
    vi.spyOn(HTMLElement.prototype, "offsetHeight", "get").mockImplementation(function (this: HTMLElement) { return heights[of(this)] ?? 0; });
    vi.spyOn(HTMLElement.prototype, "clientHeight", "get").mockImplementation(function (this: HTMLElement) {
      const h = heights[of(this)] ?? 0;
      return this.className.includes("max-h-") ? Math.min(h, limit) : h;
    });
    vi.stubGlobal("ResizeObserver", class { constructor(private fn: () => void) { resize.push(this.fn); } observe() {} unobserve() {} disconnect() {} });
    await mount();

    expect(cut("long")).toBe(true);
    const view = card("long").querySelector("[data-card-view]")!;
    expect(view.className).toContain("max-h-");
    expect(view.className).toContain("overflow-hidden");
    expect(view.className).toContain("mask-image");
    expect(seeAll("long")?.textContent).toBe(t("extensions-extensionslots.card_see_all"));
    expect(seeAll("long")?.getAttribute("href")).toBe("/extension/long/page");
    // at the card's foot, whatever height its row gives the card
    expect(seeAll("long")?.className).toContain("mt-auto");

    expect(cut("short")).toBe(false);
    expect(seeAll("short")).toBeNull();
    expect(card("short").querySelector("[data-card-view]")!.className).not.toContain("mask-image");

    expect(cut("nopage")).toBe(false);
    expect(seeAll("nopage")).toBeNull();
    expect(card("nopage").querySelector("[data-card-view]")!.className).not.toContain("max-h-");

    // One pixel of rounding alone must not add a link.
    heights.short = limit + 1;
    await act(async () => resize.forEach((fn) => fn()));
    expect(cut("short")).toBe(false);
    expect(seeAll("short")).toBeNull();

    heights.short = limit + 2;
    heights.long = 200;
    await act(async () => resize.forEach((fn) => fn()));
    expect(cut("short")).toBe(true);
    expect(seeAll("short")).not.toBeNull();
    expect(cut("long")).toBe(false);
    expect(seeAll("long")).toBeNull();
  });
});

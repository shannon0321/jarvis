// @vitest-environment jsdom
// Which look stands on the page, for every hub it can meet: the butler is the default; whoever chose something keeps it; 团子, the default
// before him, is there to choose where the hub knows it; and a look nobody here knows shows the default, never an empty face. An older
// page on this hub does the same with `persona-mochi`: its default is 团子.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LookCurrent, LookView } from "../../lib/persona";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const hub = vi.hoisted(() => ({ looks: null as unknown, current: null as unknown, sent: [] as unknown[] }));
vi.mock("../../lib/api", async (original) => {
  const real = await original<typeof import("../../lib/api")>();
  return {
    ...real,
    api: async (path: string, init?: { method?: string; json?: { id: string } }) => {
      if (init?.method === "PUT") {
        hub.sent.push(init.json);
        return { id: init.json!.id, effective: init.json!.id };
      }
      if (path === "/personas") return { personas: [] };
      if (!hub.looks) throw new real.ApiError(404, "not found", {});
      return { looks: hub.looks, current: hub.current };
    },
  };
});

import { PersonaAvatar } from "./Persona";
import { PersonaPicker } from "./PersonaPicker";

const builtin = (id: string, name: string): LookView => ({ id, source: "builtin", name, app_icon: id });
const BUTLER = builtin("persona", "管家"), MOCHI = builtin("persona-mochi", "团子");
const MINE: LookView = {
  id: "u-1", source: "hub", name: "我的图", app_icon: "persona", rev: "1", uploaded: true,
  manifest: { format: 1, id: "u-1", name: "我的图", avatar: { sizes: { "128": "a.png" } }, dot: { states: { idle: { file: "i.png" } } } },
};
const never: LookCurrent = { id: null, effective: "persona" };
const chosen = (id: string, effective = id): LookCurrent => ({ id, effective });

let host: HTMLDivElement;
let root: Root;

/** A page opened on a hub with these looks (null: a hub from before /looks) and this choice. */
async function open(looks: LookView[] | null, current: LookCurrent = never) {
  hub.looks = looks;
  hub.current = current;
  hub.sent = [];
  root = createRoot(host);
  await act(async () => root.render(<><div data-face><PersonaAvatar size={32} /></div><PersonaPicker /></>));
}
const face = () => {
  const el = host.querySelector("[data-face]")!;
  return el.querySelector(".butler") ? "butler" : (el.querySelector("img")?.getAttribute("src") ?? "nothing").replace(/^.*personas\//, "");
};
const cards = () => [...host.querySelectorAll('[role="radio"]')].map((card) => `${card.getAttribute("aria-label")}${card.getAttribute("aria-checked") === "true" ? " ✓" : ""}`);

beforeEach(() => {
  localStorage.clear();
  document.head.innerHTML = '<link rel="icon" href="tab-32.png" sizes="32x32" media="(prefers-color-scheme: light)">';
  host = document.createElement("div");
  document.body.append(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
});
const tab = () => document.querySelector('link[rel="icon"]')!.getAttribute("href");

describe("the look on the page", () => {
  it("is the butler for whoever never chose, and for whoever chose the default when it was 团子", async () => {
    await open([BUTLER, MOCHI]);
    expect(face()).toBe("butler");
    expect(cards()).toEqual(["管家，默认形象 ✓", "团子"]);
    await act(async () => root.unmount());
    await open([BUTLER, MOCHI], chosen("persona"));
    expect(face()).toBe("butler");
    expect(hub.sent).toEqual([]);
  });

  it("is 团子 again with one press, in the tab too, and the hub keeps it", async () => {
    await open([BUTLER, MOCHI]);
    await act(async () => host.querySelectorAll<HTMLElement>('[role="radio"]')[1].click());
    expect(hub.sent).toEqual([{ id: "persona-mochi" }]);
    expect(face()).toBe("/mochi.png");
    expect(tab()).toBe("/mochi.png");
    expect(cards()).toEqual(["管家，默认形象", "团子 ✓"]);
    await act(async () => host.querySelectorAll<HTMLElement>('[role="radio"]')[0].click());
    expect([face(), tab()]).toEqual(["butler", "tab-32.png"]);
  });

  it("stays what somebody had chosen before", async () => {
    await open([BUTLER, MOCHI, MINE], chosen("u-1"));
    expect(face()).toMatch(/^u-1\/a\.png/);
    expect(cards()).toEqual(["管家，默认形象", "团子", "我的图 ✓"]);
    expect(hub.sent).toEqual([]);
  });

  it("on a hub from before does not offer 团子, and shows the butler for a choice that hub cannot serve", async () => {
    await open([builtin("persona", "团子")]);
    expect(cards()).toEqual(["管家，默认形象 ✓"]);
    await act(async () => root.unmount());
    await open([builtin("persona", "团子")], chosen("persona-mochi", "persona"));
    expect([face(), tab()]).toEqual(["butler", "tab-32.png"]);
  });

  it("is the default while the hub names one this page does not know", async () => {
    await open([BUTLER, MOCHI], chosen("persona-of-tomorrow", "persona"));
    expect([face(), tab()]).toEqual(["butler", "tab-32.png"]);
    expect(host.textContent).toContain("选中的形象现在不在 hub 上");
  });

  // last: what is chosen there waits to be sent to the next hub that keeps it
  it("on a hub without a list of looks is this browser's own choice", async () => {
    await open(null);
    expect(cards()).toEqual(["管家，默认形象 ✓", "团子"]);
    await act(async () => host.querySelectorAll<HTMLElement>('[role="radio"]')[1].click());
    expect(face()).toBe("/mochi.png");
    expect(hub.sent).toEqual([]);
    expect(localStorage.getItem("persona.persona")).toBe("persona-mochi");
  });
});

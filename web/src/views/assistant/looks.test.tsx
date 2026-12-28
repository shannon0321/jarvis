// @vitest-environment jsdom
// Which look stands on the page, for every hub it can meet: the butler is the default; whoever chose something keeps it; 团子, the default
// before him, and the seven faces beside him are there to choose where the hub lists them; and a look nobody here knows shows the default,
// never an empty face. An older page on this hub does the same with `persona-mochi`: its default is 团子.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { LookCurrent, LookView, PersonaState } from "../../lib/persona";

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

import { loadPages } from "../../lib/lazy-page";
import { choosePersona, PersonaAvatar, shownLook, usePersona } from "./Persona";
import { PersonaPicker } from "./PersonaPicker";

const builtin = (id: string, name: string): LookView => ({ id, source: "builtin", name, app_icon: id });
const BUTLER = builtin("persona", "管家"), MOCHI = builtin("persona-mochi", "团子");
const BOB = builtin("persona-bob", "波波头"), CAP = builtin("persona-cap", "鸭舌帽");
const MINE: LookView = {
  id: "u-1", source: "hub", name: "我的图", app_icon: "persona", rev: "1", uploaded: true,
  manifest: { format: 1, id: "u-1", name: "我的图", avatar: { sizes: { "128": "a.png" } }, dot: { states: { idle: { file: "i.png" } } } },
};
const never: LookCurrent = { id: null, effective: "persona" };
const chosen = (id: string, effective = id): LookCurrent => ({ id, effective });

let host: HTMLDivElement;
let root: Root;

/** The picker as the Names page holds it, choosing at once. */
function Choice() {
  const look = usePersona();
  return <PersonaPicker value={shownLook(look)} onPick={choosePersona} onUploaded={() => {}} onGone={() => {}} />;
}

/** A page opened on a hub with these looks (null: a hub from before /looks) and this choice. */
async function open(looks: LookView[] | null, current: LookCurrent = never, state?: PersonaState) {
  hub.looks = looks;
  hub.current = current;
  hub.sent = [];
  root = createRoot(host);
  await act(async () => root.render(<><div data-page><PersonaAvatar size={32} state={state} /></div><Choice /></>));
  // the seven faces are drawn in a chunk of their own
  await act(async () => loadPages());
}
const face = () => {
  const el = host.querySelector("[data-page]")!;
  if (el.querySelector(".butler")) return "butler";
  const drawn = el.querySelector("[data-face]");
  if (drawn) return drawn.getAttribute("data-face") + (drawn.hasAttribute("data-asleep") ? " asleep" : "");
  return (el.querySelector("img")?.getAttribute("src") ?? "nothing").replace(/^.*personas\//, "");
};
const cards = () => [...host.querySelectorAll('[role="radio"]')].map((card) => `${card.getAttribute("aria-label")}${card.getAttribute("aria-checked") === "true" ? " ✓" : ""}`);
const card = (label: string) => host.querySelector<HTMLElement>(`[role="radio"][aria-label="${label}"]`)!;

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
    expect(cards()).toEqual(["管家 ✓", "团子"]);
    await act(async () => root.unmount());
    await open([BUTLER, MOCHI], chosen("persona"));
    expect(face()).toBe("butler");
    expect(hub.sent).toEqual([]);
  });

  it("is 团子 again with one press, in the tab too, and the hub keeps it", async () => {
    await open([BUTLER, MOCHI]);
    await act(async () => card("团子").click());
    expect(hub.sent).toEqual([{ id: "persona-mochi" }]);
    expect(face()).toBe("/mochi.png");
    expect(tab()).toBe("/mochi.png");
    expect(cards()).toEqual(["管家", "团子 ✓"]);
    await act(async () => card("管家").click());
    expect([face(), tab()]).toEqual(["butler", "tab-32.png"]);
  });

  it("offers the seven faces the hub lists, between the butler and 团子, and draws the chosen one on the page", async () => {
    await open([BUTLER, BOB, CAP, MOCHI]);
    expect(cards()).toEqual(["管家 ✓", "波波头", "鸭舌帽", "团子"]);
    await act(async () => card("鸭舌帽").click());
    expect(hub.sent).toEqual([{ id: "persona-cap" }]);
    expect(face()).toBe("persona-cap");
    // the butler's pictures stay the tab's
    expect(tab()).toBe("tab-32.png");
  });

  it("shuts the face's eyes while the assistant is out of reach", async () => {
    await open([BUTLER, BOB, MOCHI], chosen("persona-bob"), "offline");
    expect(face()).toBe("persona-bob asleep");
  });

  it("shows the butler for one of the seven on a hub that does not list it", async () => {
    await open([BUTLER, MOCHI], chosen("persona-bob", "persona"));
    expect(face()).toBe("butler");
    expect(cards()).toEqual(["管家 ✓", "团子"]);
  });

  it("stays what somebody had chosen before", async () => {
    await open([BUTLER, MOCHI, MINE], chosen("u-1"));
    expect(face()).toMatch(/^u-1\/a\.png/);
    expect(cards()).toEqual(["管家", "团子", "我的图 ✓"]);
    expect(hub.sent).toEqual([]);
  });

  it("on a hub from before does not offer 团子, and shows the butler for a choice that hub cannot serve", async () => {
    await open([builtin("persona", "团子")]);
    expect(cards()).toEqual(["管家 ✓"]);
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
    expect(cards()).toEqual(["管家 ✓", "团子"]);
    await act(async () => card("团子").click());
    expect(face()).toBe("/mochi.png");
    expect(hub.sent).toEqual([]);
    expect(localStorage.getItem("persona.persona")).toBe("persona-mochi");
  });
});

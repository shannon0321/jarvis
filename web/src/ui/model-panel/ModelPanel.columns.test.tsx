// @vitest-environment jsdom
// The model panel's three columns on a wide screen (#12315): launchers on the left with their names, the chosen one's
// models in the middle, the thinking levels of the model picked (else the one that runs) on the right, a launcher that
// can't take a pick said once, a footer with the speed only where that model has one, and a pick that keeps it open.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import type { PanelProvider, PanelState } from "../../lib/model-panel";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  // a wide screen with a precise pointer
  g.matchMedia = (q: string) => ({
    matches: q === "(any-pointer: fine)" || q === "(min-width: 768px)",
    media: q,
    addEventListener() {},
    removeEventListener() {},
  });
  Element.prototype.scrollIntoView ??= () => {};
});

const { ModelPanel } = await import("./ModelPanel");
const { panelStoreKey } = await import("./store");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const flush = () =>
  act(async () => {
    for (let i = 0; i < 6; i++) await Promise.resolve();
  });

const LEVELS = ["low", "medium", "high", "xhigh"];
const agy: PanelProvider = { id: "agy", name: "agy", engine: "agy", models: [
  { id: "example-xhigh", name: "Example", family: "example", aliases: ["example-low"], efforts: LEVELS, defaultEffort: "xhigh" },
] };
const claude: PanelProvider = {
  id: "claude",
  name: "claude",
  engine: "claude",
  models: [
    { id: "opus", name: "Opus 5.5", efforts: ["low", "medium", "high"], defaultEffort: "high" },
    { id: "haiku", name: "Haiku 5.5", efforts: [] },
  ],
  unavailable: "Switching from Antigravity CLI to Claude Code needs a new conversation",
};
const codex: PanelProvider = { id: "codex", name: "codex", engine: "codex", models: [{ id: "gpt-5.5", name: "GPT 5.5", efforts: ["low", "medium", "high"], defaultEffort: "medium", fast: true }] };
const state: PanelState = { current: { provider: "agy", model: "example-xhigh" }, recommended: ["agy"] };

let host: HTMLDivElement;
let root: Root;
let anchor: HTMLButtonElement;

beforeEach(() => {
  localStorage.clear();
  anchor = document.createElement("button");
  document.body.append(anchor);
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  anchor.remove();
});

async function open(o: { state?: PanelState; providers?: PanelProvider[]; onPick?: (c: unknown) => Promise<boolean>; onApplyCurrent?: (p: { effort?: string; fast?: boolean }) => Promise<boolean>;
  follow?: { label: string; detail: string; active: boolean; onFollow: () => boolean } } = {}) {
  const onPick = vi.fn(o.onPick ?? (async () => true));
  const onApplyCurrent = o.onApplyCurrent && vi.fn(o.onApplyCurrent);
  const onClose = vi.fn();
  act(() =>
    root.render(<ModelPanel anchor={anchor} onClose={onClose} providers={o.providers ?? [agy, claude, codex]} state={o.state ?? state} scope="assistant" onPick={onPick} onApplyCurrent={onApplyCurrent} follow={o.follow} />),
  );
  await flush();
  return { onPick, onApplyCurrent, onClose };
}

const stored = (kind: "recent" | "overrides") => JSON.parse(localStorage.getItem(panelStoreKey("assistant", kind)) ?? "null");

const sides = () => [...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-side]")];
const side = (id: string) => document.body.querySelector<HTMLButtonElement>(`[data-panel-side="${id}"]`)!;
const rows = () => [...document.body.querySelectorAll<HTMLElement>("[data-panel-row]")];
const levels = () => [...document.body.querySelectorAll<HTMLButtonElement>("[data-panel-level]")];
const pressed = () => levels().find((b) => b.getAttribute("aria-pressed") === "true")?.dataset.panelLevel;
const hover = (el: Element) => act(() => el.dispatchEvent(new PointerEvent("pointermove", { bubbles: true })));

describe("the model panel's columns", () => {
  it("keeps the launcher name out of a default model row and folds saved default aliases", async () => {
    const sol = { id: "gpt-6.2-sol", name: "6.2 Sol", efforts: LEVELS, defaultEffort: "xhigh" };
    await open({ providers: [
      { ...claude, name: "Claude Code", models: [{ id: "default", name: "默认", providerDefault: true, efforts: [] }] },
      { ...codex, models: [{ ...sol, id: "default", name: "默认: 6.2 Sol", providerDefault: true, resolved: sol.id }, sol] },
    ], follow: { label: "Follow", detail: "Codex · 6.2 Sol · 极高", active: false, onFollow: () => true } });
    localStorage.setItem(panelStoreKey("assistant", "favorites"), JSON.stringify([
      { uid: "saved-default", provider: "codex", model: "default" },
      { uid: "saved-sol", provider: "codex", model: sol.id, effort: "xhigh" },
    ]));
    act(() => window.dispatchEvent(new StorageEvent("storage", { key: panelStoreKey("assistant", "favorites") })));
    act(() => side("claude").click());
    expect(rows()[0].textContent).toBe("默认");
    act(() => sides().find((tab) => tab.dataset.panelSide === "\nsaved")!.click());
    expect(rows().map((row) => row.dataset.panelRow)).toEqual(["follow", "fav:saved-sol"]);
    expect(document.querySelector("[data-follow-row]")?.textContent).toContain("Codex · 6.2 Sol · 极高");
  });

  it("offers the effective follow setup only in recent and favorites, even without saved models", async () => {
    const onFollow = vi.fn(() => true);
    await open({ follow: { label: "Follow", detail: "Codex · High", active: false, onFollow } });
    for (const provider of ["agy", "claude", "codex"]) {
      act(() => side(provider).click());
      expect(document.querySelector("[data-follow-row]")).toBeNull();
    }
    act(() => sides().find((tab) => tab.dataset.panelSide === "\nsaved")!.click());
    const follow = document.querySelector<HTMLButtonElement>("[data-follow-row]")!;
    expect(follow.textContent).toContain("Codex · High");
    await act(async () => follow.click());
    expect(onFollow).toHaveBeenCalledOnce();
  });
  it("lists every launcher and opens on the one that runs, its models in the middle", async () => {
    await open();
    expect(sides().map((b) => b.textContent)).toEqual(["agy", "claude", "codex"]);
    expect(side("agy").getAttribute("aria-pressed")).toBe("true");
    expect(rows().map((r) => r.dataset.panelRow)).toEqual(["model:agy\nexample"]);
    // no launcher summary rows and no line per launcher that can't take a pick
    expect(document.body.querySelector("[data-panel-launcher]")).toBeNull();
    expect(document.body.textContent).not.toContain("needs a new conversation");
    expect(side("claude").getAttribute("aria-description")).toContain("needs a new conversation");
  });

  it("shows the running model's levels and applies the chosen effort to the same model", async () => {
    const { onPick, onApplyCurrent } = await open({ onApplyCurrent: async () => true });
    expect(levels().map((b) => b.dataset.panelLevel)).toEqual(LEVELS);
    expect(pressed()).toBe("xhigh");
    act(() => levels().find((b) => b.dataset.panelLevel === "low")!.click());
    await flush();
    expect(onApplyCurrent).toHaveBeenCalledWith({ effort: "low" });
    expect(onPick).not.toHaveBeenCalled();
  });

  it("says why a launcher can't take a pick once, above its models, when it is chosen", async () => {
    await open();
    act(() => side("claude").click());
    expect(document.body.querySelectorAll("[data-panel-side-note]")).toHaveLength(1);
    expect(document.body.querySelector("[data-panel-side-note]")!.textContent).toContain("needs a new conversation");
    expect(rows().every((r) => r.getAttribute("aria-disabled") === "true")).toBe(true);
    expect(levels().every((b) => b.disabled)).toBe(true);
  });

  it("a model picked stays open: its levels, its default marked, its speed in the footer, and a level picks it again", async () => {
    const { onPick, onClose } = await open();
    act(() => side("codex").click());
    act(() => rows()[0].click());
    await flush();
    expect(onPick).toHaveBeenLastCalledWith({ provider: "codex", model: "gpt-5.5" });
    expect(onClose).not.toHaveBeenCalled();
    expect(levels().map((b) => b.dataset.panelLevel)).toEqual(["low", "medium", "high"]);
    expect(levels().find((b) => b.dataset.panelLevel === "medium")!.textContent).toContain("推荐");
    // Codex's speed is in the footer while its model is the one picked, wherever the pointer goes
    expect(document.body.querySelector('[data-panel-speed="fast"]')).not.toBeNull();
    hover(document.body.querySelector("[data-panel-launchers]")!);
    expect(document.body.querySelector('[data-panel-speed="fast"]')).not.toBeNull();
    act(() => levels().find((b) => b.dataset.panelLevel === "high")!.click());
    await flush();
    expect(onPick).toHaveBeenLastCalledWith({ provider: "codex", model: "gpt-5.5", effort: "high" });
    expect(onClose).not.toHaveBeenCalled();
  });

  it("rows say no effort of their own; the model that runs has a check", async () => {
    await open();
    expect(document.body.querySelector("[data-row-setup]")).toBeNull();
    expect(rows()[0].querySelector("svg")).not.toBeNull();
  });

  it("has no speed switch for a model without one", async () => {
    await open();
    expect(document.body.querySelector("[data-panel-speed]")).toBeNull();
  });

  it("persists a folded running model's chosen level and lets clicking the running level cancel a pending switch", async () => {
    const { onPick } = await open({
      state: { ...state, pending: { provider: "agy", model: "example-low" } },
      onApplyCurrent: async () => true,
    });
    // clicking the running level while a switch is pending sends the running model ID to drop the switch
    act(() => levels().find((b) => b.dataset.panelLevel === "xhigh")!.click());
    await flush();
    expect(onPick).toHaveBeenCalledWith({ provider: "agy", model: "example-xhigh", effort: "xhigh" });
    expect(stored("overrides")).toEqual({ "agy\nexample": { effort: "xhigh" } });
  });

  it("does not store an override or Recent entry when picking a non-current level fails", async () => {
    await open({ onPick: async () => false });
    act(() => side("codex").click());
    act(() => rows()[0].click());
    await flush();
    act(() => levels().find((b) => b.dataset.panelLevel === "high")!.click());
    await flush();
    act(() => root.unmount());
    expect(stored("overrides")).toBeNull();
    expect(stored("recent")).toBeNull();
  });

  it("records Recent for live effort and Fast edits on the running model only when onApplyCurrent succeeds", async () => {
    const codexState: PanelState = { current: { provider: "codex", model: "gpt-5.5", effort: "medium" }, recommended: ["codex"] };
    // rejected live effort edit writes neither Recent nor overrides
    await open({ state: codexState, onApplyCurrent: async () => false });
    act(() => levels().find((b) => b.dataset.panelLevel === "high")!.click());
    await flush();
    act(() => root.unmount());
    expect(stored("overrides")).toBeNull();
    expect(stored("recent")).toBeNull();

    // successful Fast-only live edit records Recent on close
    root = createRoot(host);
    const { onApplyCurrent } = await open({ state: codexState, onApplyCurrent: async () => true });
    act(() => document.body.querySelector<HTMLButtonElement>('[data-panel-speed="fast"]')!.click());
    await flush();
    expect(onApplyCurrent).toHaveBeenCalledWith({ fast: true });
    act(() => root.unmount());
    expect(stored("recent")).toEqual([{ provider: "codex", model: "gpt-5.5", effort: "medium", fast: true }]);
  });

  it("shows Recent and favorites in the left column only when saved setups exist, listing only saved models", async () => {
    await open();
    expect(sides().map((b) => b.dataset.panelSide)).toEqual(["agy", "claude", "codex"]);

    localStorage.setItem(panelStoreKey("assistant", "recent"), JSON.stringify([{ provider: "codex", model: "gpt-5.5", effort: "high" }]));
    act(() => root.unmount());
    root = createRoot(host);
    await open();
    expect(sides().map((b) => b.dataset.panelSide)).toEqual(["\nsaved", "agy", "claude", "codex"]);
    act(() => sides().find((b) => b.dataset.panelSide === "\nsaved")!.click());
    expect(rows().map((r) => r.dataset.panelRow)).toEqual(["recent:0"]);
    expect(document.body.querySelector('[data-panel-section="presets"]')).toBeNull();
  });

  it("gives long launcher and model names wider columns and a two-line effort header", async () => {
    const longLauncher: PanelProvider = {
      id: "agy-relay",
      name: "Antigravity CLI (Relay)",
      engine: "agy",
      models: [{ id: "relay-gpt-6-astra-max", name: "Relay GPT-6-Astra Max 1M Rank229", efforts: [] }],
    };
    act(() =>
      root.render(
        <ModelPanel
          anchor={anchor}
          onClose={vi.fn()}
          providers={[longLauncher]}
          state={{ current: { provider: "agy-relay", model: "relay-gpt-6-astra-max" }, recommended: [] }}
          scope="agent"
          onPick={vi.fn(async () => true)}
        />,
      ),
    );
    await flush();
    const launchersCol = document.body.querySelector<HTMLElement>("[data-panel-launchers]")!;
    const levelsCol = document.body.querySelector<HTMLElement>("[data-panel-levels]")!;
    expect(launchersCol.className).toContain("min-[900px]:w-[200px]");
    expect(levelsCol.className).toContain("min-[900px]:w-[196px]");
    expect(side("agy-relay").title).toBe("Antigravity CLI (Relay)");
    const levelModel = document.body.querySelector<HTMLElement>("[data-panel-level-model]")!;
    expect(levelModel.textContent).toBe("Relay GPT-6-Astra Max 1M Rank229");
    expect(levelModel.title).toBe("Relay GPT-6-Astra Max 1M Rank229");
    expect(levelModel.className).toContain("line-clamp-2");
    expect(levelModel.className).not.toContain("truncate");
  });

  it("uses published catalog order and keeps the selected model ID when changing effort", async () => {
    const { onPick } = await open({ state: { current: null, recommended: [] } });
    act(() => side("agy").click());
    act(() => rows()[0].click());
    await flush();
    expect(levels().map((b) => b.dataset.panelLevel)).toEqual(LEVELS);
    act(() => levels().find((b) => b.dataset.panelLevel === "low")!.click());
    await flush();
    expect(onPick).toHaveBeenLastCalledWith({ provider: "agy", model: "example-xhigh", effort: "low" });
  });
});

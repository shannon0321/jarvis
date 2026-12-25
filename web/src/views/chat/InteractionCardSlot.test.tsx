// @vitest-environment jsdom
// The cards' own chunk can be slow or unavailable after a deploy: a card's slot keeps saying what is waiting, a local
// failure offers a retry without taking down the surrounding conversation, and the keyboard goes to a card that comes late.
const recover = vi.hoisted(() => vi.fn(async (_error: unknown) => {}));
vi.mock("../../lib/chunk-error", async (original) => ({
  ...await original<typeof import("../../lib/chunk-error")>(),
  recoverChunk: recover,
}));
import { act, type ComponentType } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
vi.hoisted(() => {
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
const reported = vi.hoisted(() => vi.fn());
vi.mock("../../lib/error-reports", () => ({ reportBoundary: reported }));
import { InteractionCard } from "./InteractionCardSlot";
import { lazyPage, type LazyPageComponent } from "../../lib/lazy-page";
import { cardToolName } from "../../lib/turn-labels";
import { t } from "../../i18n";
import type { Interaction } from "../../lib/types";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const ix = { id: "p_lazy", machine_id: "m", session_id: "s", kind: "permission", tool_name: "Bash", tool_input: { command: "npm test" } } as Interaction;
type CardComponent = ComponentType<{ ix: Interaction }>;
let host: HTMLDivElement;
let root: Root;

async function render(Lazy: LazyPageComponent<{ ix: Interaction }>, interaction = ix) {
  await act(async () => {
    root.render(
      <InteractionCard ix={interaction}><Lazy ix={interaction} /></InteractionCard>,
    );
    await Promise.resolve();
  });
}

beforeEach(() => {
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reported.mockClear();
  vi.unstubAllGlobals();
});

const titleCases = [
  { ...ix, id: "p_settings", tool_name: "persona_settings", tool_title: "Persona settings" },
  { ...ix, id: "p_phone", tool_name: "mcp__persona__phone_contacts_search", tool_title: undefined },
] as Interaction[];

describe("a card that comes after its question", () => {
  it.each(titleCases)("uses the display name while loading: $tool_name", async (toolIx) => {
    const Lazy = lazyPage(() => new Promise<CardComponent>(() => {}));
    await render(Lazy, toolIx);
    await vi.waitFor(() => expect(host.querySelector('[role="status"]')).not.toBeNull());
    expect(host.querySelector("[data-pending-card]")?.getAttribute("aria-label"))
      .toBe(t("chat-interactions.permission_title", { tool: cardToolName(toolIx) }));
  });

  it.each(titleCases)("uses the display name after a load failure: $tool_name", async (toolIx) => {
    const failure = new TypeError("Failed to fetch dynamically imported module");
    const Lazy = lazyPage(() => Promise.reject<CardComponent>(failure));
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      await render(Lazy, toolIx);
      await vi.waitFor(() => expect(host.querySelector('[role="alert"]')).not.toBeNull());
      expect(host.querySelector("[data-pending-card]")?.getAttribute("aria-label"))
        .toBe(t("chat-interactions.permission_title", { tool: cardToolName(toolIx) }));
    } finally {
      consoleError.mockRestore();
    }
  });
  it("keeps an identifiable loading slot until its controls arrive", async () => {
    let arrive!: (card: CardComponent) => void;
    const Lazy = lazyPage(() => new Promise<CardComponent>((resolve) => { arrive = resolve; }));
    await render(Lazy);
    await vi.waitFor(() => expect(host.querySelector('[role="status"]')?.textContent).toBe(t("common.loading")));
    expect(host.querySelector("[data-pending-card]")?.getAttribute("aria-label")).toBe(t("chat-interactions.permission_title", { tool: "Bash" }));
    const Loaded = () => <button type="button">Loaded approval</button>;
    await act(async () => arrive(Loaded));
    await vi.waitFor(() => expect(host.textContent).toContain("Loaded approval"));
    expect(host.querySelector('[role="status"]')).toBeNull();
  });

  const choice = <button type="button" aria-pressed={false}>Today</button>;
  it.each([["goes on to its first choice", choice, false, "Today"], ["stays on the box when all it has are buttons that act", null, false, ""], ["stays where it went meanwhile", choice, true, undefined]])("the keyboard sent to its question %s", async (_, choices, left, lands) => {
    let arrive!: (card: CardComponent) => void;
    const Lazy = lazyPage(() => new Promise<CardComponent>((resolve) => { arrive = resolve; }));
    await act(async () => root.render(<>
      <div tabIndex={-1} data-task-evidence><InteractionCard ix={ix}><Lazy ix={ix} /></InteractionCard></div>
      <input />
    </>));
    const box = host.querySelector<HTMLElement>("[data-task-evidence]")!;
    act(() => box.focus());
    if (left) act(() => host.querySelector("input")!.focus());
    await act(async () => arrive(() => <div data-card-frame data-card-keys tabIndex={-1}><button type="button">Allow</button>{choices}</div>));
    await vi.waitFor(() => expect(box.textContent).toContain("Allow"));
    expect(document.activeElement).toBe(left ? host.querySelector("input") : lands ? box.querySelector("[aria-pressed]") : box);
  });

  it("contains a failed import and retries it locally", async () => {
    const failure = new TypeError("Failed to fetch dynamically imported module");
    const Loaded = () => <button type="button">Recovered approval</button>;
    const load = vi.fn<() => Promise<CardComponent>>().mockRejectedValueOnce(failure).mockResolvedValue(Loaded);
    const Lazy = lazyPage(load);
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      await render(Lazy);
      await vi.waitFor(() => expect(host.querySelector('[role="alert"]')?.textContent).toContain(t("chat-interactions.card_load_failed")), { timeout: 20_000 });
      expect(host.textContent).toContain(t("chat-interactions.card_load_hint"));
      expect(host.textContent).not.toContain("Recovered approval");
      expect(reported).toHaveBeenCalledWith(failure, "interaction_card", true, expect.anything());
      const retry = [...host.querySelectorAll("button")].find((b) => b.textContent === t("app.retry"))!;
      act(() => retry.click());
      await vi.waitFor(() => expect(host.textContent).toContain("Recovered approval"));
      expect(load).toHaveBeenCalledTimes(2);
      expect(host.querySelector('[role="alert"]')).toBeNull();
    } finally {
      consoleError.mockRestore();
    }
  });

  it("requests shared recovery when the browser returns the same failed chunk after Retry", async () => {
    const failure = new TypeError("Failed to fetch dynamically imported module");
    const load = vi.fn<() => Promise<CardComponent>>().mockRejectedValue(failure);
    const Lazy = lazyPage(load);
    recover.mockClear();
    const consoleError = vi.spyOn(console, "error").mockImplementation(() => {});
    try {
      await render(Lazy);
      await vi.waitFor(() => expect(host.querySelector('[role="alert"]')).not.toBeNull());
      const retry = [...host.querySelectorAll("button")].find((b) => b.textContent === t("app.retry"))!;
      act(() => retry.click());
      await vi.waitFor(() => expect(recover).toHaveBeenCalledWith(failure));
      expect(load).toHaveBeenCalledTimes(2);
      expect(host.querySelector('[role="alert"]')).not.toBeNull();
    } finally {
      consoleError.mockRestore();
    }
  });

});

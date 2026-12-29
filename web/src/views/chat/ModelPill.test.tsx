// @vitest-environment jsdom
// The model and its thinking effort in the row under a message box (#5032, after Cindy's): what they show in each state and at each
// width of the box. What they open is conversation-model.test.tsx.
import type { ComponentProps, ReactElement } from "react";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { pillEffort, pillShortName } from "../../lib/model-words";
import { levelIn, modelIn, setupIn, waitingIn, yieldsAlone } from "../../test-support/bar-values";
import { Icon } from "../../ui/icons";

vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const { ModelPill } = await import("./ModelPill");

const opus = { engine: "claude", provider: "gateway", model: "Opus 5.5", effort: "high" };
function drawn(node: ReactElement): HTMLElement {
  const host = document.createElement("div");
  host.innerHTML = renderToStaticMarkup(node);
  return host;
}
const pill = (props: Partial<ComponentProps<typeof ModelPill>> = {}) => drawn(<ModelPill current={opus} onModel={() => {}} onLevel={() => {}} {...props} />);
/** Where the box is this narrow, it is out of sight. */
const goesUnder = (el: Element | null, px: number) => Boolean(el?.className.includes(`@max-[${px}px]/composer:hidden`));

describe("the two values", () => {
  it("are presses of their own: the maker's mark and the model, then the effort, each with its chevron", () => {
    const host = pill();
    const [model, level] = [modelIn(host), levelIn(host)];
    expect([...host.children]).toEqual([model, level]);
    expect([model.textContent, level.textContent]).toEqual(["Opus 5.5", "高"]);
    expect(model.getAttribute("aria-label")).toBe(t("chat-modelpill.aria", { model: "Opus 5.5" }));
    expect(level.getAttribute("aria-label")).toBe(t("chat-modelpill.aria_effort", { effort: "高" }));
    expect(model.title).toBe("Claude Code · Opus 5.5 · gateway · 高");
    expect(level.title).toBe("思考强度 · 高");
    expect([model.getAttribute("aria-haspopup"), level.getAttribute("aria-haspopup")]).toEqual(["dialog", "menu"]);
    // the mark once and first (#5497), the chevron last
    expect(host.querySelectorAll("[data-agent-mark]")).toHaveLength(1);
    expect(model.firstElementChild!.querySelector('[data-agent-mark="claude"]')).not.toBeNull();
    for (const value of [model, level]) expect(value.lastElementChild!.tagName).toBe("svg");
  });

  it("are flat on the page: no frame and no ground at rest, a soft one under the pointer and while the choice is open", () => {
    for (const value of [...pill({ open: "level" }).children]) {
      const names = value.className.split(/\s+/);
      expect(names).toEqual(expect.arrayContaining(["hover:bg-hover", "aria-expanded:bg-hover-2", "touch-hit", "h-7"]));
      expect(names.filter((name) => /^(border|shadow|bg-)/.test(name))).toEqual([]);
    }
    expect([...pill({ open: "level" }).children].map((value) => value.getAttribute("aria-expanded"))).toEqual(["false", "true"]);
  });

  it("without a choice are words to read, with no chevron, and say to a reader what they are", () => {
    const host = pill({ onModel: undefined, onLevel: undefined });
    expect(host.querySelector("button")).toBeNull();
    expect(setupIn(host)).toBe("Opus 5.5 · 高");
    expect([...host.querySelectorAll(".sr-only")].map((el) => el.textContent)).toEqual([t("chat-modelpill.aria", { model: "Opus 5.5" }), t("chat-modelpill.aria_effort", { effort: "高" })]);
    expect(host.querySelector("svg")).toBeNull();
    // a model without levels has one value
    expect(levelIn(pill({ current: { ...opus, effort: undefined }, onLevel: undefined }))).toBeNull();
  });

  it("leave the room to each other in one order: the launcher goes first, the effort stays whole, the name is cut last", () => {
    const relay = { engine: "claude", provider: "team-relay", launcherName: "Team Relay", model: "Opus 5.5", effort: "high" };
    const host = pill({ current: relay });
    expect(setupIn(host)).toBe("Team Relay · Opus 5.5 · 高");
    expect(goesUnder(host.querySelector("[data-pill-target]"), 520)).toBe(true);
    expect(goesUnder(host.querySelector("[data-pill-name]"), 420)).toBe(false);
    expect(yieldsAlone(modelIn(host))).toBe(true);
    expect(host.querySelector("[data-pill-name]")!.className).toContain("truncate");
    expect(levelIn(host).className.split(/\s+/)).toContain("shrink-0");
    // a launcher that says no more than the mark is left out
    for (const launcherName of ["claude", "Claude Code", undefined]) expect(setupIn(pill({ current: { ...relay, launcherName } }))).toBe("Opus 5.5 · 高");
  });

  it("names a model in short; the tooltip keeps it all (audit item 50)", () => {
    expect(pillShortName("Default (recommended)")).toBe("Default");
    expect(pillShortName("GPT-5 (beta)")).toBe("GPT-5");
    expect(pillShortName("Opus 5.5")).toBe("Opus 5.5");
    expect(pillShortName("(beta)")).toBe("(beta)");
    // a context size names another model: it stays, short, so the 1M model never reads as the standard one
    expect(pillShortName("Opus 5.5 (1M context)")).toBe("Opus 5.5 1M");
    expect(pillShortName("Sonnet 4.5 [1m]")).toBe("Sonnet 4.5 1M");
    expect(pillShortName("Sonnet 4.5（200k 上下文）")).toBe("Sonnet 4.5 200K");
    const host = pill({ current: { ...opus, model: "Opus 5.5 (1M context)" } });
    expect(setupIn(host)).toBe("Opus 5.5 1M · 高");
    expect(modelIn(host).title).toContain("Opus 5.5 (1M context)");
    // the catalog's own shorter name takes its place in a narrow box
    const compact = pill({ current: { ...opus, model: "Example Research Preview", compactModel: "Example RP" } });
    expect(goesUnder(compact.querySelector("[data-pill-name]"), 420)).toBe(true);
    expect(compact.querySelector("[data-pill-compact]")!.textContent).toBe("Example RP");
    expect(pill().querySelector("[data-pill-compact]")).toBeNull();
  });

  it("a runtime's provider: its mark and its label (#8142)", () => {
    const branded = pill({ current: { engine: "acme", engineLabel: "Antigravity", provider: "acme", model: "Auto" } });
    expect(modelIn(branded).title).toBe("Antigravity · Auto · acme");
    expect(branded.querySelector('[data-pill-engine="acme"] [data-agent-mark="agy"]')).not.toBeNull();
    // an agent the app has no mark for: its label's letter
    const grok = pill({ current: { engine: "grok", engineLabel: "Grok", provider: "grok", model: "Grok 4" } });
    expect(modelIn(grok).title).toBe("Grok · Grok 4 · grok");
    expect(grok.querySelector('[data-pill-engine="grok"] [data-agent-mark="letter"]')).not.toBeNull();
  });

  it("shows Fast with a small outlined mark and a named tooltip", () => {
    const host = pill({ current: { ...opus, engine: "codex", model: "5.5", fast: true } });
    const mark = modelIn(host).querySelector("[data-speed-icon]")!;
    expect(["width", "height", "fill", "stroke-width", "stroke-linecap"].map((attr) => mark.getAttribute(attr))).toEqual(["12", "12", "none", "1.5", "round"]);
    expect(modelIn(host).title).toBe(`Codex · 5.5 · gateway · 高 · ${t("chat-sessiondialogs.speed_fast")}`);
  });

  it("what waits for the next message stands there with a clock, and the tooltip says what runs until then", () => {
    const clocks = (host: HTMLElement) => waitingIn(host);
    const level = pill({ next: { ...opus, effort: "max" } });
    expect([setupIn(level), clocks(level)]).toEqual(["Opus 5.5 · 最高", ["level"]]);
    const all = pill({ next: { engine: "codex", provider: "cx", launcherName: "cx", model: "6.2", effort: "low" } });
    expect([setupIn(all), clocks(all)]).toEqual(["cx · 6.2 · 低", ["model", "level"]]);
    expect(all.querySelector("[data-pill-engine]")!.getAttribute("data-pill-engine")).toBe("codex");
    expect(modelIn(all).title).toBe(t("chat-modelpill.current_and_next", { current: "Claude Code · Opus 5.5 · gateway · 高", next: "Codex · 6.2 · cx · 低" }));
    expect(levelIn(all).title).toBe(modelIn(all).title);
    expect(modelIn(all).getAttribute("aria-label")).toBe(t("chat-modelpill.aria_pending", { model: "cx · 6.2" }));
    expect(levelIn(all).getAttribute("aria-label")).toBe(t("chat-modelpill.aria_effort_pending", { effort: "低" }));
  });

  it("loading before a model is known: a spinner and Loading model…", () => {
    const none = { engine: "claude", provider: "gateway" };
    const host = pill({ current: none, loading: true });
    expect(modelIn(host).dataset.modelPill).toBe("loading");
    expect(host.innerHTML).toContain("border-t-ink-2"); // the spinner
    expect(host.textContent).toContain(t("chat-modelpill.loading"));
    // a name that is known stands still while its list is read, unless nothing can be pressed until then
    expect(pill({ loading: true }).innerHTML).toBe(pill().innerHTML);
    expect(pill({ loading: true, disabled: true }).innerHTML).toContain("border-t-ink-2");
    // not known and not loading: what runs when no model is set, or that nobody could say
    expect(pill({ current: none }).textContent).toContain(t("chat-modelpill.default_model"));
    expect(pill({ current: none, unknownModel: true }).textContent).toContain(t("chat-modelpill.unknown_model"));
  });

  it("the list failed: a quiet retry mark, said in the tooltip, never the red warning of Full access beside it", () => {
    const line = (name: "retry" | "warning") => / d="[^"]+"/.exec(renderToStaticMarkup(<Icon name={name} />))![0];
    const none = pill({ current: { engine: "claude", provider: "gateway" }, failed: true });
    expect(modelIn(none).dataset.modelPill).toBe("failed");
    expect(none.textContent).toContain(t("chat-modelpill.failed"));
    const known = pill({ failed: true });
    expect(modelIn(known).title).toBe(`Claude Code · Opus 5.5 · gateway · 高 · ${t("chat-modelpill.failed")}`);
    for (const { innerHTML } of [none, known]) {
      expect(innerHTML).toContain(line("retry"));
      expect(innerHTML).not.toContain(line("warning"));
      expect(innerHTML).not.toContain("text-red");
    }
    expect(pill().innerHTML).not.toContain(line("retry"));
  });

  it("disabled takes no press", () => {
    for (const value of [...pill({ disabled: true, open: "model" }).children] as HTMLButtonElement[]) expect([value.disabled, value.getAttribute("aria-expanded")]).toEqual([true, "false"]);
  });

  it("says every effort in full outside English (ModelPill.en.test.tsx has English's short Extra)", () => {
    expect(pillEffort("xhigh")).toBe("极高");
    expect(pillEffort("max")).toBe("最高");
  });
});

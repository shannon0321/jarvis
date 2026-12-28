// @vitest-environment jsdom
// Main and Agent chats keep one line of controls. Only a new Agent draft picks where to run.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { column } from "../../lib/entry";
import { requestPermissionPicker } from "../../lib/permissions-command";
import { resetModelListsForTests } from "../../lib/session-models";
import { getState, reset } from "../../lib/store";
import type { Session } from "../../lib/types";
import { modeIn, setupIn, yieldsAlone } from "../../test-support/bar-values";
import { BarPlace, ComposerBar } from "./ComposerBar";

vi.hoisted(() => {
  (globalThis as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const { ConversationBar } = await import("./ConversationBar");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const agent = { machine_id: "dev", session_id: "a1", title: "Release notes", cwd: "/home/u/app/web", repo_root: "/home/u/app", branch: "feat/notes", status: "idle", state: "idle",
  agent: "claude", launcher: "claude", model: "claude-opus-5-5", effort: "max", pane_id: "p1", permission_mode: "default" } as Session;
const main = { machine_id: "dev", session_id: "m1", title: "Chat", cwd: "/home/u/.persona/assistant", status: "idle", state: "idle", assistant: true, agent: "claude", launcher: "claude", permission_mode: "auto" } as Session;

let host: HTMLDivElement;
let root: Root;

beforeEach(() => {
  reset();
  resetModelListsForTests();
  history.replaceState(null, "", "/");
  Object.assign(getState(), { features: ["assistant_model_pick"], assistant: { machine_id: "dev", launcher: "claude", main: "m1", conversations: [] } });
  vi.stubGlobal("fetch", vi.fn(async (input: RequestInfo | URL) => {
    const url = String(input);
    if (url.includes("/models")) return Response.json({ agent: "claude", models: [{ id: "opus", name: "Opus 5.5", resolved: "claude-opus-5-5", efforts: ["high", "max"] }] });
    if (url.includes("/launchers")) return Response.json({ launchers: [{ name: "claude" }], default: { provider: "claude", model: "opus", effort: "high" } });
    return Response.json({});
  }));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  history.replaceState(null, "", "/");
  vi.unstubAllGlobals();
});

async function show(session: Session | null, more: { main?: boolean; away?: boolean } = {}) {
  act(() => root.render(<ConversationBar session={session} main={more.main ?? false} away={more.away ?? false} />));
  await act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });
}
const row = () => host.querySelector<HTMLElement>("[data-composer-bar]")!;
const place = () => host.querySelector<HTMLElement>("[data-composer-place]");
/** The values as they stand, left to right, one without words by its symbol; a press in brackets. */
const values = () => [...host.querySelector("[data-composer-setup]")!.children].map((el) => {
  if (el.hasAttribute("data-context-value")) return "[ring]";
  const press = el.tagName === "BUTTON", said = (press ? el : el.querySelector("[aria-hidden]")!).textContent || el.querySelector("svg")!.dataset.icon;
  return press ? `[${said}]` : said;
});

describe("a shared chat's row", () => {
  it("has the ring and the model, and no permission mode to read or to pick", async () => {
    await show({ ...main, origin: "room" }, { main: true });
    expect(values()).toEqual(["[ring]", expect.stringContaining("Opus"), expect.any(String)]);
    expect(host.querySelector('[data-testid="permission-picker"]')).toBeNull();
    expect(requestPermissionPicker("dev/m1")).toBe(false);
  });
});

describe("an Agent's row", () => {
  it("keeps only the ring and model, effort and permission controls", async () => {
    await show(agent);
    expect(place()).toBeNull();
    expect(values()).toEqual(["[ring]", "[Opus 5.5]", "[最高]", "[palm]"]);
  });

  it("is there to be read while its computer is out of reach", async () => {
    await show({ ...agent, permission_mode: "bypassPermissions" }, { away: true });
    expect(values()).toEqual(["[ring]", "Opus 5.5", "最高", "unlock"]);
  });

  it("shows only a ring and never fills it from provisional counts", async () => {
    const context = () => host.querySelector<HTMLButtonElement>("[data-context-value]")!;
    await show(agent);
    expect(context().textContent).toBe("");
    expect(context().title).toContain("用量未知");
    expect(context().querySelector("svg")?.getAttribute("width")).toBe("18");
    // A first turn under way: before the model says its limits, then as soon as it has.
    const working = { ...agent, status: "working", state: "working" } as Session;
    await show({ ...working, facets: { context_telemetry: { state: "awaiting_confirmation", limit_tokens: 1000, used_tokens: 700 } } });
    expect(context().querySelector("[data-share]")).toBeNull();
    expect(context().title).toBe("会话信息 · 上下文 · 700 tokens · 等待确认");
    await show({ ...working, facets: { context_telemetry: { state: "effective", limit_tokens: 1000, used_tokens: 350 } } });
    expect(context().textContent).toBe("");
    expect(context().title).toBe("会话信息 · 上下文 · 350 / 1,000 tokens");
    expect(context().getAttribute("aria-label")).toBe(context().title);
    expect(context().querySelector("[stroke-dashoffset]")?.getAttribute("stroke-dashoffset")).toBe("65");
    act(() => context().click());
    expect(column().inspector).toEqual({ mid: "dev", sid: "a1" });
    expect(document.querySelector("[role=dialog]")).toBeNull();
    await show({ ...main, facets: { context_telemetry: { state: "effective", limit_kind: "main_rollover", used_tokens: 500, limit_tokens: 400 } } }, { main: true });
    expect(context().textContent).toBe("");
    expect(context().getAttribute("aria-label")).toContain("500 / 400 tokens · 本轮结束后换段");
    expect(context().querySelector("[stroke-dashoffset]")?.getAttribute("stroke-dashoffset")).toBe("0");
    expect(context().classList.contains("text-red")).toBe(true);
    expect(host.querySelectorAll("[data-context-value]")).toHaveLength(1);
  });

  it.each([[79, "text-status-working"], [80, "text-[var(--hue-orange)]"], [89, "text-[var(--hue-orange)]"], [90, "text-red"]] as const)(
    "colors the context ring at %i tokens without percentage text", async (used, tone) => {
      await show({ ...agent, facets: { context_telemetry: { state: "effective", used_tokens: used, limit_tokens: 100 } } });
      const button = host.querySelector<HTMLButtonElement>("[data-context-value]")!;
      expect(button.classList.contains(tone)).toBe(true);
      expect(button.textContent).toBe("");
      expect(button.title).not.toContain("%");
      expect(button.getAttribute("aria-label")).toBe(button.title);
    },
  );

  it("leaves the caret in the message box", async () => {
    await show(agent);
    for (const button of host.querySelectorAll("button")) {
      const press = new MouseEvent("mousedown", { bubbles: true, cancelable: true });
      button.dispatchEvent(press);
      expect(press.defaultPrevented).toBe(true);
    }
  });
});

it.each([main.cwd, "/home/u/app"])("keeps Main's controls independent of its directory (%s)", async (cwd) => {
  await show({ ...main, cwd }, { main: true });
  expect(place()).toBeNull();
  expect(values()).toEqual(["[ring]", "[Opus 5.5]", "[高]", "[sparkles]"]);
  expect([setupIn(host), modeIn(host)]).toEqual(["Opus 5.5 · 高", "自动审批"]);
});

it("reserves the controls' height without showing a computer while the conversation loads", async () => {
  await show(null);
  expect(place()).toBeNull();
  expect(values()).toEqual([]);
  const setup = host.querySelector("[data-composer-setup]")!;
  expect(setup.className.split(/\s+/)).toContain("min-h-7");
  const empty = [row().className, setup.className];
  await show(agent);
  expect([row().className, setup.className]).toEqual(empty);
});

it("keeps draft pickers usable when a long directory gives way on a phone", () => {
  act(() => root.render(
    <ComposerBar place={<BarPlace computer="Dev box" computerMark="server" directory="release-tools" onComputer={vi.fn()} onOpen={vi.fn()} />} />,
  ));
  const parts = [...place()!.querySelectorAll<HTMLElement>("button")];
  expect(parts.map((part) => part.textContent)).toEqual(["Dev box", "release-tools"]);
  expect(yieldsAlone(parts[0])).toBe(false);
  expect(yieldsAlone(parts[1])).toBe(true);
  expect(place()!.className).toContain("min-w-35");
  expect(place()!.className).toContain("@max-[340px]/composer:min-w-22");
  expect(parts[1].className).toContain("@max-[520px]/composer:min-w-17!");
  expect(parts[1].className).toContain("@max-[340px]/composer:min-w-11!");
  expect(parts.every((part) => part.querySelector(".truncate"))).toBe(true);
  expect(row().className).toContain("@max-[520px]/composer:data-tight:text-submeta");
  for (const button of host.querySelectorAll("button")) {
    const classes = button.className.split(/\s+/);
    expect(classes).toContain("h-7");
    expect(classes).toContain("touch-hit");
    expect(classes.some((c) => c === "pointer-coarse:min-w-11" || c.startsWith("min-w-1"))).toBe(true);
  }
});

describe("one line", () => {
  // how wide the words are at their full size, and the row they stand on
  let needs = 0, has = 0, resized: () => void;
  beforeEach(() => {
    vi.stubGlobal("ResizeObserver", class { constructor(call: () => void) { resized = call; } observe() {} disconnect() {} });
    vi.spyOn(HTMLElement.prototype, "getBoundingClientRect").mockImplementation(function (this: HTMLElement) {
      expect(this.hasAttribute("data-tight")).toBe(false);
      return { width: this.style.width === "max-content" ? needs : has } as DOMRect;
    });
  });
  afterEach(() => void vi.restoreAllMocks());
  const draw = (word: string) => act(async () => root.render(<ComposerBar>{word}</ComposerBar>));
  const tight = () => [row().hasAttribute("data-tight"), row().style.width];

  it("has smaller type while its words do not fit: as it comes, and as a word or its own width changes", async () => {
    [needs, has] = [340, 330];
    await draw("a long model");
    expect(tight()).toEqual([true, ""]);
    needs = 330;
    await draw("a model");
    expect(tight()).toEqual([false, ""]);
    has = 300;
    act(() => resized());
    expect(tight()).toEqual([true, ""]);
  });

  it("neither wraps nor stands on two lines in a narrow box", async () => {
    await show(agent);
    for (const el of [row(), host.querySelector("[data-composer-setup]")!]) expect(el.className).not.toMatch(/flex-(?:wrap|col)/);
  });
});

// @vitest-environment jsdom
// The row under the box of a conversation: at its left where the words go, at its right the model, the thinking effort and the
// permission, the context sits beside the model in Main and in an Agent. It keeps its place while there is nothing to say yet.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { column } from "../../lib/entry";
import { getPanel } from "../../lib/panel";
import { resetModelListsForTests } from "../../lib/session-models";
import { getState, reset } from "../../lib/store";
import type { Session } from "../../lib/types";
import { modeIn, setupIn, yieldsAlone } from "../../test-support/bar-values";
import { ComposerBar } from "./ComposerBar";

vi.hoisted(() => {
  (globalThis as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const { ConversationBar } = await import("./ConversationBar");
const { BarPlace } = await import("./ComposerBar");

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
  act(() => root.render(<ConversationBar session={session} main={more.main ?? false} machineName="Dev box" away={more.away ?? false} />));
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

describe("an Agent's row", () => {
  it("opens the computer and the folder independently and keeps the model controls together", async () => {
    await show(agent);
    expect([...place()!.querySelectorAll(".truncate")].map((part) => part.textContent)).toEqual(["Dev box", "app", "feat/notes"]);
    expect(place()!.querySelector("[data-place-part=computer]")?.tagName).toBe("BUTTON");
    const folder = place()!.querySelector<HTMLButtonElement>("[data-place-part=directory]")!;
    expect(folder.title).toBe("Dev box\n~/app\n~/app/web\n文件和 Git");
    expect(values()).toEqual(["[ring]", "[Opus 5.5]", "[最高]", "[palm]"]);
    act(() => folder.click());
    expect(getPanel()).toMatchObject({ kind: "files", mid: "dev", sid: "a1", cwd: agent.cwd });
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
    await show({ ...agent, facets: { context_telemetry: { state: "awaiting_confirmation", limit_tokens: 1000, used_tokens: 700 } } });
    expect(context().querySelector("[data-share]")).toBeNull();
    expect(context().title).toBe("会话信息 · 上下文 · 700 tokens · 等待确认");
    await show({ ...agent, facets: { context_telemetry: { state: "effective", limit_tokens: 1000, used_tokens: 350 } } });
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

describe("the main conversation's row", () => {
  it("keeps the workspace fact visible without opening private .persona folders as a file drawer", async () => {
    await show(main, { main: true });
    expect(place()!.textContent).toBe("Dev box工作区");
    const dir = place()!.querySelector<HTMLElement>("[data-place-part=directory]")!;
    expect(dir.tagName).toBe("SPAN");
    expect(dir.getAttribute("title")).not.toContain(".persona");
    act(() => dir.click());
    expect(getPanel()).toBeNull();
    expect(place()!.querySelector("button")?.title).toBe("Dev box");
    expect(values()).toEqual(["[ring]", "[Opus 5.5]", "[高]", "[sparkles]"]);
    expect([setupIn(host), modeIn(host)]).toEqual(["Opus 5.5 · 高", "自动审批"]);
  });

  it("opens the file drawer when Main runs in a real project directory", async () => {
    await show({ ...main, cwd: "/home/u/app" }, { main: true });
    const dir = place()!.querySelector<HTMLButtonElement>("[data-place-part=directory]")!;
    expect(dir.tagName).toBe("BUTTON");
    act(() => dir.click());
    expect(getPanel()).toMatchObject({ kind: "files", mid: "dev", sid: "m1", cwd: "/home/u/app" });
  });
});

it("keeps its height while the conversation is not read yet: the computer is known already, and the values have their line", async () => {
  await show(null);
  expect(place()!.textContent).toBe("Dev box");
  expect(values()).toEqual([]);
  const setup = host.querySelector("[data-composer-setup]")!;
  expect(setup.className.split(/\s+/)).toContain("min-h-7");
  const empty = [row().className, setup.className];
  await show(agent);
  expect([row().className, setup.className]).toEqual(empty);
});

it("has a computer, a directory and a branch, each after its own mark; what is not known is left out", () => {
  const drawn = (props: Parameters<typeof BarPlace>[0]) => {
    act(() => root.render(<BarPlace {...props} />));
    return [...(place()?.querySelectorAll("svg") ?? [])].map((mark) => [mark.parentElement!.textContent, mark.innerHTML]);
  };
  const all = drawn({ computer: "Dev box", directory: "app", branch: "main" });
  expect(all.map(([words]) => words)).toEqual(["Dev box", "app", "main"]);
  expect(new Set(all.map(([, mark]) => mark)).size).toBe(3);
  expect(drawn({ computer: "Dev box", branch: "main" })).toEqual([all[0], all[2]]);
  expect(drawn({ computer: "", directory: "app" })).toEqual([all[1]]);
  expect(drawn({ computer: "" })).toEqual([]);
  expect(place()).toBeNull();
});

it("cuts a long directory first with a readable floor while keeping compact 28px controls and non-overlapping 44px coarse hit targets", async () => {
  await show({ ...agent, repo_root: "/home/u/release-tools" });
  const parts = [...place()!.querySelectorAll<HTMLElement>("[data-place-part]")];
  expect(parts.map((part) => part.textContent)).toEqual(["Dev box", "release-tools", "feat/notes"]);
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

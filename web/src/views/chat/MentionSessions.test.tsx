// @vitest-environment jsdom
// @ another Agent's session from Persona's composer on a paging hub (#12983). A connection that asked for `sessions_list`
// gets no `sessions` pushes: the store's `sessions` holds only the chats opened in this tab, and every other Agent is only
// in the Agents list's rows (`sessionSummaries`). The + / @ panel offers both, each session once (an opened chat's
// complete row over its list row), and a picked list row is quoted like an opened chat.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
import roomMention from "../../../../spec/fixtures/cockpit/room_mention.txt?raw";
import roomRows from "../../../../spec/fixtures/wire/rooms.json";
import taskMention from "../../../../spec/fixtures/cockpit/task_mention.txt?raw";
import { initI18n, t } from "../../i18n";
import { MissionProvider } from "../cockpit/mission-context";
import { getContexts } from "../../lib/links";
import { parseUserText } from "../../lib/turn-input";
import { loadPages } from "../../lib/lazy-page";
import { recordSent } from "../../lib/send-history";
import { decodeRoomRow } from "../../lib/rooms";
import { runtimeSessions } from "../../lib/runtime-list";
import { applyCompleteSessions, getState, reset } from "../../lib/store";
import type { RoomRow, Session } from "../../lib/types";
import { Composer, type Outgoing } from "./Composer";
import type { MentionSource } from "./ComposerPanel";

const row = (id: string, extra: Partial<Session> = {}): Session => ({
  machine_id: "laptop", session_id: id, title: id, cwd: `/home/me/code/${id}`, status: "idle", state: "idle", agent: "claude",
  updated_at: "2026-11-20T10:00:00Z", waiting: false, ...extra,
});

// the Agents list's first page as a paging hub sends it: summary rows (`waiting` present, no detail arrays)
const LISTED: Session[] = [
  row("trip", { title: "Weekend trip", assistant: true, updated_at: "2026-11-20T13:00:00Z" }),
  row("weather", { title: "Weather app redesign", updated_at: "2026-11-20T12:00:00Z", last_text: "The new icons are in." }),
  row("login", { title: "Login page (list row)", updated_at: "2026-11-20T11:00:00Z" }),
];
// the one chat opened in this tab: its complete row
const OPENED = row("login", { title: "Fix the login page", updated_at: "2026-11-20T11:30:00Z", waiting: undefined, queued: [] });
const TARGET = row("9AB0-preview", {
  machine_id: "example-laptop", source_kind: "claude_desktop",
  title: "devbox › Team Kanban TPM监控页面优化", cwd: "/work/workspace/kanban",
  workspace_cwd: "/work/devbox", updated_at: "2026-11-19T10:00:00Z",
});
/** The sidebar's title, whole. */
const TARGET_LABEL = "devbox › Team Kanban TPM监控页面优化";

let rooms: RoomRow[] = [];
vi.mock("../../lib/rooms", async (orig) => ({
  ...(await orig<typeof import("../../lib/rooms")>()),
  useRooms: () => ({ rooms, here: true }),
}));

const api = vi.fn(async (path: string, _init?: unknown): Promise<unknown> => {
  if (path.startsWith("/sessions?")) return { sessions: LISTED, remove: [], total: LISTED.length, has_more: false, revision: "r1" };
  if (path === "/workspaces") return { workspaces: [] };
  throw new Error(`unexpected ${path}`);
});
vi.mock("../../lib/api", async (orig) => ({
  ...(await orig<typeof import("../../lib/api")>()),
  api: (path: string, init?: unknown) => api(path, init),
}));

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

// Persona's composer: the main chat offers workspaces, so this is its panel (AssistantComposerPanel)
const SOURCE: MentionSource = { self: "persona-new", files: () => [], workspaces: true };
let host: HTMLDivElement;
let root: Root;

// the + / @ panel is a lazy chunk: in before the first @
beforeAll(() => loadPages());

beforeEach(async () => {
  Element.prototype.scrollIntoView ??= () => {}; // jsdom has none
  api.mockClear();
  rooms = [];
  localStorage.clear();
  // a paging hub's list, read as the store reads it on hello (summary rows), and one chat opened here
  runtimeSessions.setSummary(true);
  await act(async () => { await runtimeSessions.load(); });
  act(() => applyCompleteSessions([OPENED]));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  reset();
});

const render = (onSend: (m: Outgoing) => Promise<boolean> = async () => true) =>
  act(() => root.render(<Composer draftKey="persona-new" placeholder="" mention={SOURCE} onSend={onSend} />));

const box = () => host.querySelector("textarea")!;

async function type(text: string) {
  const el = box();
  await act(async () => {
    el.focus();
    Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(el, text);
    el.setSelectionRange(text.length, text.length);
    el.dispatchEvent(new Event("input", { bubbles: true }));
  });
  await act(async () => {}); // the workspaces' read settles
}

const key = (k: string) => act(() => void box().dispatchEvent(new KeyboardEvent("keydown", { key: k, bubbles: true, cancelable: true })));
// the panel's resource rows (its own "Add images…" row left out)
const options = () => [...host.querySelectorAll('[role="option"]:not([data-panel-action])')].map((o) => o.textContent ?? "");

describe("@ other sessions on a paging hub (#12983)", () => {
  it("starts from the list's summary rows and one opened chat, as a paging hub leaves the store", () => {
    expect(api).toHaveBeenCalledWith(expect.stringMatching(/^\/sessions\?(.+&)?summary=1(&|$)/), undefined);
    expect(getState().sessionSummaries.map((s) => s.session_id)).toEqual(["trip", "weather", "login"]);
    expect(Object.values(getState().sessions).flat().map((s) => s.session_id)).toEqual(["login"]);
  });

  it("lists the chats nobody opened here, each once with an opened chat's complete row", async () => {
    render();
    await type("@");
    const rows = options();
    expect(rows).toHaveLength(3);
    expect(rows[0]).toContain("Weekend trip");
    expect(rows[1]).toContain("Weather app redesign");
    expect(rows[1]).toContain("Claude · weather");
    expect(rows[2]).toContain("Fix the login page");
    expect(rows.join("|")).not.toContain("Login page (list row)");
  });

  it("finds an Agent nobody opened here by what is typed after @", async () => {
    render();
    await type("@weather");
    expect(options()).toHaveLength(1);
    expect(options()[0]).toContain("Weather app redesign");
  });

  it("keeps more than forty cross-machine sessions searchable and scrollable", async () => {
    const sources = ["runtime", "claude_desktop", "herdr", "codex_app_server"];
    act(() => applyCompleteSessions([
      ...Array.from({ length: 44 }, (_, i) => row(`fixture-${i}`, {
        machine_id: i % 2 ? "example-laptop" : "example-devbox",
        source_kind: sources[i % sources.length],
        status: i % 3 ? "idle" : "working",
      })),
      TARGET,
      row("archived", { title: TARGET.title, archived: true }),
    ]));
    render();
    await type("@");
    expect(options()).toHaveLength(48);
    expect(options().at(-1)).toContain(TARGET_LABEL);
    expect(host.querySelector('[role="listbox"]')?.classList.contains("overflow-y-auto")).toBe(true);
    for (const query of ["Team Kanban", "EXAMPLE-LAPTOP tpm", "监控页面", "devbox WORKSPACE 9ab0", "claude_desktop 9ab0"]) {
      await type(`@${query}`);
      expect(options()).toHaveLength(1);
      expect(options()[0]).toContain(TARGET_LABEL);
    }
    key("Escape");
    await type("@claude_desktop 9ab0-preview");
    expect(options()).toHaveLength(0);
    await type("");
    await type("@Team Kanban");
    await act(async () => host.querySelector<HTMLButtonElement>('[role="option"]')!.click());
    expect(box().value).toBe(`@${TARGET_LABEL} `);
    expect(options()).toHaveLength(0);
  });

  it("filters during composition and leaves the composing Enter to the input method", async () => {
    act(() => applyCompleteSessions([TARGET]));
    const onSend = vi.fn(async () => true);
    render(onSend);
    await type("@");
    const composition = (name: string) => act(() => void box().dispatchEvent(new CompositionEvent(name, { bubbles: true })));
    composition("compositionstart");
    await type("@监控页面");
    expect(options()).toHaveLength(1);
    act(() => void box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", isComposing: true, bubbles: true, cancelable: true })));
    expect(box().value).toBe("@监控页面");
    expect(onSend).not.toHaveBeenCalled();
    composition("compositionend");
    await act(async () => host.querySelector<HTMLButtonElement>('[role="option"]')!.click());
    expect(box().value).toBe(`@${TARGET_LABEL} `);
    expect(box().lang).toBe("zh-Hans");
    expect(host.querySelector<HTMLElement>("[data-composer-mirror]")!.lang).toBe(box().lang);
  });

  it("quotes a picked list row like an opened chat: its title, folder and last words", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render(onSend);
    await type("@weath");
    key("Enter");
    expect(options()).toHaveLength(0); // the panel closed
    expect(box().value).toBe("@Weather app redesign ");
    expect(host.querySelector("[data-draft-session-mention]")?.textContent).toBe("@Weather app redesign");
    expect(host.querySelector("[data-draft-session-mention]")?.className).toContain("composer-mention");
    expect(host.querySelector("[data-draft-session-mention]")?.className).toContain("text-accent-ink");
    expect(host.querySelector("[data-draft-session-mention]")?.className).not.toContain("bg-accent-tint");
    expect(box().className).toContain("text-transparent");
    expect(box().className).toContain("caret-ink");
    await type("@Weather app redesign What changed?");
    expect(host.querySelector("[data-draft-session-mention]")?.textContent).toBe("@Weather app redesign");
    expect(host.querySelector("[data-draft-session-mention]")?.className).toContain("composer-mention");
    expect(host.querySelector("[data-draft-session-mention]")?.className).toContain("text-accent-ink");
    expect(host.querySelector("[data-draft-session-mention]")?.className).not.toContain("bg-accent-tint");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(onSend).toHaveBeenCalledOnce();
    const text = onSend.mock.calls[0][0].text;
    expect(text).toContain('url="persona://session/laptop/weather"');
    expect(text).toContain("/home/me/code/weather");
    expect(text).toContain("The new icons are in.");
    expect(text.endsWith("</persona-context>\n\n@Weather app redesign What changed?")).toBe(true);
  });

  it("highlights a picked reference and removes the highlight when the label is edited", async () => {
    render();
    await type("@Weather app redesign");
    expect(host.querySelector("[data-draft-session-mention]")).toBeNull();
    await type("@weath");
    key("Enter");
    expect(host.querySelector("[data-draft-session-mention]")).not.toBeNull();
    await type("@Weather app changed ");
    expect(host.querySelector("[data-draft-session-mention]")).toBeNull();
  });

  it("deletes an entire picked @mention atomically on Backspace or Delete", async () => {
    const onSend = vi.fn(async (_m: Outgoing) => true);
    render(onSend);
    await type("@weath");
    key("Enter");
    expect(box().value).toBe("@Weather app redesign ");
    box().setSelectionRange(box().value.length, box().value.length);
    key("Backspace");
    expect(box().value).toBe("");
    expect(host.querySelector("[data-draft-session-mention]")).toBeNull();
    expect(box().className).toContain("text-ink");
    expect(box().className).not.toContain("text-transparent");

    // Backspace inside a mention followed by text removes the whole mention and keeps the following text cleanly.
    await type("@weath");
    key("Enter");
    await type("@Weather app redesign check this");
    box().setSelectionRange("@Weather app redesign".length, "@Weather app redesign".length);
    key("Backspace");
    expect(box().value).toBe("check this");
    expect(host.querySelector("[data-draft-session-mention]")).toBeNull();

    // Forward Delete at the start of a mention also removes the entire mention cleanly.
    await type("@weath");
    key("Enter");
    await type("@Weather app redesign look");
    box().setSelectionRange(0, 0);
    key("Delete");
    expect(box().value).toBe("look");
    expect(host.querySelector("[data-draft-session-mention]")).toBeNull();
  });
});

describe("Main mentions", () => {
  beforeEach(() => {
    vi.useFakeTimers({ toFake: ["requestAnimationFrame", "cancelAnimationFrame"] });
    vi.stubGlobal("matchMedia", (query: string) => ({ matches: query.includes("fine"), media: query, addEventListener() {}, removeEventListener() {} }));
  });
  afterEach(async () => {
    vi.useRealTimers();
    vi.unstubAllGlobals();
    await initI18n("zh-Hans");
  });

  const show = async (lang: "en" | "zh-Hans") => {
    await initI18n(lang);
    const at = "2026-11-20T12:00:00Z";
    const base = { origin: "main" as const, created_at: at, updated_at: at };
    Object.assign(getState(), { todosLoaded: true, conn: "online", todos: [
      { ...base, id: "todo_old", title: "Weather / archive", done_at: at },
      { ...base, id: "todo_map", title: "Weather & maps todo_0123456789abcdef" },
      { ...base, id: "todo_note", title: "Interjection" },
      { ...base, id: "todo_hidden", title: "todo_another" },
    ] });
    const catalog = async () => ({ catalog_version: 1, complete: true, skills: [{ id: "forecast", name: "weather", source: "project" }] });
    const mention = { ...SOURCE, skills: { manager: "helper", environment: "main", catalog } };
    const send = vi.fn(async (_m: Outgoing) => true);
    await act(async () => root.render(<MissionProvider>
      <Composer draftKey="persona-new" placeholder="" machineId="laptop" mention={mention} onSend={send} />
    </MissionProvider>));
    return send;
  };

  const sample = (name: string) => decodeRoomRow(roomRows.find(row => row.name === name)!.input)!;
  it.each(["en", "zh-Hans"] as const)("attaches one shared chat by name, member or assistant in %s", async (lang) => {
    const pair = sample("room_row_open"), group = sample("room_row_group");
    rooms = [pair, group, sample("room_row_invited")];
    act(() => applyCompleteSessions([row("shared", { origin: "room", title: "Bob & Kira", assistant: true })]));
    const send = await show(lang);
    const name = lang === "en" ? "Bob & Kira" : "Bob 和 Kira";
    const path = "/rooms/" + pair.id;
    await type("@");
    expect([...host.querySelectorAll("[data-picker-group]")].map(el => el.textContent)).toContain(lang === "en" ? "People" : "成员");
    expect(options()).not.toContain(t("rooms.invitation"));
    await type("@Otto");
    expect(options()).toHaveLength(0);
    await type("@rollout Bob");
    expect(options()).toEqual([expect.stringContaining("Rollout tonight")]);
    key("Escape");
    expect(options()).toHaveLength(0);
    await type("");
    await type("@kiRA");
    expect(options()).toEqual([expect.stringContaining(name), expect.stringContaining("Rollout tonight")]);
    key("ArrowDown");
    expect(host.querySelector('[aria-selected="true"]')?.textContent).toContain("Rollout tonight");
    key("ArrowUp");
    key(lang === "en" ? "Tab" : "Enter");
    expect(box().value).toBe("");
    const chip = () => host.querySelectorAll(`a[href="${path}"]`);
    expect(chip()).toHaveLength(1);
    expect(chip()[0].textContent).toBe(name);
    act(() => { vi.advanceTimersToNextFrame(); });
    await type("@Bob");
    await act(async () => host.querySelector<HTMLButtonElement>('[role="option"]')!.click());
    expect(chip()).toHaveLength(1);
    await type("What changed?");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    const text = send.mock.calls[0][0].text;
    expect(text).toBe(lang === "en" ? roomMention.trim() : roomMention.trim().replace("Bob &amp; Kira", name));
    expect(chip()).toHaveLength(0);
    key("ArrowUp");
    expect(chip()).toHaveLength(1);
    expect(box().value).toBe("What changed?");
  });

  it.each(["shared chat", "Agent"])("recalls the words without a private room address in another %s", async (target) => {
    const send = vi.fn(async (_m: Outgoing) => true);
    recordSent("persona-new", roomMention.trim().replace("Bob &amp; Kira", "Plan @Kira"));
    await act(async () => root.render(<Composer draftKey="another" placeholder="" shared={target === "shared chat" ? { pickLabel: t("chat-composerpanel.add_files") } : undefined} onSend={send} />));
    await act(async () => {
      box().focus();
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "r", ctrlKey: true, bubbles: true, cancelable: true }));
    });
    await act(async () => host.querySelector<HTMLButtonElement>('[role="option"]')!.click());
    expect(box().value).toBe("What changed?");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(send.mock.calls[0][0].text).toBe("What changed?");
  });

  it("keeps a group whose name is also a hidden context title, alongside a task of that name", async () => {
    const group = sample("room_row_group");
    rooms = [{ ...group, name: "Interjection" }];
    const send = await show("en");
    await type("Summarize @Interjection");
    expect([...host.querySelectorAll("[data-picker-group]")].map(el => el.textContent)).toEqual(["People", "Tasks"]);
    key("Enter");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(parseUserText(send.mock.calls[0][0].text).contexts).toMatchObject([{ url: "/rooms/" + group.id }]);
  });

  it("searches open and finished titles alongside skills and Agents, keeping each keyboard selection distinct", async () => {
    await show("zh-Hans");
    await type("@");
    expect(host.textContent).not.toContain("todo_");
    await type("@WEATHER");
    expect([...host.querySelectorAll("[data-picker-group]")].map(el => el.textContent)).toEqual(["任务", "技能", "Agent"]);
    expect(options()).toMatchObject([expect.stringContaining("Weather & maps"), expect.stringContaining("Weather / archive"),
      expect.stringContaining("weather"), expect.stringContaining("Weather app redesign")]);
    key("ArrowDown");
    key("Tab");
    expect(box().value).toBe("@Weather / archive ");
    act(() => { vi.advanceTimersToNextFrame(); });
    await type(box().value + "@weather");
    expect(options()).toHaveLength(4);
    key("ArrowUp");
    expect(host.querySelector('[aria-selected="true"]')?.textContent).toContain("Weather app redesign");
    key("Enter");
    expect(box().value).toBe("@Weather / archive @Weather app redesign ");
    act(() => { vi.advanceTimersToNextFrame(); });
    await type(box().value + "@weather");
    expect(options()).toHaveLength(4);
    await act(async () => host.querySelectorAll<HTMLButtonElement>('[role="option"]')[2].click());
    expect(getContexts("persona-new")).toMatchObject([
      { url: "/todos/todo_old", text: JSON.stringify({ todo_id: "todo_old", title: "Weather / archive" }) }, { url: "persona://session/laptop/weather" }, { kind: "skill", attrs: { ref: "forecast" } },
    ]);
  });

  it("keeps a picked task whose title also names a hidden system message", async () => {
    const send = await show("en");
    await type("@interjection");
    key("Enter");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(parseUserText(send.mock.calls[0][0].text).contexts).toMatchObject([{ url: "/todos/todo_note" }]);
  });

  it("sends the exact task pointer selected by mouse and drops it on editing the title", async () => {
    const send = await show("en");
    await type("Compare @maps weather");
    expect(host.querySelector("[data-picker-group]")?.textContent).toBe("Tasks");
    expect(options()).toHaveLength(1);
    await act(async () => host.querySelector<HTMLButtonElement>('[role="option"]')!.click());
    expect(host.querySelector("[data-draft-task-mention]")?.textContent).toBe("@Weather & maps");
    await act(async () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!.click());
    expect(send.mock.calls[0][0].text).toBe(taskMention.trim());
    key("ArrowUp");
    expect(host.querySelector("[data-draft-task-mention]")?.textContent).toBe("@Weather & maps");
    await type("Compare @Weather & apps");
    expect(getContexts("persona-new")).toHaveLength(0);
  });
});

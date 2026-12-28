import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { closePalette, openPalette, registerContextCommands, setPaletteQuery } from "../lib/palette";
import { placeHits } from "../lib/palette-search";
import { registerShortcut } from "../lib/shortcuts";
import { noteChatShown, resetRecentChatsForTests } from "../lib/recent-chats";
import { getState } from "../lib/store";
import type { Session } from "../lib/types";
import { Palette } from "./Palette";
import { placeWords } from "./palette/PlaceWords";
import { initI18n } from "../i18n";
import { ShortcutHelp } from "./ShortcutHelp";

// the modules read the colour scheme and this browser's settings when they load
vi.hoisted(() => {
  const g = globalThis as Record<string, unknown>;
  // The platform is read once and kept (lib/shortcuts.ts): set it before anything renders, or on a Mac (Node has a
  // navigator there, platform MacIntel) the first render keeps ⌘ for the whole file.
  Object.defineProperty(globalThis, "navigator", { value: { platform: "Linux x86_64" }, configurable: true, writable: true });
  g.matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
  const kept = new Map<string, string>();
  g.localStorage = { getItem: (k: string) => kept.get(k) ?? null, setItem: (k: string, v: string) => void kept.set(k, v), removeItem: (k: string) => void kept.delete(k), clear: () => kept.clear() };
});

vi.mock("react-dom", async (importOriginal) => ({
  ...(await importOriginal<typeof import("react-dom")>()),
  createPortal: (children: React.ReactNode) => children,
}));

const cleanups: (() => void)[] = [];
afterEach(() => {
  while (cleanups.length) cleanups.pop()!();
  closePalette();
  vi.unstubAllGlobals();
});

function render(query: string, mode: "jump" | "command" = "jump") {
  vi.stubGlobal("document", { body: {} }); // the portal's target (createPortal is mocked)
  openPalette(mode);
  setPaletteQuery(query);
  return renderToStaticMarkup(<Palette open onClose={() => {}} onNewAgent={() => {}} />);
}

describe("the palette's command mode", () => {
  it("is the same search as ever without a `>`", () => {
    const html = render("");
    expect(html).toContain('aria-label="搜索会话"');
    expect(html).toContain("搜索任务、会话、页面…");
    expect(html).not.toContain("命令面板");
    expect(html).toMatch(/&gt;<\/kbd> 命令/);
  });
  it("lists the registered commands with their chords as keycaps, under the heading of where they work", () => {
    cleanups.push(registerShortcut("right-panel", () => {}), registerShortcut("settings", () => {}));
    const html = render(">");
    expect(html).toContain('aria-label="命令面板"');
    expect(html).toContain("输入命令…");
    expect(html).toContain("显示 / 隐藏右侧面板");
    expect(html).toMatch(/打开设置<\/span>.*?<kbd[^>]*>Ctrl<\/kbd><kbd[^>]*>,<\/kbd>/);
    for (const heading of ["全局", "会话页"]) expect(html).toContain(`uppercase">${heading}</div>`);
    // a command nothing handles here is not listed
    expect(html).not.toContain("终端 ⇄ 对话");
    const filtered = render(">设置");
    expect(filtered).toContain("打开设置");
    expect(filtered).not.toContain("显示 / 隐藏右侧面板");
  });
  it("lists what other modules registered, first, under their own heading", () => {
    cleanups.push(registerContextCommands(() => [{ id: "node:rename", section: "节点", title: "重命名…", run: () => {} }]));
    const html = render(">");
    expect(html).toContain("重命名…");
    expect(html.indexOf("重命名…")).toBeLessThan(html.indexOf("新建 Agent"));
    expect(html).toContain('uppercase">节点</div>');
  });
  it("draws a heading that holds a name as written: the capitals of a label would rewrite it", () => {
    // the node palette's "Space · weather" read "SPACE · WEATHER", a title's "Astro" "ASTRO"
    cleanups.push(registerContextCommands(() => [{ id: "node:close", section: "空间 · weather", sectionAsWritten: true, title: "关闭", run: () => {} }]));
    const html = render(">");
    expect(html).toContain('text-ink-3">空间 · weather</div>');
    expect(html).not.toContain('uppercase">空间 · weather</div>');
  });
  it("says so when no command matches, and how to get back to the search", () => {
    const html = render(">zzzz");
    expect(html).toContain("没有匹配的命令");
    expect(html).toContain("删掉「&gt;」");
  });
});

describe("the shortcut help", () => {
  it("is closed until it is opened (the dialog draws nothing)", () => {
    expect(renderToStaticMarkup(<ShortcutHelp />)).toBe("");
  });
});

describe("the palette's 前往 (the Mac's quick open)", () => {
  it("goes to a page by its name or another word for it", () => {
    const html = render("设置");
    expect(html).toContain("前往");
    expect(html).toContain("设置");
    // Alias matching loads on the first typed query; mounted coverage lives in Palette.navigation.test.tsx.
    const places = ["machines", "todos"].map((key) => ({ key, title: key, words: placeWords(key), icon: "list" as const, to: { name: "home" } as const }));
    expect(placeHits(places, "cpu").map((hit) => hit.key)).toEqual(["p:machines"]);
    expect(placeHits(places, "todo").map((hit) => hit.key)).toEqual(["p:todos"]);
  });
});

describe("Settings' own pages in 前往", () => {
  /** Each option's words, top to bottom, and whether it is the one picked. */
  const options = (html: string) => [...html.matchAll(/role="option" aria-selected="(true|false)"[^>]*>(.*?)<\/button>/gs)]
    .map((m) => ({ picked: m[1] === "true", words: m[2].replace(/<[^>]+>/g, " ").replace(/\s+/g, " ").trim() }));
  const first = (query: string) => options(render(query))[0];
  beforeEach(() => void Object.assign(getState(), { features: ["settings_wiring_v1"],
    sessions: { m1: [{ machine_id: "m1", session_id: "a", title: "wiring rig", cwd: "/work/a", status: "idle", state: "idle", updated_at: "2026-11-01T09:00:00Z" }] } }));
  afterEach(() => void Object.assign(getState(), { features: [], sessions: {} }));

  it("are listed only once something is typed", () => {
    expect(render("")).not.toContain("规矩");
    expect(render("")).not.toContain("能力与流转");
  });

  it("open by their name or another word for them, the one named in full picked first, above an Agent about it", () => {
    for (const query of ["wiring", "hooks", "钩子", "能力与流转"]) expect(first(query)).toEqual({ picked: true, words: "能力与流转 设置" });
    for (const query of ["规矩", "rules"]) expect(first(query)).toEqual({ picked: true, words: "规矩 设置" });
    expect(first("models").words).toBe("模型 设置");
    // the Agent about it is still listed, under the page
    expect(options(render("wiring")).map((o) => o.words).join()).toContain("wiring rig");
    // a word that is not a name ranks as any other: the Agent's own name first
    expect(first("wir").words).toContain("wiring rig");
  });

  it("offer Capabilities only where the server serves it", () => {
    Object.assign(getState(), { features: [] });
    expect(render("hooks")).not.toContain("能力与流转");
  });

  it("offer Names only where the manager keeps the owner's name", () => {
    Object.assign(getState(), { assistant: { machine_id: "m1", conversations: [] } });
    expect(options(render("names")).map((o) => o.words)).not.toContain("名字 设置");
    Object.assign(getState(), { assistant: { machine_id: "m1", conversations: [], owner: { name: "Alice", hue: "orange", chosen: true } } });
    expect(first("names")).toEqual({ picked: true, words: "名字 设置" });
    Object.assign(getState(), { assistant: null });
  });
});

describe("a page's words", () => {
  it("answer to the Chinese names in an English UI too (the Mac's quick open)", async () => {
    await initI18n("en");
    try {
      const places = ["home", "todos", "routines", "machines", "settings", "persona"].map((key) => ({ key, title: key, icon: "list" as const, to: { name: "home" } as const, words: placeWords(key) }));
      expect(placeHits(places, "扩展卡片").map((h) => h.key)).toEqual(["p:home"]);
      expect(placeHits(places, "待办").map((h) => h.key)).toEqual(["p:todos"]);
      expect(placeHits(places, "定时").map((h) => h.key)).toEqual(["p:routines"]);
      expect(placeHits(places, "内存").map((h) => h.key)).toEqual(["p:machines"]);
    } finally {
      await initI18n("zh-Hans");
    }
  });
});

describe("Agents that match equally well", () => {
  const agent = (sid: string, title: string, state: Session["state"], updated_at: string): Session =>
    ({ machine_id: "m1", session_id: sid, title, cwd: "/work/x", status: "idle", state, updated_at });
  const rows = (query: string) => [...render(query).matchAll(/font-medium text-ink">(report [^<]+)<\/span>/g)].map((m) => m[1]);
  beforeEach(() => void Object.assign(getState(), { sessions: { m1: [
    agent("i", "report idle", "idle", "2026-11-03T09:00:00Z"),
    agent("w", "report working", "working", "2026-11-02T09:00:00Z"),
    agent("n", "report needs", "needs_you", "2026-11-01T09:00:00Z"),
  ] } }));
  afterEach(() => void Object.assign(getState(), { sessions: {} }));

  it("put the one waiting for the owner first, then the one at work, before how new they are", () => {
    expect(rows("report")).toEqual(["report needs", "report working", "report idle"]);
    expect(rows("")).toEqual(["report needs", "report working", "report idle"]);
  });

  it("show 100 of them under a search and 40 at rest, and say how many more the search has", () => {
    Object.assign(getState(), { sessions: { m1: Array.from({ length: 130 }, (_, n) => agent(`s${n}`, `report ${n}`, "working", "2026-11-02T09:00:00Z")) } });
    expect(rows("report")).toHaveLength(100);
    expect(render("report")).toContain("还有 30 条，输入关键词进一步缩小");
    expect(rows("")).toHaveLength(40);
    expect(render("")).not.toContain("输入关键词进一步缩小");
  });
});

describe("recent conversations", () => {
  const at = (minutes: number) => new Date(Date.UTC(2026, 10, 10, 9, 0) - minutes * 60_000).toISOString();
  const agent = (sid: string, title: string, minutes: number): Session =>
    ({ machine_id: "m1", session_id: sid, title, cwd: `/work/${sid}`, status: "idle", state: "idle", updated_at: at(minutes) });

  /** The rows' titles in the order the list draws them, with the group headings among them. */
  const outline = (html: string) => [...html.matchAll(/uppercase">([^<]+)<\/div>|font-medium text-ink">([^<]+)<\/span>/g)].map((m) => m[1] ? `# ${m[1]}` : m[2]);

  beforeEach(() => {
    localStorage.clear();
    resetRecentChatsForTests();
    // by activity: c is the newest, then b, then a, then d
    Object.assign(getState(), {
      sessions: { m1: [agent("a", "Release notes", 30), agent("b", "Home screen widget", 10), agent("c", "Slow orders endpoint", 1), agent("d", "Blog to Astro", 60)] },
      assistant: { machine_id: "m1", main: "p1", conversations: [{ machine_id: "m1", session_id: "p1", title: "Daily list", assistant: true, updated_at: at(5) }] },
    });
  });
  afterEach(() => {
    Object.assign(getState(), { sessions: {}, assistant: null });
    resetRecentChatsForTests();
  });

  it("preselects the previous conversation until a query replaces the recent list", () => {
    noteChatShown("s:m1/a");
    noteChatShown("j:p1"); // an older version's entry for the main conversation: nothing lists it any more
    noteChatShown("s:m1/b"); // on the page now
    const html = render("");
    // (the pages, "Go to", follow the conversations as before)
    expect(outline(html).slice(0, outline(html).indexOf("# 前往"))).toEqual(["# 最近打开", "Release notes", "# 会话", "Slow orders endpoint", "Home screen widget", "Blog to Astro"]);
    // the first is the previous one, picked already: ⌘K then Return goes back to it
    expect(html).toMatch(/aria-selected="true"[^>]*>(?:(?!aria-selected).)*Release notes<\/span>(?:(?!aria-selected).)*上一个/s);

    const filtered = render("release");
    expect(outline(filtered)).toEqual(["Release notes"]);
    expect(filtered).not.toContain("上一个");
  });

  it("skips one that is gone, and has no group when nothing else was opened", () => {
    noteChatShown("s:m1/gone");
    noteChatShown("s:m1/d");
    expect(outline(render(""))).not.toContain("# 最近打开");
    noteChatShown("s:m1/a");
    expect(outline(render("")).slice(0, 3)).toEqual(["# 最近打开", "Blog to Astro", "# 会话"]);
  });

  it("offers Go back to the previous conversation among the commands, naming it; none with nothing to go back to", () => {
    noteChatShown("s:m1/b");
    expect(render(">", "command")).not.toContain("回到上一个对话");
    noteChatShown("s:m1/a");
    noteChatShown("s:m1/b");
    const html = render(">回到", "command");
    expect(html).toContain("回到上一个对话");
    expect(html).toMatch(/回到上一个对话<span[^>]*>Release notes<\/span>/);
  });
});

describe("the header and a row's second line", () => {
  const agent = (sid: string, folder: string, names: Partial<Session> = {}): Session =>
    ({ machine_id: "m1", session_id: sid, title: `Title ${sid}`, cwd: `/home/user/code/${folder}`, status: "idle", state: "idle", updated_at: "2026-01-02T03:04:00Z", ...names });
  beforeEach(() => Object.assign(getState(), { sessions: { m1: [agent("a", "weather", { space_name: "weather" }), agent("b", "notes", { space_name: "work", slot_name: "notes" }),
    agent("c", "collector/web", { space_name: "collector", slot_name: "Build" }), agent("d", "orders")] } }));
  afterEach(() => Object.assign(getState(), { sessions: {} }));

  it("says a folder once: its path goes only where the space or the tab is named after its last folder", () => {
    const html = render("");
    expect(html).not.toContain("~/code/weather");
    expect(html).not.toContain("~/code/notes");
    expect(html).toContain("~/code/collector/web");
    expect(html).toContain("~/code/orders");
  });

  it("offers 清除 only with something typed, and keeps the field's buttons out of its label", () => {
    expect(render("")).not.toContain('aria-label="清除"');
    const html = render("widget");
    expect(html).toContain('aria-label="清除"');
    for (const [label] of html.matchAll(/<label[^>]*>.*?<\/label>/gs)) expect(label).not.toContain("<button");
    expect(html).toMatch(/<label[^>]*>.*?role="combobox".*?<\/label>/s);
  });
});

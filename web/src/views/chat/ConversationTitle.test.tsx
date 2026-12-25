// @vitest-environment jsdom
// A conversation's title is the button of its menu: at most seven rows in two groups, each thing once. What it runs on, what it may do and
// where it works stand under its box (ConversationBar.test.tsx), and neither beside its name nor in its menu.
import { act, type ComponentProps } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import { AGENT_ARCHIVES_FEATURE, noteArchivedList } from "../../lib/agent-archives";
import { getPanel, openPanel } from "../../lib/panel";
import { resetModelListsForTests } from "../../lib/session-models";
import { getState, reset } from "../../lib/store";
import type { Session } from "../../lib/types";
import { PageBar } from "../../ui/PageHead";
import { RailContext } from "../cockpit/rail-context";

const fine = vi.hoisted(() => ({ pointer: true }));
vi.mock("../../lib/viewport", async (orig) => ({ ...(await orig<typeof import("../../lib/viewport")>()), hasFinePointer: () => fine.pointer }));
vi.hoisted(() => {
  (globalThis as Record<string, unknown>).matchMedia = () => ({ matches: false, addEventListener() {}, removeEventListener() {} });
});

const { AgentTitle, MainTitle } = await import("./ConversationTitle");

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const TASK_ID = "3b6a20ef2c36e4d1";
const agent = (x: Partial<Session> = {}): Session => ({
  machine_id: "dev", session_id: "a1", title: "Release notes", cwd: `/home/u/.herdr/worktrees/app/task-todo-${TASK_ID}`, repo_root: "/home/u/app", branch: "task/marks",
  status: "idle", state: "idle", agent: "claude", launcher: "claude", model: "claude-opus-5-5", effort: "max", pane_id: "p1", permission_mode: "default", ...x,
}) as Session;
const main = { machine_id: "dev", session_id: "m1", title: "Chat", cwd: "/home/u/.persona/assistant", status: "idle", state: "idle", assistant: true, agent: "claude", launcher: "claude", model: "claude-opus-5-5", effort: "high", permission_mode: "auto" } as Session;
const does = { onSearch: vi.fn(), onView: vi.fn(), onTerminal: vi.fn(), onShell: vi.fn(), onDetails: vi.fn() };

let host: HTMLDivElement;
let root: Root;

const flush = () => act(async () => { for (let i = 0; i < 8; i++) await Promise.resolve(); });

beforeEach(() => {
  reset();
  resetModelListsForTests();
  fine.pointer = true;
  Object.values(does).forEach((fn) => fn.mockClear());
  openPanel(null);
  Object.assign(getState(), {
    features: [AGENT_ARCHIVES_FEATURE, "assistant_compact", "assistant_main_new", "assistant_main_clear"],
    assistant: { machine_id: "dev", launcher: "claude", main: "m1", conversations: [] },
  });
  vi.stubGlobal("fetch", vi.fn(async () => Response.json({})));
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

async function showAgent(s: Session, props: Partial<ComponentProps<typeof AgentTitle>> = {}) {
  const { onSearch, onView, onTerminal, onDetails } = does;
  act(() => root.render(<AgentTitle key={s.session_id} session={s} name={s.title} machineName="Dev box" view="chat" {...{ onSearch, onView, onTerminal, onDetails }} {...props} />));
  await flush();
}
async function showMain() {
  act(() => root.render(<MainTitle session={main} name="Main chat" machineName="Dev box" onSearch={does.onSearch} onShell={does.onShell} />));
  await flush();
}
const title = () => host.querySelector<HTMLButtonElement>("[data-chat-title]")!;
const rows = () => [...document.querySelectorAll<HTMLButtonElement>('[role="menu"] [role="menuitem"]')];
const open = () => act(async () => title().click());
const choose = (words: string) => act(async () => rows().find((row) => row.textContent?.startsWith(words))!.click());
/** The rows by the groups the lines make. */
const groups = () => document.querySelector('[role="menu"] [role="menuitem"]')!.parentElement!.querySelectorAll('[role="separator"], [role="menuitem"]');
const words = () => [...groups()].map((el) => (el.getAttribute("role") === "separator" ? "—" : el.textContent));

describe("an Agent's", () => {
  it("has where it works, and then the menu of its row in the sidebar, word for word", async () => {
    await showAgent(agent());
    expect(host.textContent).toBe("Release notes");
    expect(title().getAttribute("aria-haspopup")).toBe("menu");
    await open();
    expect(title().getAttribute("aria-expanded")).toBe("true");
    expect(words()).toEqual([
      "文件和 GitDev box · app · task/marks", expect.stringMatching(/^终端.+J$/), "在对话里找", "—",
      "在主对话引用", "—", "置顶P", "屏蔽通知", "—", "重命名…R", "归档", "详情…",
    ]);
  });

  it("does what each row says", async () => {
    const s = agent();
    await showAgent(s);
    await open();
    await choose("文件和 Git");
    expect(getPanel()).toMatchObject({ kind: "files", mid: "dev", sid: "a1", cwd: s.cwd });
    for (const [row, called] of [["终端", does.onView], ["在对话里找", does.onSearch], ["详情", does.onDetails]] as const) {
      await open();
      await choose(row);
      expect(called).toHaveBeenCalledOnce();
    }
    expect(does.onView).toHaveBeenCalledWith("term");
    await open();
    await choose("重命名");
    await act(async () => vi.dynamicImportSettled());
    expect(document.querySelector('[role="dialog"] input')).not.toBeNull();
  });

  it("leads back to the conversation from its terminal, and shows no keys where there is no keyboard", async () => {
    fine.pointer = false;
    await showAgent(agent(), { view: "term" });
    await open();
    expect(rows().some((row) => row.textContent === "回到对话")).toBe(true);
    await choose("回到对话");
    expect(does.onView).toHaveBeenCalledWith("chat");
  });

  it("brings a stopped one back in the terminal's place, and an archived one back in the archive's", async () => {
    const stopped = agent({ session_id: "a2", status: "offline", state: "offline", capabilities: { read: true, terminal: true } } as Partial<Session>);
    await showAgent(stopped);
    await open();
    expect(rows().map((row) => row.textContent)).toContain(t("chat-chatview.resume_in_terminal"));
    const archived = agent({ session_id: "a3", archived: true });
    noteArchivedList([archived]);
    await showAgent(archived);
    await open();
    expect(words()).toContain(t("chat-chatview.restore"));
    expect(words()).not.toContain(t("agentmenus.archive"));
    expect(words()[0]).toContain("文件和 Git");
  });

  it("shows what is on record of one that has no page of details, an archived one", async () => {
    await showAgent(agent({ archived: true }), { onDetails: undefined });
    await open();
    await choose("详情");
    await act(async () => vi.dynamicImportSettled());
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(t("chat-sessioninfo.copy_session_id"));
  });

  it("marks itself while its terminal waits for the owner, and the row that leads there", async () => {
    await showAgent(agent());
    expect(host.querySelector("[data-title-waits]")).toBeNull();
    await showAgent(agent(), { terminalWaits: true });
    expect(host.querySelector("[data-title-waits]")).not.toBeNull();
    await open();
    expect(rows().find((row) => row.textContent?.startsWith("终端"))!.querySelector(`[aria-label="${t("chat-title.terminal_waits")}"]`)).not.toBeNull();
  });

  it("says how much of its work goes on in the background", async () => {
    await showAgent(agent(), { background: 3 });
    await open();
    expect(words().at(-1)).toBe("详情…3 个在后台");
  });
});

describe("an Agent's on a phone", () => {
  const toggle = vi.fn();
  const showPhone = async (props: Partial<ComponentProps<typeof AgentTitle>> = {}, shown = true) => {
    act(() => root.render(
      <PageBar.Provider value={{ name: "Release notes", under: "Main chat", phone: {} }}>
        <RailContext.Provider value={{ shown, stands: false, floating: false, toggle, show: () => {}, openTerminal: () => {} }}>
          <AgentTitle session={agent()} name="Release notes" machineName="Dev box" view="chat" onSearch={does.onSearch} onView={does.onView} onTerminal={does.onTerminal} onDetails={does.onDetails} {...props} />
        </RailContext.Provider>
      </PageBar.Provider>));
    await flush();
    await open();
  };

  it("has its task before where it works, for no column has it, and its name is changed in the details", async () => {
    fine.pointer = false;
    await showPhone();
    expect(words()).toEqual([
      "任务", "文件和 GitDev box · app · task/marks", "终端", "在对话里找", "—",
      "在主对话引用", "—", expect.stringMatching(/^置顶/), "屏蔽通知", "—", "归档", "详情…",
    ]);
    await choose("任务");
    expect(toggle).toHaveBeenCalledOnce();
  });

  it("keeps the renaming where there is no page of details", async () => {
    await showPhone({ onDetails: undefined }, false);
    expect(words().some((word) => word?.startsWith(t("agentmenus.rename")))).toBe(true);
    expect(words()).not.toContain("任务");
  });
});

describe("the main conversation's", () => {
  it("has six rows: what becomes of it, where to look", async () => {
    await showMain();
    await open();
    expect(words()).toEqual(["新建主对话…", "压缩", "清空", "—", "在对话里找", "终端", "详情…"]);
    await choose("终端");
    expect(does.onShell).toHaveBeenCalledOnce();
  });

  it("opens its details from there", async () => {
    await showMain();
    await open();
    await choose("详情");
    await act(async () => vi.dynamicImportSettled());
    await flush();
    expect(document.querySelector('[role="dialog"]')?.textContent).toContain(t("chat-sessioninfo.copy_all"));
  });
});

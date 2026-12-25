// @vitest-environment jsdom
// The owner's rule for every list (2026-12-24): an Agent's row has its title, the sidebar's, and never a piece of what the
// Agent said: not under the title, not on hover, not as where a search found it. Each surface that draws Agents, or the
// tasks they are on, is drawn here with those words in everything a hub sends of them. A new surface gets its line here.
import { act, type ReactNode } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
vi.hoisted(() => {
  globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;
  Element.prototype.scrollIntoView ??= () => {};
  window.matchMedia ??= ((query: string) => ({ matches: false, media: query, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;
});
import { AGENT_ARCHIVES_FEATURE } from "../lib/agent-archives";
import { refreshAgentsDisplay, resetAgentsDisplay } from "../lib/agents-display";
import { setWhole } from "../lib/cockpit";
import { islandState } from "../lib/desktop-island";
import { closePalette, openPaletteWith } from "../lib/palette";
import { getState, reset } from "../lib/store";
import type { Todo } from "../lib/todos";
import type { AgentState, Interaction, Session } from "../lib/types";
import { todoView } from "../test-support/todo-view";
import { AgentArchives } from "./agents/AgentArchives";
import { HandoffCards, taskHandoffs } from "./assistant/Handoff";
import { MissionProvider } from "./cockpit/mission-context";
import { MissionRail } from "./cockpit/MissionRail";
import { TaskPage } from "./cockpit/TaskBrief";
import { AgentRow } from "./machines/AgentRow";
import { Palette } from "./Palette";
import { SidebarRail } from "./SidebarRail";
import { SessionRow } from "./SidebarRows";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const SAID = "I've got the picture. Next, the code for item 1.", ASKED = "Which export goes first?";
const at = new Date().toISOString();
const STATES: AgentState[] = ["working", "needs_you", "unread", "idle", "offline"];
/** The worktree one works in: a folder, a workspace and a branch that an id names. */
const TREE = "task-todo-3b6a20ef2c364344";
const agents = STATES.map((state): Session => ({ machine_id: "mac", session_id: state, title: `Title of ${state}`, cwd: `/home/u/.herdr/worktrees/collector/${TREE}`, repo_root: "/code/collector", branch: "task/todo_3b6a20ef2c364344", space_id: "w1", space_name: TREE, agent: "claude", status: state, state, updated_at: at,
  last_text: SAID, asks: SAID, awaits_reply: state === "idle", work: { phase: state === "offline" ? "blocked" : "done", on: "user", line: SAID, just_finished: state === "idle" } }));
const helper: Session = { ...agents[0], session_id: "helper", title: "Title of helper" };
const sessions = [...agents, helper];
const question = { id: "ix", kind: "question", machine_id: "mac", session_id: "needs_you", created_at: at, questions: [{ question: ASKED }] } as Interaction;
const reported = { supervisor: "main", progress: { kind: "progress", text: SAID, line: SAID, detail: SAID, at } };
const tasks = [
  ...agents.map((s): Todo => ({ id: `on-${s.session_id}`, title: `Task of ${s.session_id}`, origin: "main", part_of: "goal", created_at: at, updated_at: at, view: todoView("agent_running"),
    agents: [{ machine_id: "mac", session_id: s.session_id, linked_at: at, title: s.title }, { machine_id: "mac", session_id: "helper", linked_at: at, title: helper.title, source: "spawned" }],
    supervision: s.state === "unread" ? { ...reported, escalation: { kind: "question", text: SAID, at } } : reported } as unknown as Todo)),
  { id: "goal", title: "The goal", origin: "main", created_at: at, updated_at: at, view: todoView("agent_running", { steps: { done: 0, total: STATES.length, running: 1 } }) } as Todo,
];

let host: HTMLDivElement;
let root: Root;
const settle = async () => { for (let i = 0; i < 4; i++) await act(async () => { await vi.dynamicImportSettled(); }); };
/** All there is to read on the page, on hover and by ear included. A line cut into pieces, as around what a search found, is whole here. */
const words = () => [document.body.textContent, ...[...document.body.querySelectorAll("*")].flatMap((el) => ["title", "aria-label", "aria-description"].map((at) => el.getAttribute(at)))].filter(Boolean).join("\n");
async function drawn(node: ReactNode): Promise<string> {
  await act(async () => root.render(<MissionProvider>{node}</MissionProvider>));
  await settle();
  return words();
}

beforeEach(() => {
  vi.stubGlobal("fetch", vi.fn(async (url: string) => Response.json(url.endsWith("/sessions/archived") ? { sessions: sessions.map((s) => ({ ...s, archived: true })) }
    : url.endsWith("/agents/display-settings") ? { configured: true, show_botmux: true, use_herdr_tab_name: true } : {})));
  Object.assign(getState(), { assistant: { machine_id: "mac", main: "main", conversations: [] }, features: [AGENT_ARCHIVES_FEATURE], todos: tasks, todosLoaded: true, todosError: null, conn: "online", loaded: true,
    machines: [{ id: "mac", name: "MacBook", online: true }], sessions: { mac: sessions }, interactions: [question] });
  setWhole("active", true);
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  closePalette();
  setWhole("active", false);
  reset();
  resetAgentsDisplay();
  vi.unstubAllGlobals();
});

const row = (s: Session) => ({ s, active: false, place: "MacBook · collector", go: () => () => {}, onMenu: () => {} });
const titles = (list: Session[]) => list.map((s) => s.title);

it.each<[string, () => ReactNode, string[]]>([
  ["the sidebar's rows", () => agents.map((s) => <SessionRow key={s.session_id} {...row(s)} />), titles(agents)],
  ["⌘K, searched for what they said", () => { openPaletteWith("picture"); return <Palette open onClose={closePalette} onNewAgent={() => {}} />; }, titles(sessions)],
  ["the dock", () => <SidebarRail route={{ name: "persona" }} onSearch={() => {}} onNewAgent={() => {}} />, ["Title of needs_you", "Title of working"]],
  ["the rail of every task", () => <MissionRail />, ["The goal"]],
  ["a goal: its parts, and who has each with the step they are at", () => <TaskPage id="goal" title="" />, ["The goal", ...STATES.map((state) => `Task of ${state}`), "Title of working"]],
  ...agents.map((s): [string, () => ReactNode, string[]] => [`a task beside its Agent that is ${s.session_id}`, () => <TaskPage key={s.session_id} id={`on-${s.session_id}`} title="" agent={{ mid: "mac", sid: s.session_id }} />, [s.title, helper.title]]),
  ["the cards of a dispatch in Main", () => tasks.slice(0, STATES.length).map((todo) => <HandoffCards key={todo.id} handoffs={taskHandoffs(todo, undefined, "created", {})} />), titles(sessions)],
  ["a computer's Agents, and a project's", () => agents.map((s) => <AgentRow key={s.session_id} s={s} />), titles(agents)],
  ["the archive", () => <AgentArchives />, titles(agents)],
])("%s: titles, and neither what an Agent said nor the folder made up for it", async (surface, node, named) => {
  const read = await drawn(node());
  for (const title of named) expect(read).toContain(title);
  expect(read).not.toContain("got the picture");
  // what the owner is asked is the first line of the task it holds up, and the line under that task in a list: in no Agent's row
  expect(read.includes(ASKED)).toBe(surface.endsWith("its Agent that is needs_you") || surface.startsWith("a goal"));
  expect(document.body.textContent).not.toContain("3b6a20ef");
});

it("⌘K tells a folder of the owner's as it is: only one made up for an Agent gives way to its project", async () => {
  Object.assign(getState(), { sessions: { mac: [{ ...agents[0], cwd: "/home/u/code/collector/web", space_name: "采集", slot_name: "Build" }, helper] } });
  openPaletteWith("Title of");
  const read = await drawn(<Palette open onClose={closePalette} onNewAgent={() => {}} />);
  expect(read).toContain("MacBook › 采集 › Build · ~/code/collector/web");
  expect(read).toContain("MacBook · collector");
});

it("the island at the notch: titles, and nothing an Agent said", () => {
  const { rows } = islandState(sessions);
  expect(rows.map((r) => r.title)).toEqual(expect.arrayContaining(["Title of working", "Title of needs_you"]));
  expect(JSON.stringify(rows)).not.toContain("got the picture");
});

const inTab = { slot_id: "w1:t1", slot_name: "Build", space_kind: "herdr" };
it.each<[string, Partial<Session>, string, boolean?]>([
  ["a title under a transport block", { title: '<persona-context kind="message-source" title="From Main">{}</persona-context>\nFix the export' }, "Fix the export"],
  ["no title", { title: "" }, "collector"],
  ["a terminal's prompt", { title: "me@box: ~/code", ...inTab }, "Build"],
  ["a title beside its tab's name", { title: "Fix the export", ...inTab }, "Fix the export"],
  ["the tab's name, where the owner chose that", { title: "Fix the export", ...inTab }, "Build", true],
])("every surface calls an Agent what the sidebar does: %s", async (_, patch, name, byTab) => {
  const s = { ...agents[0], ...patch };
  Object.assign(getState(), { sessions: { mac: [s, helper] } });
  if (byTab) await act(refreshAgentsDisplay);
  await drawn(<><SessionRow {...row(s)} /><TaskPage id="on-working" title="" agent={{ mid: "mac", sid: "working" }} /><AgentRow s={s} /><HandoffCards handoffs={taskHandoffs(tasks[0], undefined, "created", {})} /></>);
  expect(document.querySelector("[data-sidebar-session] .truncate")!.firstChild!.textContent).toBe(name);
  // the one that does a task's work stands under the task's name, and has its own in its tip
  expect(document.querySelector<HTMLElement>('[data-task-people] [data-agent-row="mac/working"]')!.title.split("\n")[0]).toBe(name);
  expect(document.querySelector('[data-handoff-card="mac/working"]')!.textContent).toContain(name);
  expect(islandState([s]).rows[0].title).toBe(name);
});

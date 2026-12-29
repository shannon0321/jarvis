// @vitest-environment jsdom
// The first line of a message about a task: which messages have one, when only its mark is left, and what it opens. The
// data is made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it } from "vitest";
import taskMention from "../../../../spec/fixtures/cockpit/task_mention.txt?raw";
import { t } from "../../i18n";
import { chatLines } from "../../lib/chat-lines";
import { withContexts } from "../../lib/context-xml";
import { column } from "../../lib/entry";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import type { Item } from "../../lib/types";
import { todoView } from "../../test-support/todo-view";
import { MissionProvider } from "../cockpit/mission-context";
import { UserBubble } from "./SegmentView";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = new Date().toISOString();
const about = (id: string, words: string, text = "") => withContexts([{ kind: "context", title: `As sent: ${id}`, url: `/todos/${id}`, text, attrs: { todo_id: id } }], words);
const said = (text: string): Partial<Item> => ({ role: "user", text });
const reply: Partial<Item> = { role: "assistant", text: "Done" };
const messages = (...items: Partial<Item>[]) => chatLines(items.map((item, i) => ({ id: `m${i}`, seq: i + 1, ts: at, kind: "text", role: "user", ...item }) as Item), { role: "main" })
  .flatMap((line) => line.kind === "segment" && line.seg.user ? [line.seg.user] : []);
const task = (id: string, patch: Partial<Todo>): Todo => ({ id, title: id, origin: "main", created_at: at, updated_at: at, ...patch });

let host: HTMLDivElement;
let root: Root;
const draw = (msgs: ReturnType<typeof messages>) => act(async () => root.render(<MissionProvider>{msgs.map((msg) => <UserBubble key={msg.id} msg={msg} mid="mac" sid="main" />)}</MissionProvider>));
const refs = () => [...host.querySelectorAll<HTMLButtonElement>("button[data-task-ref]")];

beforeEach(() => {
  Object.assign(getState(), { todosLoaded: true, conn: "online", todos: [
    task("goal", { title: "Collector" }),
    task("t1", { title: "Renamed since", part_of: "goal", view: todoView("agent_running") }),
    task("t2", { title: "Report", done_at: at, view: todoView("completed") }),
  ] });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  history.pushState(null, "", "/");
  reset();
});

describe("a message about a task", () => {
  it("opens a picked task inline without a second address or a link on typed words", async () => {
    await draw(messages(said(taskMention), said("Compare @Weather & maps")));
    expect(refs()).toHaveLength(0);
    const links = host.querySelectorAll<HTMLAnchorElement>("[data-bubble-text] a");
    expect(links).toHaveLength(1);
    expect(links[0].textContent).toBe("@Weather & maps");
    expect(host.textContent).not.toContain("todo_map");
    act(() => links[0].click());
    expect(column().task?.id).toBe("todo_map");
  });

  it("links an explicit pick on a typed quote line and shows no duplicate address for a handoff", async () => {
    const typed = taskMention.replace("Compare ", "> Check ");
    await draw(messages(said(typed), reply, said(about("todo_map", taskMention))));
    expect(refs()).toHaveLength(0);
    const links = host.querySelectorAll<HTMLAnchorElement>("[data-task-mention]");
    expect(links).toHaveLength(2);
    act(() => links[0].click());
    expect(column().task?.id).toBe("todo_map");
  });

  it("names the task as it stands now, in the bubble itself, and turns the column to it", async () => {
    await draw(messages(said(about("t1", "Hold the release"))));
    const [ref] = refs();
    expect(ref.closest("[data-hit-target]")?.querySelector("[data-bubble-text]")?.textContent).toBe("Hold the release");
    expect(ref.textContent).toBe("Collector›Renamed since");
    expect(ref.title).toBe("Collector › Renamed since");
    expect(ref.getAttribute("aria-label")).toBe(t("cockpit.about_task", { title: "Collector › Renamed since" }));
    expect(ref.querySelector<HTMLElement>("[data-mark]")?.dataset.mark).toBe("live");
    // the row that opened an empty box is gone
    expect(host.querySelector("[aria-expanded]")).toBeNull();
    expect(host.textContent).not.toContain(t("chat-contextgroup.no_content"));
    act(() => ref.click());
    expect(column().task).toMatchObject({ id: "t1" });
  });

  it("keeps the title it was sent with, and a mark, for a task no longer listed", async () => {
    await draw(messages(said(about("gone", "One more case")), said(about("t2", "Send it to me"))));
    expect(refs()[0].textContent).toBe("As sent: gone");
    expect(refs().map((ref) => ref.querySelector<HTMLElement>("[data-mark]")!.dataset.mark)).toEqual(["unknown", "done"]);
  });

  it("leaves other contexts, and one with words of its own, in the row that opens them", async () => {
    const page = withContexts([{ kind: "context", title: "A page", url: "https://example.com", text: "Picked words" }], "Look");
    await draw(messages(said(page), reply, said(about("t1", "And this", "Quoted words"))));
    expect(refs()).toHaveLength(0);
    expect(host.querySelectorAll("[aria-expanded=false]")).toHaveLength(2);
  });

  it("names each task once when several are in one message", async () => {
    await draw(messages(said([about("t1", "One"), about("t1", "Two"), about("t2", "Three")].join("\n"))));
    expect(refs().map((ref) => ref.dataset.taskRef)).toEqual(["t1", "t2"]);
    expect(host.querySelector("[aria-expanded]")).toBeNull();
  });
});

describe("several in a row", () => {
  const short = (...items: Partial<Item>[]) => messages(...items).map((msg) => Boolean(msg.continuedTask));
  const one = said(about("t1", "One")), two = said(about("t1", "Two"));

  it("keeps the mark alone from the second on, still a way to the task", async () => {
    expect(short(one, two, said(about("t1", "Three")))).toEqual([false, true, true]);
    await draw(messages(one, two));
    expect(refs()[1].dataset.short).toBe("true");
    expect(refs()[1].textContent).toBe("");
    expect(refs()[1].getAttribute("aria-label")).toBe(refs()[0].getAttribute("aria-label"));
    act(() => refs()[1].click());
    expect(column().task).toMatchObject({ id: "t1" });
  });

  it.each<[string, Partial<Item>]>([
    ["a reply", reply],
    ["work", { role: "assistant", kind: "tool_use", tool_name: "Bash", tool_use_id: "call" }],
    ["a message about another task", said(about("t2", "Else"))],
    ["a message about none", said("By the way")],
  ])("names the task again after %s", (_, between) => {
    expect(short(one, between, two).at(-1)).toBe(false);
  });
});

// @vitest-environment jsdom
// The box at a task's foot: whom it talks to, what it sends, and what sending does to the column it stands in. The outbox is a
// stand-in; the data made up.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeAll, beforeEach, describe, expect, it, vi } from "vitest";
const outbox = vi.hoisted(() => ({ queueToSession: vi.fn((_mid: string, _sid: string, _out: { text: string; images?: { mime: string; data: string }[] }) => ({ id: "op", sent: Promise.resolve(true) })) }));
vi.mock("../../lib/outbox", async (load) => ({ ...(await load<typeof import("../../lib/outbox")>()), ...outbox }));
const toast = vi.hoisted(() => vi.fn());
vi.mock("../../ui/atoms", async (load) => ({ ...(await load<typeof import("../../ui/atoms")>()), toast }));
// a picture is scaled on a canvas, which jsdom has not: it is read once `scale` settles, or at once
const scale = vi.hoisted(() => ({ wait: undefined as Promise<void> | undefined }));
vi.mock("../../lib/image-scale", async (load) => ({
  ...(await load<typeof import("../../lib/image-scale")>()),
  pictureAttachment: async (file: File) => {
    await scale.wait;
    return { id: file.name, name: file.name, mime: file.type, data: btoa(file.name), url: `blob:${file.name}` };
  },
}));
import { t } from "../../i18n";
import { withContexts } from "../../lib/context-xml";
import { column } from "../../lib/entry";
import { useIsLit } from "../../lib/lit";
import { setRoster } from "../../lib/managers";
import { chooseManager, resetManagerChoice } from "../../lib/manager-choice";
import { turnColumn } from "../../lib/panel";
import { href } from "../../lib/router";
import { getState, reset } from "../../lib/store";
import type { Todo } from "../../lib/todos";
import { TaskComposer } from "./TaskComposer";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const at = "2026-11-10T08:00:00Z";
const todo: Todo = { id: "t1", title: "Ship the release", created_at: at, updated_at: at, agents: [{ machine_id: "mac", session_id: "worker", linked_at: at }] };
function Card() { return <i data-card={useIsLit("t1")} />; }
let host: HTMLDivElement;
let root: Root;
/** `how`: the column floats over the page, or stands beside it. */
const drawn = (of = todo, how = "floating") => <><div data-rail={how}><TaskComposer key={of.id} todo={of} /></div><Card /></>;
const show = async (of = todo, how?: string) => { await act(async () => root.render(drawn(of, how))); };
const box = () => host.querySelector("textarea")!;
const type = (value: string) => act(async () => {
  Object.getOwnPropertyDescriptor(HTMLTextAreaElement.prototype, "value")!.set!.call(box(), value);
  box().dispatchEvent(new Event("input", { bubbles: true }));
});
const key = (init: KeyboardEventInit) => act(async () => void box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true, ...init })));
/** What went back in the history has landed. */
const landed = () => act(() => new Promise((r) => setTimeout(r, 20)));
/** Pastes files into the box; whether the box took them. */
const paste = async (...files: File[]) => {
  const event = new Event("paste", { bubbles: true, cancelable: true });
  Object.defineProperty(event, "clipboardData", { value: { files, items: [] } });
  await act(async () => { box().dispatchEvent(event); await vi.dynamicImportSettled(); await new Promise((r) => setTimeout(r)); });
  return event.defaultPrevented;
};
const picture = (name = "shot.png") => new File(["png"], name, { type: "image/png" });
const sent = (name = "shot.png") => ({ mime: "image/png", data: btoa(name) });
const pictures = () => [...host.querySelectorAll("img")].map((img) => img.alt);
const send = () => host.querySelector<HTMLButtonElement>(`button[aria-label="${t("chat-composer.send")}"]`)!;
const frames = (n = 12) => act(async () => { for (let i = 0; i < n; i++) await new Promise((r) => requestAnimationFrame(r)); });
const lit = () => host.querySelector<HTMLElement>("[data-card]")!.dataset.card;

beforeAll(async () => { await import("../../lib/image-scale"); });
beforeEach(async () => {
  history.pushState(null, "", "/");
  scale.wait = undefined;
  URL.createObjectURL = vi.fn(() => "blob:kept");
  URL.revokeObjectURL = vi.fn();
  vi.stubGlobal("matchMedia", (query: string) => ({ matches: query === "(any-pointer: fine)" || query.includes("pointer: fine"), media: query, addEventListener() {}, removeEventListener() {} }));
  Object.assign(getState(), { assistant: { machine_id: "mac", main: "main", conversations: [] } });
  turnColumn({ id: "t1", title: todo.title });
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  await show();
  await type("");
});
afterEach(async () => {
  await act(async () => root.unmount());
  host.remove();
  setRoster(null);
  resetManagerChoice();
  reset();
  sessionStorage.clear();
  vi.unstubAllGlobals();
  vi.clearAllMocks();
});

describe("sending", () => {
  it("goes to Main, never to the worker, as the same message as ever, and the column over the page makes room", async () => {
    await type("  Hold it until I have read the replay ");
    await key({});
    expect(outbox.queueToSession).toHaveBeenCalledExactlyOnceWith("mac", "main", {
      text: withContexts([{ kind: "context", title: todo.title, url: href({ name: "todos", id: "t1" }), text: "", attrs: { todo_id: "t1" } }], "Hold it until I have read the replay"),
      images: [],
    });
    await frames();
    await landed();
    expect(column()).toEqual({});
    expect(lit()).toBe("true");
    expect(box().value).toBe("");
    expect(toast).not.toHaveBeenCalled();
  });

  it("leaves a column that stands beside Main as it is", async () => {
    await show(todo, "standing");
    await type("Go on");
    await key({});
    await frames();
    await landed();
    expect([outbox.queueToSession.mock.calls.length, column().task?.id, lit(), box().value]).toEqual([1, "t1", "true", ""]);
  });

  it("sends once for Enter pressed twice, and again only what is typed next", async () => {
    await type("Once");
    act(() => { for (let i = 0; i < 2; i++) box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true })); });
    await frames();
    expect(outbox.queueToSession).toHaveBeenCalledOnce();
    await type("Next");
    await key({});
    expect(outbox.queueToSession).toHaveBeenCalledTimes(2);
  });

  it("leaves Enter to the input method, and to a new line with Shift; sends nothing empty", async () => {
    await key({});
    await type("你好");
    await key({ isComposing: true });
    await key({ shiftKey: true });
    expect(outbox.queueToSession).not.toHaveBeenCalled();
  });

  it("over another page leaves the page, and says where the message went", async () => {
    history.pushState(null, "", "/s/mac/worker");
    turnColumn({ id: "t1", title: todo.title });
    await type("From elsewhere");
    await key({});
    await landed();
    expect([column(), location.pathname]).toEqual([{}, "/s/mac/worker"]);
    const [words, tone, action] = toast.mock.calls[0];
    expect([words, tone, action.label]).toEqual([t("cockpit.sent_to_main"), "ok", t("cockpit.see_in_main")]);
    act(() => action.run());
    expect(location.pathname).toBe("/");
  });
});

// The words leave a frame after they are sent. Until then the column can be turned by hand.
describe("a task left before its words are on their way", () => {
  const refused = vi.fn();
  beforeEach(() => { refused.mockClear(); process.on("unhandledRejection", refused); });
  afterEach(() => { process.off("unhandledRejection", refused); });
  const sendAndThen = async (leave: () => void) => {
    await type("On its way");
    act(() => {
      box().dispatchEvent(new KeyboardEvent("keydown", { key: "Enter", bubbles: true, cancelable: true }));
      leave();
    });
    await frames();
    await act(async () => { await new Promise((r) => setTimeout(r, 0)); });
    expect(outbox.queueToSession).toHaveBeenCalledOnce();
    expect(refused).not.toHaveBeenCalled();
  };

  it("does not take away what stands there by then", async () => {
    await sendAndThen(() => { turnColumn({ id: "t2", title: "Another" }); root.render(drawn({ ...todo, id: "t2" })); });
    await landed();
    expect(column().task?.id).toBe("t2");
    expect(box().value).toBe("");
    // the next message goes from there as from any task
    await type("From the other");
    await key({});
    await frames();
    await landed();
    expect(outbox.queueToSession).toHaveBeenCalledTimes(2);
    expect(column()).toEqual({});
  });

  it("leaves the focus where it went when the column was left by hand", async () => {
    const main = document.body.appendChild(document.createElement("div"));
    main.dataset.chatDock = "";
    main.innerHTML = "<textarea data-composer-input></textarea>";
    const field = main.querySelector("textarea")!;
    field.getClientRects = () => [new DOMRect(0, 0, 10, 10)] as unknown as DOMRectList;
    try {
      await sendAndThen(() => { root.render(<Card />); });
      expect(document.activeElement).not.toBe(field);
      expect(lit()).toBe("true");
    } finally { main.remove(); }
  });
});

describe("pictures", () => {
  it("pasted, stand over the words and go to Main with them; the box is empty then, and stays so", async () => {
    await type("This is what I see");
    expect(await paste(picture("one.png"), picture("two.png"))).toBe(true);
    expect(pictures()).toEqual(["one.png", "two.png"]);
    await key({});
    const [mid, sid, out] = outbox.queueToSession.mock.calls[0];
    expect([mid, sid, out.images]).toEqual(["mac", "main", [sent("one.png"), sent("two.png")]]);
    expect(out.text).toMatch(/todo_id="t1"[^]*\n\nThis is what I see$/);
    await frames();
    await landed();
    expect([box().value, pictures(), host.querySelector("[data-task-ref]")]).toEqual(["", [], null]);
    await show({ ...todo, id: "t2" });
    await show();
    expect(pictures()).toEqual([]);
  });

  it("go without a word, about the same task", async () => {
    expect(send().disabled).toBe(true);
    await paste(picture());
    expect(send().disabled).toBe(false);
    expect(host.querySelector("[data-task-ref]")?.textContent).toBe(todo.title);
    await act(async () => send().click());
    expect(outbox.queueToSession).toHaveBeenCalledExactlyOnceWith("mac", "main", {
      text: withContexts([{ kind: "context", title: todo.title, url: href({ name: "todos", id: "t1" }), text: "", attrs: { todo_id: "t1" } }], "", true),
      images: [sent()],
    });
  });

  it("can be taken out, and are kept with the task they were pasted for", async () => {
    await paste(picture("one.png"), picture("two.png"));
    await act(async () => host.querySelector<HTMLButtonElement>(`[aria-label="${t("ui-attachmenttray.remove", { name: "one.png" })}"]`)!.click());
    expect(pictures()).toEqual(["two.png"]);
    await show({ ...todo, id: "t2" });
    expect(pictures()).toEqual([]);
    await show();
    expect(pictures()).toEqual(["two.png"]);
    await key({});
    expect(outbox.queueToSession.mock.calls[0][2].images).toEqual([sent("two.png")]);
  });

  it("are waited for: a message sent while one is being read would go without it", async () => {
    let read = () => {};
    scale.wait = new Promise((done) => { read = done; });
    await type("Look");
    await paste(picture());
    await key({});
    expect(outbox.queueToSession).not.toHaveBeenCalled();
    expect(toast).toHaveBeenCalledExactlyOnceWith(t("chat-composer.files_uploading"));
    await act(async () => read());
    await key({});
    expect(outbox.queueToSession.mock.calls[0][2].images).toEqual([sent()]);
  });

  it("are all it takes: another file is refused in words, and pasted text is left to the field", async () => {
    expect(await paste(new File(["{}"], "log.json", { type: "application/json" }))).toBe(true);
    expect(toast).toHaveBeenCalledExactlyOnceWith(t("chat-composer.images_only"), "error");
    expect(await paste()).toBe(false);
    expect([pictures(), send().disabled]).toEqual([[], true]);
  });
});

describe("the box", () => {
  it("shows the task's address with the first character, as the bubble will", async () => {
    expect(host.querySelector("[data-task-ref]")).toBeNull();
    await type("A");
    expect(host.querySelector("[data-task-ref]")?.textContent).toBe(todo.title);
    expect(host.querySelector("button[data-task-ref]")).toBeNull();
  });

  it("keeps words not sent, for each task", async () => {
    const draft = "Later 再检查";
    await type(draft);
    expect(box().lang).toBe("zh-Hans");
    await show({ ...todo, id: "t2" });
    expect(box().value).toBe("");
    await show();
    expect(box().value).toBe(draft);
    expect(box().selectionStart).toBe(draft.length);
    expect(box().lang).toBe("zh-Hans");
    await type("Later");
    expect(box().lang).toBe("");
  });

  it("proposes nothing to say: with the keyboard in it there is the field and its one button", async () => {
    await act(async () => box().focus());
    expect([...host.querySelectorAll("[data-task-composer] button")]).toEqual([send()]);
  });

  it("takes nothing while the assistant is offline, and is absent without a main conversation", async () => {
    await type("Kept");
    await act(async () => {
      setRoster({ default: "a", managers: [{ id: "a", name: "Desk", online: false, last_seen: at }, { id: "b", name: "Other", online: true }] } as never);
      chooseManager("a");
    });
    expect(box().disabled).toBe(true);
    await key({});
    expect(outbox.queueToSession).not.toHaveBeenCalled();
    Object.assign(getState(), { assistant: { machine_id: "mac", conversations: [] } });
    await show({ ...todo, id: "t3" });
    expect(host.querySelector("textarea")).toBeNull();
  });
});

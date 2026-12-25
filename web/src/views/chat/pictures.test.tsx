// @vitest-environment jsdom
// The pictures an Agent read, as Antigravity's records carry them: in the strip under the turn, in the opened row of the
// call that read them, and large in the viewer. One that cannot be read is a line that says so, never a tile that opens nothing.
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { namedPictures } from "../../lib/turn-images";
import { segments } from "../../lib/turn-segments";
import type { Item } from "../../lib/types";
import { ChatActionsContext, type ChatActions } from "./chat-actions";
import { forgetExpanded } from "./expanded";
import { SegmentView } from "./SegmentView";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
globalThis.ResizeObserver ??= class { observe() {} unobserve() {} disconnect() {} } as unknown as typeof ResizeObserver;

const DARK = "左侧栏-深色.png", DRAFT = "1-proposals.png";
let host: HTMLDivElement, root: Root;
/** What the hub answers for a picture's address, by the step that holds it. */
const answers = new Map<string, () => Response>();
const asked: string[] = [];
let run = 0;

/** A turn that read `names`, on addresses of its own: what could not be read is remembered by address. */
function turn(...names: string[]): Item[] {
  run++;
  const step = (n: number) => `segment:rov_${run}:${n}@fd3f`;
  return [
    { id: step(1) + "#0", seq: 1, role: "user", kind: "text", text: "Show me the two drafts.", client_msg_id: "m" + run },
    ...names.flatMap((name, i): Item[] => [
      { id: `${step(2)}#tool${i}`, seq: 2, role: "assistant", kind: "tool_use", tool_use_id: "call" + i, tool_name: "Read", tool_input: { file_path: "/tmp/shots/" + name },
        facets: { tool: { kind: "read", name: "Read" } } },
    ]),
    ...names.flatMap((_, i): Item[] => [
      { id: step(3 + i) + "#0", seq: 3 + i, role: "user", kind: "tool_result", tool_use_id: "call" + i, text: "Showing binary file of type image/png", outcome: { status: "ok", duration_ms: 1000 } },
      { id: step(3 + i) + "#media0", seq: 3 + i, role: "assistant", kind: "image", tool_use_id: "call" + i, image: { mime: "image/png", data: "", lazy: true } },
    ]),
    { id: step(9) + "#text", seq: 9, role: "assistant", kind: "text", text: "Both drafts are ready." },
  ];
}
const address = (i: number) => `/api/v1/sessions/box/main/items/${encodeURIComponent(`segment:rov_${run}:${3 + i}@fd3f#media0`)}/image?token=`;

function draw(items: Item[]) {
  const actions = { images: () => namedPictures(items), canCompose: false } as unknown as ChatActions;
  act(() => root.render(
    <ChatActionsContext.Provider value={actions}>
      {segments(items).map((seg) => <SegmentView key={seg.id} seg={seg} live={false} mid="box" sid="main" expandFold={async () => {}} />)}
    </ChatActionsContext.Provider>,
  ));
}
const strip = () => host.querySelector<HTMLElement>("[data-turn-images]")!;
const rows = () => [...host.querySelectorAll<HTMLElement>("[data-action-row]")];
const openWork = () => act(() => host.querySelector<HTMLButtonElement>("[data-work-group] > button")!.click());
const sources = (el: Element) => [...el.querySelectorAll("img")].map((img) => img.getAttribute("src"));
const lines = (el: Element) => [...el.querySelectorAll("[data-unread-picture]")].map((line) => [...line.children].map((part) => part.textContent).filter(Boolean).join(" "));
const press = (button: Element) => act(async () => (button as HTMLElement).click());
const key = (key: string) => act(async () => { window.dispatchEvent(new KeyboardEvent("keydown", { key })); });
const retry = (el: Element) => el.querySelector<HTMLButtonElement>("[data-unread-picture] button")!;
/** The browser could not draw it. */
const fail = (el: Element, i: number) => act(async () => { el.querySelector(`img[src="${address(i)}"]`)!.dispatchEvent(new Event("error")); });
const viewer = async (name: string) => vi.waitFor(() => {
  const dialog = document.querySelector<HTMLElement>("[role=dialog]");
  expect(dialog?.getAttribute("aria-label")).toContain(name);
  return dialog!;
});

beforeEach(() => {
  forgetExpanded();
  answers.clear();
  asked.length = 0;
  vi.stubGlobal("fetch", async (input: unknown) => {
    const src = String(input);
    if (src.includes("/image?")) asked.push(src);
    return answers.get(src)?.() ?? new Response("{}");
  });
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  vi.unstubAllGlobals();
});

it("draws what a call read under the turn and in its opened row, and opens it large under its file's name", async () => {
  draw(turn(DARK, DRAFT));
  const tiles = () => [...strip().querySelectorAll("button")];
  expect(sources(strip())).toEqual([address(0), address(1)]);
  expect(tiles().map((tile) => tile.getAttribute("aria-label"))).toEqual([DARK, DRAFT]);
  openWork();
  expect(rows().map((row) => sources(row))).toEqual([[address(0)], [address(1)]]);
  expect(lines(host)).toEqual([]);

  // from the strip: the picture itself, by name, and the next one beside it
  await press(tiles()[0]);
  let large = await viewer(DARK);
  expect(sources(large)).toEqual([address(0)]);
  expect(large.textContent).toContain("1 / 2");
  await key("ArrowRight");
  large = await viewer(DRAFT);
  expect(sources(large)).toEqual([address(1)]);
  await key("Escape");
  await vi.waitFor(() => expect(document.querySelector("[role=dialog]")).toBeNull());

  // from the opened row: the same picture under the same name
  await press(rows()[1].querySelector("button:has(img)")!);
  expect(sources(await viewer(DRAFT))).toEqual([address(1)]);
  expect(asked).toEqual([]);
});

it("says in both places which picture cannot be read and why, and asks for both again at once", async () => {
  draw(turn(DARK, DRAFT));
  openWork();
  answers.set(address(0), () => new Response("{}", { status: 502 }));
  await fail(strip(), 0);
  await vi.waitFor(() => expect(lines(strip())).toEqual([`${DARK} 读不到 重试`]));
  // no tile, and no broken mark of the browser's: the other picture stays what it was
  expect(sources(strip())).toEqual([address(1)]);
  expect([lines(rows()[0]), sources(rows()[0])]).toEqual([[`${DARK} 读不到 重试`], []]);
  expect(asked).toEqual([address(0)]);

  // there again: a picture in both places, in its old order
  answers.set(address(0), () => new Response("picture"));
  await press(retry(rows()[0]));
  await vi.waitFor(() => expect(lines(host)).toEqual([]));
  expect(sources(strip())).toEqual([address(0), address(1)]);
  expect(sources(rows()[0])).toEqual([address(0)]);
});

it("offers no second try for a file that is gone, also when a second try finds that out", async () => {
  draw(turn(DARK, DRAFT));
  openWork();
  answers.set(address(0), () => new Response("{}", { status: 404 }));
  await fail(strip(), 0);
  await vi.waitFor(() => expect(lines(strip())).toEqual([`${DARK} 文件不在了`]));
  expect(lines(rows()[0])).toEqual([`${DARK} 文件不在了`]);
  expect(host.querySelector("[data-unread-picture] button")).toBeNull();

  answers.set(address(1), () => new Response("{}", { status: 503 }));
  await fail(strip(), 1);
  await vi.waitFor(() => expect(lines(strip())).toEqual([`${DARK} 文件不在了`, `${DRAFT} 读不到 重试`]));
  expect(strip().querySelector("img")).toBeNull();
  answers.set(address(1), () => new Response("{}", { status: 404 }));
  await press(retry(strip()));
  await vi.waitFor(() => expect(lines(strip())).toEqual([`${DARK} 文件不在了`, `${DRAFT} 文件不在了`]));
});

it("keeps the browser's broken mark out of sight while it asks why, and takes no second tile for one", async () => {
  draw(turn(DRAFT));
  let answer!: (r: Response) => void;
  vi.stubGlobal("fetch", (input: unknown) => String(input).includes("/image?") ? new Promise<Response>((done) => { answer = done; }) : Promise.resolve(new Response("{}")));
  await fail(strip(), 0);
  expect(strip().querySelector<HTMLElement>("img")!.style.visibility).toBe("hidden");
  expect(lines(strip())).toEqual([]);
  // it arrives whole, and still is no picture this browser draws
  await act(async () => answer(new Response("not a picture")));
  expect(lines(strip())).toEqual([`${DRAFT} 读不到 重试`]);
  expect(strip().querySelector("button")!.textContent).toBe("重试");
  expect(retry(strip()).disabled).toBe(false);
  await press(retry(strip()));
  expect(retry(strip()).disabled).toBe(true);
  await act(async () => answer(new Response("{}", { status: 503 })));
  expect(retry(strip()).disabled).toBe(false);
});

it("does not move an open viewer when another picture of the turn fails", async () => {
  draw(turn("a.png", DARK, DRAFT));
  await press(strip().querySelectorAll("button")[2]);
  expect((await viewer(DRAFT)).textContent).toContain("3 / 3");
  answers.set(address(0), () => new Response("{}", { status: 404 }));
  await fail(strip(), 0);
  await vi.waitFor(() => expect(lines(strip())).toHaveLength(1));
  expect((await viewer(DRAFT)).textContent).toContain("3 / 3");
});

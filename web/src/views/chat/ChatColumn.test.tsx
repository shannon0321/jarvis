// @vitest-environment jsdom
import { act } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, expect, it, vi } from "vitest";
import { chatColumn } from "../../lib/layout";
import { ChatEdges, useChatColumn } from "./ChatColumn";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

let host: HTMLDivElement, root: Root, room: number;
vi.mock("../../lib/use-width", () => ({ useWidth: () => [null, room] }));

function Conversation() {
  const column = useChatColumn();
  return <div {...column}><ChatEdges column={column.id} /></div>;
}

const render = () => act(() => root.render(<Conversation />));
const edge = (index: number) => host.querySelectorAll<HTMLElement>('[role="separator"]')[index];
const drawn = () => host.querySelector<HTMLElement>("div")!.style.getPropertyValue("--chat-column-width");
const pointer = (el: EventTarget, type: string, clientX: number) =>
  act(() => void el.dispatchEvent(new PointerEvent(type, { clientX, pointerId: 1, button: 0, bubbles: true })));

beforeEach(() => {
  room = 1200;
  host = document.createElement("div");
  document.body.append(host);
  root = createRoot(host);
  render();
});
afterEach(() => {
  act(() => root.unmount());
  host.remove();
  chatColumn.reset();
});

it.each([[0, -80], [1, 80]])("moves both edges from edge %i and keeps only the committed width", (index, delta) => {
  const start = 200;
  expect(edge(index).getAttribute("aria-controls")).toBe(host.firstElementChild!.id);
  pointer(edge(index), "pointerdown", start);
  pointer(window, "pointermove", start + delta);
  expect(drawn()).toBe("880px");
  expect(localStorage.getItem(chatColumn.key)).toBeNull();
  pointer(window, "pointerup", start + delta);
  expect(localStorage.getItem(chatColumn.key)).toBe("880");
  act(() => root.render(null));
  render();
  expect(drawn()).toBe("880px");
  act(() => void edge(index).dispatchEvent(new MouseEvent("dblclick", { bubbles: true })));
  expect(drawn()).toBe("720px");
  expect(localStorage.getItem(chatColumn.key)).toBeNull();
});

it("fits a narrow pane without saving it and drags from the visible edge", () => {
  act(() => chatColumn.set(960));
  room = 730;
  render();
  expect(edge(0).getAttribute("aria-valuemax")).toBe("730");
  expect(drawn()).toBe("960px");
  pointer(edge(1), "pointerdown", 800);
  pointer(window, "pointermove", 760);
  expect(drawn()).toBe("650px");
  pointer(window, "pointermove", 800);
  pointer(window, "pointerup", 800);
  room = 1200;
  render();
  expect(drawn()).toBe("960px");
  expect(edge(1).getAttribute("aria-valuenow")).toBe("960");
  room = 358;
  render();
  expect(edge(0)).toBeUndefined();
  expect(localStorage.getItem(chatColumn.key)).toBe("960");
});

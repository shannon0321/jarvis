// @vitest-environment jsdom
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { chatLines } from "../../lib/chat-lines";
import type { Item } from "../../lib/types";
import { useChatNavigation } from "./use-chat-navigation";

const inputs = vi.hoisted(() => Array.from({ length: 730 }, (_, i) => ({
  id: `${i >= 715 ? "segment:restart:" : ""}entry-${i % 715}#0`, seq: i + 1,
})));
vi.mock("./useUserInputs", async (original) => ({
  ...await original<typeof import("./useUserInputs")>(),
  useUserInputs: () => ({ total: inputs.length, inputs, history: "fixture", logical_segments: 2 }),
}));
vi.mock("../../ui/atoms", async (original) => ({ ...await original<typeof import("../../ui/atoms")>(), toast: vi.fn() }));
import { toast } from "../../ui/atoms";

(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

const body = (position: number): Item => ({ ...inputs[position - 1], id: inputs[position - 1].id.replace("#0", "#1"), role: "user", kind: "text", text: "Example input" });
const tick = (position: number) => `seg:${inputs[position - 1].id}`;
const row = (position: number) => `seg:${body(position).id}`;

let host: HTMLDivElement;
let root: Root;
let controls: ReturnType<typeof useChatNavigation>;
let load: ReturnType<typeof vi.fn<(retry: boolean) => Promise<symbol | undefined>>>;
let later: ReturnType<typeof vi.fn<() => Promise<symbol | undefined>>>;
let mount: ReturnType<typeof vi.fn<(id: string) => boolean>>;
let land: ReturnType<typeof vi.fn<(row: HTMLElement) => void>>;
let frame: ReturnType<typeof vi.fn<() => Promise<void>>>;

function appendRow(id: string) {
  const wrapper = document.createElement("div");
  wrapper.dataset.line = id;
  const element = wrapper.appendChild(document.createElement("section"));
  host.querySelector('[data-transcript-window="lines"]')!.appendChild(wrapper);
  return element;
}

function Probe({ items, projectedPage, scope, hasMore }: { items: Item[]; projectedPage?: symbol; scope: string; hasMore: boolean }) {
  const scroller = useRef<HTMLDivElement>(null);
  const rows = chatLines(items, { role: "assistant" }).map((line) => ({ id: line.id, line }));
  controls = useChatNavigation({
    mid: "local", sid: "chat", scope, enabled: true, loading: false, loadingEarlier: false, error: "",
    hasMore, hasLater: true, loadLater: later, items, liveItems: items, projectedPage, rows, scroller, load, reload: () => {}, mount, begin: () => {}, land, frame, giveUpMs: 2000,
  });
  return <div ref={scroller}><div data-chat-content><div data-transcript-window="lines" /></div></div>;
}

function render(positions: number[], projectedPage?: symbol, scope = "chat/history", hasMore = true) {
  act(() => root.render(<Probe items={positions.map(body)} projectedPage={projectedPage} scope={scope} hasMore={hasMore} />));
}

beforeEach(() => {
  vi.clearAllMocks();
  host = document.body.appendChild(document.createElement("div"));
  root = createRoot(host);
  load = vi.fn();
  later = vi.fn();
  mount = vi.fn((id) => Boolean(appendRow(id)));
  land = vi.fn();
  frame = vi.fn(async () => {});
});

afterEach(() => {
  act(() => root.unmount());
  host.remove();
});

describe("chat navigation", () => {
  it("waits for each projected page and mounts the visible block across a segment boundary", async () => {
    const middle = Symbol("middle");
    const older = Symbol("older");
    load.mockResolvedValueOnce(middle).mockResolvedValueOnce(older);
    render([729, 730]);
    expect(controls.source.ticks[599]).toMatchObject({ ordinal: 600 });
    let finished!: Promise<void>;
    await act(async () => { finished = Promise.resolve(controls.source.select(tick(600))); });
    expect(load).toHaveBeenCalledExactlyOnceWith(true);
    expect(frame).not.toHaveBeenCalled();
    expect(mount).not.toHaveBeenCalled();

    render([705, 715, 716, 729, 730], middle);
    await act(async () => {});
    expect(load).toHaveBeenCalledTimes(2);
    expect(land).not.toHaveBeenCalled();

    render([600, 705, 715, 716, 729, 730], older);
    await act(async () => { await finished; });
    expect(mount).toHaveBeenCalledExactlyOnceWith(row(600));
    expect(land).toHaveBeenCalledExactlyOnceWith(host.querySelector('[data-line="seg:entry-599#1"] > section'));
    expect(controls.source.ticks[599]).toMatchObject({ ordinal: 600, lineId: row(600) });
  });

  it("pages forward from a historical window when the bounded reader is unavailable", async () => {
    const page = Symbol("newer");
    later.mockResolvedValueOnce(page);
    render([599, 600]);
    let jump!: Promise<void>;
    await act(async () => { jump = Promise.resolve(controls.source.select(tick(705))); });
    expect(later).toHaveBeenCalledTimes(1);
    expect(load).not.toHaveBeenCalled();
    expect(land).not.toHaveBeenCalled();
    render([599, 600, 705], page);
    await act(async () => { await jump; });
    expect(mount).toHaveBeenCalledExactlyOnceWith(row(705));
    expect(land).toHaveBeenCalledTimes(1);
  });

  it("lands only the latest selection when both selections join an in-flight page", async () => {
    let complete!: (page: symbol) => void;
    const pending = new Promise<symbol>((resolve) => { complete = resolve; });
    load.mockReturnValue(pending);
    render([730]);
    const first = controls.source.select(tick(600));
    const second = controls.source.select(tick(705));
    expect(load).toHaveBeenCalledTimes(2);
    const page = Symbol("shared");
    await act(async () => { complete(page); });
    render([600, 705, 730], page);
    await act(async () => { await Promise.all([first, second]); });
    expect(mount).toHaveBeenCalledExactlyOnceWith(row(705));
    expect(land).toHaveBeenCalledTimes(1);
  });

  it.each(["other-chat/history", "chat/rewritten-history"])("cancels a pending projection when the scope becomes %s", async (scope) => {
    const page = Symbol("old page");
    load.mockResolvedValue(page);
    render([730]);
    const jump = controls.source.select(tick(600));
    await act(async () => {});
    render([600, 730], page, scope);
    await act(async () => { await jump; });
    expect(mount).not.toHaveBeenCalled();
    expect(land).not.toHaveBeenCalled();
    expect(toast).not.toHaveBeenCalled();
  });

  it("reports a missing target after its position is covered without jumping to a different row", async () => {
    render([599, 601]);
    appendRow(row(599));
    await controls.source.select(tick(600));
    expect(load).not.toHaveBeenCalled();
    expect(mount).not.toHaveBeenCalled();
    expect(land).not.toHaveBeenCalled();
    expect(toast).toHaveBeenCalledTimes(1);
  });

  it("keeps cross-page search waiting for the same scroll-anchored page receipt", async () => {
    const page = Symbol("searched page");
    load.mockResolvedValue(page);
    render([730]);
    const onPage = vi.fn();
    const result = controls.searchEarlier(onPage, () => false);
    await act(async () => {});
    expect(load).toHaveBeenCalledExactlyOnceWith(false);
    expect(onPage).not.toHaveBeenCalled();
    render([729, 730], page, "chat/history", false);
    await expect(result).resolves.toBe("start");
    expect(onPage).toHaveBeenCalledExactlyOnceWith(1);
    expect(frame).not.toHaveBeenCalled();
  });
});

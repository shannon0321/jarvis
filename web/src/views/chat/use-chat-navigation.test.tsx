// @vitest-environment jsdom
import { act, useRef } from "react";
import { createRoot, type Root } from "react-dom/client";
import { afterEach, beforeEach, describe, expect, it, vi } from "vitest";
import { chatLines } from "../../lib/chat-lines";
import { displayLines } from "../../lib/feed";
import { withHandoffs } from "../../lib/rollover";
import type { Item } from "../../lib/types";
import { useChatNavigation } from "./use-chat-navigation";

const indexState = vi.hoisted(() => ({
  current: null as { total: number; inputs: { id: string; seq: number }[]; history: string; logical_segments?: number } | null,
}));
const inputs = vi.hoisted(() => Array.from({ length: 730 }, (_, i) => ({
  id: `${i >= 715 ? "segment:restart:" : ""}entry-${i % 715}#0`, seq: i + 1,
})));
vi.mock("./useUserInputs", async (original) => ({
  ...await original<typeof import("./useUserInputs")>(),
  useUserInputs: () => indexState.current ?? { total: inputs.length, inputs, history: "fixture", logical_segments: 2 },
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
  indexState.current = null;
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

  it("merges consecutive supervision-first rollover dividers into the rail and jumps directly to each mounted divider", async () => {
    const handoff = (checkpoint: string, from: string) => ({
      checkpoint, from_segment: from, to_segment: checkpoint,
      at: "2026-01-02T03:04:05Z", reason: "automatic rollover at 100% (800000/800000 tokens)",
      context_percent: 100, watermark: 1, sections: [{ key: "notes", text: checkpoint }],
    });
    const seqItems: Item[] = [
      { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Owner one" },
      { id: "a1#0", seq: 2, role: "assistant", kind: "text", text: "Reply one" },
      { id: "rov1#0", seq: 3, role: "user", kind: "text", text: "Prepare", client_msg_id: "segment-once:rov_0123456789abcdef", source: { kind: "rollover", turn_id: "rov_0123456789abcdef" } },
      { id: "rov1a#0", seq: 4, role: "assistant", kind: "text", text: "Handoff saved." },
      { id: "segment:rov_0123456789abcdef:sup1#0", seq: 10, role: "user", kind: "text", text: "Review 1", source: { kind: "supervision", turn_id: "rev1" }, receipt: { handoff: handoff("rov_0123456789abcdef", "source") } },
      { id: "segment:rov_0123456789abcdef:a1#0", seq: 11, role: "assistant", kind: "text", text: "Checked 1" },
      { id: "segment:rov_fedcba9876543210:sup2#0", seq: 20, role: "user", kind: "text", text: "Review 2", source: { kind: "supervision", turn_id: "rev2" }, receipt: { handoff: handoff("rov_fedcba9876543210", "rov_0123456789abcdef") } },
      { id: "segment:rov_fedcba9876543210:a2#0", seq: 21, role: "assistant", kind: "text", text: "Checked 2" },
    ];
    indexState.current = { total: 1, inputs: [{ id: "u1#0", seq: 1 }], history: "rollover-seq", logical_segments: 3 };
    const rows = withHandoffs(displayLines(chatLines(seqItems, { role: "main" }), []));
    function RolloverProbe() {
      const scroller = useRef<HTMLDivElement>(null);
      controls = useChatNavigation({
        mid: "local", sid: "main", scope: "main/rollover-seq", enabled: true, loading: false, loadingEarlier: false, error: "",
        hasMore: false, items: seqItems, liveItems: seqItems, rows, scroller, load, reload: () => {}, mount, begin: () => {}, land, frame, giveUpMs: 2000,
      });
      return <div ref={scroller}><div data-chat-content><div data-transcript-window="lines" /></div></div>;
    }
    act(() => root.render(<RolloverProbe />));
    expect(controls.source.ticks.map((entry) => ({ id: entry.id, segmentStart: entry.segmentStart, boundaryOnly: entry.boundaryOnly }))).toEqual([
      { id: "seg:u1#0", segmentStart: undefined, boundaryOnly: undefined },
      { id: "handoff:segment:rov_0123456789abcdef:sup1#0", segmentStart: 2, boundaryOnly: true },
      { id: "handoff:segment:rov_fedcba9876543210:sup2#0", segmentStart: 3, boundaryOnly: true },
    ]);
    // Jumping to each visible divider mounts and lands on that exact divider row.
    await act(async () => { await controls.source.select("handoff:segment:rov_0123456789abcdef:sup1#0"); });
    expect(land).toHaveBeenLastCalledWith(host.querySelector('[data-line="handoff:segment:rov_0123456789abcdef:sup1#0"] > section'));
    await act(async () => { await controls.source.select("handoff:segment:rov_fedcba9876543210:sup2#0"); });
    expect(land).toHaveBeenLastCalledWith(host.querySelector('[data-line="handoff:segment:rov_fedcba9876543210:sup2#0"] > section'));
    expect(toast).not.toHaveBeenCalled();
  });
});

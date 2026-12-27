// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import itemSamples from "../../../../spec/fixtures/wire/items.json";
import { currentLanguage, initI18n } from "../../i18n";
import { displayLines } from "../../lib/feed";
import { clock } from "../../lib/format";
import { transcriptItems } from "../../lib/item-upserts";
import { chatRowLocator } from "../../lib/chat-search";
import { mergeRolloverBoundaries } from "../../lib/nav-rail";
import { segmentKey, withHandoffs } from "../../lib/rollover";
import { indexedNavTicks } from "../../lib/user-input-index";
import { chatLines } from "../../lib/chat-lines";
import { emptyTaskIndex } from "../../lib/tasks";
import { parseUserText } from "../../lib/turn-input";
import type { Item } from "../../lib/types";
import { ChatContext } from "./chat-context";
import { ChatLineView } from "./Lines";
import RolloverCard from "./RolloverCard";
import { forgetExpanded } from "./expanded";

const fullItem = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (orig) => ({ ...await orig<typeof import("../../lib/api")>(), fullItem }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;
window.matchMedia ??= ((media: string) => ({ matches: false, media, onchange: null, addEventListener() {}, removeEventListener() {}, addListener() {}, removeListener() {}, dispatchEvent: () => false })) as typeof window.matchMedia;

const header = '<persona-context kind="context" title="Conversation continuity" checkpoint="example">';
const body = [
  "Session rollover handoff from previous main session example (2026-01-01T00:00:00Z).",
  "Reason: automatic rollover at 94% (tokens)",
  "Read-only transcript pointer: session/box/example (use agent_read with conversation when older verbatim history is needed).",
  "## Handoff Brief (agent notes, no authority to change the checkpoint)",
  "### Active Tasks Summary", "Finish the test", "### User Decisions (Verbatim)", "- Keep the draft",
  "## Live State Snapshot (watermark seq=42, at=2026-01-01T00:00:00Z)",
  "[rule | example] Ask before publishing", "[owner decision | example] Check twice",
  "### Open / Pending Review / Waiting Tasks", "- Review", "### Active Agent Sessions", "- Example agent",
].join("\n");
const user = (id: string, seq: number, text: string): Item => ({ id, seq, text, role: "user", kind: "text" });

it("shows one structured handoff above a receipt, fetching a clipped checkpoint on demand", async () => {
  forgetExpanded();
  const receipt = "\n</persona-context>\n\n<persona-decision-resumed />\ndecision=odc_example answer=Yes";
  const raw = header + "\n" + body;
  const item = { ...user("segment:new:u#0", 43, raw.split("### User")[0] + receipt), client_msg_id: "segment-once:dcr_odc_example_1", full_size: 9500 };
  fullItem.mockResolvedValue({ ...item, text: raw + receipt });
  const rows = withHandoffs(displayLines(chatLines([item], { role: "main" }), []));
  expect(rows).toHaveLength(2);
  const [row, next] = rows;
  if (row.kind !== "handoff" || next.kind !== "chat" || next.line.kind !== "segment") throw new Error("missing handoff or receipt");
  expect(next.line.seg.user?.injected?.state).toBe("decision_resumed");
  const host = document.createElement("div");
  const root = createRoot(host);
  try {
    act(() => root.render(<RolloverCard row={row} mid="box" sid="main" />));
    const button = host.querySelector("button")!;
    expect(button.getAttribute("aria-expanded")).toBe("false");
    // one line: why, when and the way in. Neither a share of anything nor a word of Main's note to itself
    expect(host.textContent).toBe(`上下文已用满，已自动切换会话 · ${clock("2026-01-01T00:00:00Z")}查看交接`);
    expect(fullItem).not.toHaveBeenCalled();
    await act(async () => button.click());
    expect(button.getAttribute("aria-expanded")).toBe("true");
    expect(fullItem).toHaveBeenCalledWith("box", "main", item.id);
    for (const text of ["Finish the test", "Keep the draft", "Ask before publishing", "Check twice", "Review", "Example agent"]) expect(host.textContent).toContain(text);
    expect(host.textContent).not.toMatch(/<persona-|agent_read|decision=odc_|session\/box|seq=|42/);
    act(() => button.click());
    expect(button.getAttribute("aria-expanded")).toBe("false");
  } finally {
    act(() => root.unmount());
  }
});

it("keeps a boundary without a legacy snapshot and does not mistake briefing requests for handoffs", () => {
  const request = header + "Prepare a private handoff</persona-context>\nContinue";
  const items = [user("a", 1, request), user("segment:next:a", 2, "Question")];
  const rows = withHandoffs(displayLines(chatLines(items, { role: "assistant" }), []));
  expect(rows.map((r) => r.kind)).toEqual(["chat", "handoff", "chat"]);
  expect(parseUserText(request).text).toBe("Continue");
  const quoted = { ...items[1], client_msg_id: "owner", text: "<persona-decision-resumed />\nquoted example" };
  expect(chatLines([quoted], { role: "assistant" })[0]).toMatchObject({ kind: "segment", seg: { user: { text: quoted.text } } });
});

it("never identifies a quoted template in an ordinary user input, even in a new segment", () => {
  const quote = header + "\n" + body + "\n</persona-context>\nExplain this template";
  for (const id of ["input", "segment:next:input"]) {
    const item = user(id, 1, quote);
    for (const message of [item, { ...item, client_msg_id: "web-example" }]) {
      expect(withHandoffs(displayLines(chatLines([message], { role: "assistant" }), [])).some((row) => row.kind === "handoff")).toBe(false);
    }
  }
});

it("says that the context was full, whatever share a record holds, and keeps our own ids and counts to itself", () => {
  const handoff = (reason: string, context_percent: number) => ({ checkpoint: "rov_2", from_segment: "rov_1", to_segment: "rov_2",
    at: "2026-01-01T03:52:00Z", context_percent, watermark: 42, reason, sections: [{ key: "summary", text: "Finish the test" }, { key: "quotes", text: "Check twice" }, { key: "pointer", text: "session/box/example" }] });
  const shown = (reason: string, percent: number, opened = false) => {
    forgetExpanded();
    const item = { ...user("segment:next:input", 43, "Continue"), receipt: { handoff: handoff(reason, percent) } };
    const [row] = withHandoffs(displayLines(chatLines([item], { role: "assistant" }), []));
    if (row.kind !== "handoff") throw new Error("missing handoff");
    const host = document.createElement("div");
    const root = createRoot(host);
    try {
      act(() => root.render(<RolloverCard row={row} mid="box" sid="main" />));
      if (opened) act(() => host.querySelector("button")!.click());
      return host.textContent;
    } finally {
      act(() => root.unmount());
    }
  };
  const at = clock("2026-01-01T03:52:00Z");
  // from before the limit was the measure: 55 % of the model's window, which read as if it had come too early
  const old = "automatic rollover at 55% (495026/900000 tokens)";
  for (const [reason, percent] of [[old, 55], ["automatic rollover at 100% (495026/450000 tokens)", 100], ["automatic rollover at 100% (30/30 turns)", 100]] as const) {
    expect(shown(reason, percent)).toBe(`上下文已用满，已自动切换会话 · ${at}查看交接`);
  }
  expect(shown(old, 55, true)).toBe(`上下文已用满，已自动切换会话 · ${at}查看交接在途工作Finish the test你说过的Check twice`);
  // one that was asked for keeps its own reason, a share or none
  expect(shown("Start afresh before the release", 62)).toBe(`Start afresh before the release · ${at}查看交接`);
  expect(shown("", 62)).toBe(`主对话已交接 · ${at}查看交接`);
});

it("says the same in English", async () => {
  const { default: en } = await import("../../i18n/locales/en/chat-rollover.json");
  expect(en.automatic).toBe("Context full, switched to a fresh session");
  expect(Object.values(en).join()).not.toContain("percent");
});

it("uses a structured checkpoint without a template and keeps Notes out of the legacy trigger", async () => {
  const { handoffSnapshot } = await import("../../lib/handoff-snapshot");
  const snapshot = { checkpoint: "check", from_segment: "old", to_segment: "next", at: "2026-01-01T00:00:00Z",
    context_percent: 94, watermark: 42, reason: "context", sections: [{ key: "notes", text: "12% complete" }] };
  const item = { ...user("segment:next:input", 43, "Continue"), receipt: { handoff: snapshot } };
  const [first] = withHandoffs(displayLines(chatLines([item], { role: "assistant" }), []));
  expect(first).toMatchObject({ kind: "handoff", snapshot });
  expect(handoffSnapshot("", snapshot)).toEqual({ at: snapshot.at, reason: "context", automatic: false, groups: snapshot.sections });
  expect(handoffSnapshot(body + "\n### Notes\n12% left\nReason: automatic rollover at 12% (notes)")).toMatchObject({ automatic: true, reason: "automatic rollover at 94% (tokens)" });
});

it("replays the Go items_rollover fixture: folds the private brief calmly and renders the committed divider before the successor review", async () => {
  const savedLang = currentLanguage();
  forgetExpanded();
  const sample = itemSamples.find((entry) => entry.name === "items_rollover");
  if (!sample) throw new Error("missing items_rollover fixture");
  const items = transcriptItems(sample.input.items);
  expect(items).toHaveLength(3);

  // Both Main (inline supervision) and Assistant (folded supervision) preserve the committed divider above the successor review.
  for (const role of ["main", "assistant"] as const) {
    const rows = withHandoffs(displayLines(chatLines(items, { role }), [])).filter((r) => r.kind !== "day");
    expect(rows.map((r) => r.kind)).toEqual(["chat", "handoff", "chat"]);
    expect(rows[0]).toMatchObject({ kind: "chat", line: { kind: "rollover" } });
    expect(rows[1]).toMatchObject({
      kind: "handoff",
      id: "handoff:segment:rov_0123456789abcdef:resume",
      snapshot: { checkpoint: "rov_0123456789abcdef", to_segment: "rov_0123456789abcdef" },
    });
    expect(rows[2]).toMatchObject({ kind: "chat", line: { kind: role === "main" ? "segment" : "supervision" } });
  }

  // Indexed rail with earlier owner inputs in segment 1 and segment "source" + items_rollover shows no marker for the brief and one diamond for the committed rollover.
  const ownerSeg1: Item = { id: "u0#0", seq: 1, ts: "2026-01-02T02:55:00Z", role: "user", kind: "text", text: "First segment request" };
  const ownerSeg2: Item = { id: "segment:source:u1#0", seq: 20, ts: "2026-01-02T03:00:00Z", role: "user", kind: "text", text: "Source segment request" };
  const replayItems = [ownerSeg1, ownerSeg2, ...items];
  const replayRows = withHandoffs(displayLines(chatLines(replayItems, { role: "main" }), []));
  const indexed = indexedNavTicks(
    { total: 2, inputs: [{ id: ownerSeg1.id, seq: ownerSeg1.seq }, { id: ownerSeg2.id, seq: ownerSeg2.seq }], history: "rollover-replay", logical_segments: 3 },
    chatRowLocator(replayRows.flatMap((row) => row.kind === "chat" ? [{ id: row.id, line: row.line }] : [])),
    replayItems,
  );
  const boundaries = replayRows.flatMap((row) => row.kind === "handoff"
    ? [{ id: row.id, segment: row.snapshot?.to_segment || segmentKey(row.item.id), seq: row.item.seq }]
    : []);
  expect(mergeRolloverBoundaries(indexed, boundaries)).toEqual([
    expect.objectContaining({ id: "seg:u0#0", ordinal: 1, preview: "First segment request" }),
    expect.objectContaining({ id: "seg:segment:source:u1#0", ordinal: 2, segment: "source", segmentStart: 2, preview: "Source segment request" }),
    { id: "handoff:segment:rov_0123456789abcdef:resume", lineId: "handoff:segment:rov_0123456789abcdef:resume", seq: 43, segment: "rov_0123456789abcdef", segmentStart: 3, boundaryOnly: true, preview: "" },
  ]);

  // Render Main's timeline rows and verify folded brief UI + committed handoff card.
  const rows = withHandoffs(displayLines(chatLines(items, { role: "main" }), []));
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    const draw = () => act(async () => {
      root.render(
        <ChatContext.Provider value={{ scope: "replay:", tasks: emptyTaskIndex(), subagents: [], lineStyle: "assistant" }}>
          {rows.map((row) => row.kind === "handoff"
            ? <div key={row.id} className="contents" data-line={row.id}><RolloverCard row={row} mid="box" sid="main" /></div>
            : row.kind === "chat"
              ? <ChatLineView key={row.id} line={row.line} mid="box" sid="main" isMain expandFold={async () => {}} />
              : null)}
        </ChatContext.Provider>,
      );
      await vi.dynamicImportSettled();
    });
    await draw();
    const brief = host.querySelector<HTMLElement>("[data-rollover-brief='done']")!;
    expect(brief).not.toBeNull();
    expect(brief.querySelector("button")?.textContent).toBe("交接摘要");
    expect(brief.querySelector("button")?.getAttribute("aria-expanded")).toBe("false");
    // Never mislabeled as Supervision / Task update and never leaks raw "Handoff saved." while collapsed.
    expect(brief.textContent).not.toContain("督办");
    expect(brief.textContent).not.toContain("待办更新");
    expect(brief.textContent).not.toContain("Handoff saved.");
    expect(host.querySelector("[data-supervision]")).toBeNull();
    // Committed handoff divider stands before the successor review.
    const divider = host.querySelector<HTMLElement>("[data-rollover]")!;
    expect(divider).not.toBeNull();
    expect(divider.textContent).toContain("上下文已用满，已自动切换会话");
    act(() => divider.querySelector("button")!.click());
    expect(divider.textContent).toContain("Check the result.");
    // Expanding the brief reveals the confirmation without raw protocol text or an empty Original input heading.
    act(() => brief.querySelector("button")!.click());
    expect(host.querySelector("[data-rollover-brief-trace]")?.textContent).toContain("Handoff saved.");
    expect(host.querySelector("[data-supervision-input]")).toBeNull();
    expect(brief.textContent).not.toContain("<persona-context");

    await initI18n("en");
    await draw();
    expect(host.querySelector("[data-rollover-brief='done'] > button")?.textContent).toBe("Handoff brief");
  } finally {
    act(() => root.unmount());
    host.remove();
    await initI18n(savedLang);
  }
});

it("handles legacy and new briefs, live pending intent, mixed owner replies saying Handoff saved., and normal supervision", async () => {
  forgetExpanded();
  const legacyId = "rov_1111222233334444";
  const newId = "rov_5555666677778888";
  const briefText = (id: string) => `<persona-context kind="context" title="Conversation continuity" checkpoint="${id}">\nPrepare a private handoff.\n</persona-context>`;
  const items: Item[] = [
    // Real owner turn whose assistant reply happens to say "Handoff saved." — must stay open (never classified by prose).
    { id: "u1#0", seq: 1, role: "user", kind: "text", text: "Save the note" },
    { id: "a1#0", seq: 2, role: "assistant", kind: "text", text: "Handoff saved." },
    // Normal supervision turn — stays SupervisionReportCard in Main.
    { id: "sup1#0", seq: 3, role: "user", kind: "text", text: "Checks passed", source: { kind: "supervision", turn_id: "relay-1" } },
    { id: "sup1a#0", seq: 4, role: "assistant", kind: "text", text: "Handoff saved." },
    // Legacy rollover brief (old node: kind=supervision + rov_<16 hex>) — folds cleanly, no divider.
    { id: "rov1#0", seq: 5, role: "user", kind: "text", text: briefText(legacyId), client_msg_id: `segment-once:${legacyId}`, source: { kind: "supervision", turn_id: legacyId } },
    { id: "rov1t#0", seq: 6, role: "assistant", kind: "thinking", text: "Evaluating active open items for the rollover brief." },
    { id: "rov1a#0", seq: 7, role: "assistant", kind: "text", text: "Handoff saved." },
    // New rollover brief (kind=rollover) still running — folds calmly as running, no divider.
    { id: "rov2#0", seq: 8, role: "user", kind: "text", text: briefText(newId), client_msg_id: `segment-once:${newId}`, source: { kind: "rollover", turn_id: newId } },
  ];
  const lines = chatLines(items, { role: "main", live: true });
  expect(lines.map((l) => l.kind)).toEqual(["segment", "segment", "rollover", "rollover"]);
  expect(lines[2]).toMatchObject({ kind: "rollover", live: false });
  expect(lines[3]).toMatchObject({ kind: "rollover", live: true });

  // A pending live session_rollover event BEFORE a successor item enters to_segment must NEVER synthesize a divider.
  const pendingLive = {
    checkpoint: newId, from_segment: "source", to_segment: newId,
    at: "2026-01-02T03:04:05Z", reason: "automatic rollover at 100% (800000/800000 tokens)",
    watermark: 8, sections: [{ key: "notes", text: "Pending" }],
  };
  const rowsWithoutCommit = withHandoffs(displayLines(lines, []), pendingLive);
  expect(rowsWithoutCommit.some((r) => r.kind === "handoff")).toBe(false);

  // Render in Main and verify every row's attribution.
  await import("./SupervisionReportCard");
  const host = document.createElement("div");
  document.body.append(host);
  const root = createRoot(host);
  try {
    await act(async () => {
      root.render(
        <ChatContext.Provider value={{ scope: "mixed:", tasks: emptyTaskIndex(), subagents: [], lineStyle: "assistant" }}>
          {lines.map((line) => <ChatLineView key={line.id} line={line} mid="box" sid="main" isMain expandFold={async () => {}} />)}
        </ChatContext.Provider>,
      );
      await vi.dynamicImportSettled();
    });
    expect(host.querySelectorAll("[data-user-bubble]")).toHaveLength(1);
    await vi.waitFor(() => expect(host.querySelectorAll("[data-supervision-report]")).toHaveLength(1));
    expect(host.querySelectorAll("[data-rollover-brief='done']")).toHaveLength(1);
    expect(host.querySelectorAll("[data-rollover-brief='running']")).toHaveLength(1);
    expect(host.querySelector("[data-rollover-brief='running'] > button")?.textContent).toBe("正在整理交接摘要…");
    // Owner reply + normal supervision reply stay visible; folded briefs' "Handoff saved." stays hidden.
    expect(host.querySelectorAll("[data-answer]")).toHaveLength(2);
    expect(host.textContent).not.toContain("Evaluating active open items");
  } finally {
    act(() => root.unmount());
    host.remove();
  }
});

// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { expect, it, vi } from "vitest";
import { displayLines } from "../../lib/feed";
import { clock } from "../../lib/format";
import { withHandoffs } from "../../lib/rollover";
import { chatLines } from "../../lib/chat-lines";
import { parseUserText } from "../../lib/turn-input";
import type { Item } from "../../lib/types";
import RolloverCard from "./RolloverCard";
import { forgetExpanded } from "./expanded";

const fullItem = vi.hoisted(() => vi.fn());
vi.mock("../../lib/api", async (orig) => ({ ...await orig<typeof import("../../lib/api")>(), fullItem }));
(globalThis as { IS_REACT_ACT_ENVIRONMENT?: boolean }).IS_REACT_ACT_ENVIRONMENT = true;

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

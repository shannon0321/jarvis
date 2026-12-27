import { expect, expectTypeOf, it } from "vitest";
import compatibility from "../../../spec/fixtures/wire/compatibility.json";
import requests from "../../../spec/fixtures/wire/interactions.json";
import itemEvents from "../../../spec/fixtures/wire/item_events.json";
import sessions from "../../../spec/fixtures/wire/sessions.json";
import type { InteractionRefWire } from "./request-state-wire";
import { sessionFromSummary } from "./session-entity";
import { SessionTextStreams } from "./session-text-streams";
import type {
  DecisionState, ExternalDecision, Interaction, InteractionResolvedWire, Session, SessionSummaryStateWire,
  SessionTextDeltaWire, SessionTextPatch, TurnBoundaryWire,
} from "./types";

function sample<T>(fixtures: readonly { name: string; input: unknown }[], name: string): T {
  return fixtures.find((fixture) => fixture.name === name)!.input as T;
}

it("applies anchored live observations and clears them with explicit empty text", () => {
  const stream = new SessionTextStreams();
  const snapshot = sample<SessionTextPatch>(itemEvents, "text_patch_snapshot");
  const suffix = sample<SessionTextPatch>(itemEvents, "text_patch_append");
  const clear = sample<SessionTextPatch>(itemEvents, "text_patch_clear");
  const legacy = sample<SessionTextDeltaWire>(itemEvents, "text_delta_legacy");
  for (const [event, text] of [[snapshot, legacy.text], [suffix, "hello world"], [clear, ""]] as const) {
    expect(stream.apply(event.session_id, event.offset, event.text, event.more)).toBe(text);
    expect(event).toMatchObject({ turn: 8, native_input_id: "native-input", client_msg_id: "fixture-input", input_seq: 21 });
  }
  expect(legacy).not.toHaveProperty("turn");
  const firstPart = sample<SessionTextPatch>(itemEvents, "text_patch_fragment");
  expect(stream.apply(firstPart.session_id, firstPart.offset, firstPart.text, firstPart.more)).toBeUndefined();
  expect(stream.apply(suffix.session_id, suffix.offset, suffix.text, suffix.more)).toBe("hello world");
});

it("keeps an admitted input position distinct from its native turn", () => {
  const started = sample<TurnBoundaryWire>(itemEvents, "turn_started");
  const ended = sample<TurnBoundaryWire>(itemEvents, "turn_ended");
  expect(started).toMatchObject({ type: "turn.started", turn: 9, input_seq: 21, client_msg_id: "fixture-input" });
  expect(ended).toMatchObject({ type: "turn.ended", turn: started.turn });
  expect(ended).not.toHaveProperty("input_seq");
  expect(ended).not.toHaveProperty("client_msg_id");
});

it("clears omitted compact state while keeping detail outside that projection", () => {
  type Summary = Session & SessionSummaryStateWire;
  const { sessions: [running] } = sample<{ sessions: Summary[] }>(sessions, "sessions_summary_state");
  const { sessions: [cleared] } = sample<{ sessions: Summary[] }>(sessions, "sessions_summary_cleared");
  const detail: Session = { ...running, queued: ["Next input"] };
  expect(running.workflow_progress?.agents_done).toBe(0);
  expect(running.session_id).toBe(cleared.session_id);
  expect(sessionFromSummary(detail, cleared)).toEqual({ ...cleared, queued: detail.queued });
});

it("keeps the confirmed Manager context projection with its native generation", () => {
  const { sessions: [, row] } = sample<{ sessions: Session[] }>(sessions, "session_turn_facets");
  expect(row.facets?.context_telemetry).toMatchObject({
    basis: "total",
    state: "effective",
    limit_tokens: 367000,
    used_tokens: 128450,
  });
  expect(row.facets?.native_context?.cycle).toBe(2);
  expect(row.facets?.native_context?.binding_fingerprint).toBe(row.facets?.context_binding?.fingerprint);
});

it("reads decision and interaction references independently of their presentation", () => {
  const { decisions: [linked, unlinked] } = sample<{ decisions: ExternalDecision[] }>(requests, "external_decision_references");
  expect(new Set([linked.id, linked.dedupe_key, linked.todo_id, linked.external_ref, linked.inbox_item_id]).size).toBe(5);
  expect(unlinked).not.toHaveProperty("todo_id");
  expect(unlinked).not.toHaveProperty("external_ref");
  expect(unlinked).not.toHaveProperty("inbox_item_id");

  const { interaction } = sample<{ interaction: Interaction }>(requests, "interaction_folded_decision");
  const resolved = sample<InteractionResolvedWire>(requests, "interaction_resolved");
  const current = sample<{ interaction: InteractionRefWire }>(requests, "interaction_question").interaction;
  const future = sample<{ interaction: InteractionRefWire }>(compatibility, "interaction_unknown_kind").interaction;
  expect(interaction).toMatchObject({ machine_id: "m1", session_id: "s1", folded_side: "s_side", reversible: false });
  expect(resolved).toEqual({ type: "interaction_resolved", id: current.id });
  expect(current).not.toHaveProperty("reversible");
  expect(future.kind).toBe("future_kind");
  expectTypeOf<"future_state">().toExtend<DecisionState>();
});

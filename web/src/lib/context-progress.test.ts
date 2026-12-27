import { expect, it } from "vitest";
import sessions from "../../../spec/fixtures/wire/sessions.json";
import { contextProgress } from "./context-progress";
import { sessionFromSnapshot } from "./session-entity";
import type { ContextTelemetry, Session } from "./types";

it("follows only confirmed Manager limits through start, rollover, compaction and an older peer", () => {
  const fixture = sessions.find((s) => s.name === "session_turn_facets")!.input as { sessions: Session[] };
  const row = fixture.sessions[1];
  const next = (reading: ContextTelemetry) => contextProgress(sessionFromSnapshot(row, {
    ...row, context_tokens: 800000, facets: { context_telemetry: reading },
  }));
  expect(next({ state: "awaiting_confirmation", limit_tokens: 900000 })).toMatchObject({ used: undefined, percent: undefined, pending: true, mismatch: false, label: "等待确认", compactLabel: "待确认" });
  expect(next({ state: "mismatch", used_tokens: 20000, limit_tokens: 80000 })).toMatchObject({ percent: undefined, pending: false, mismatch: true, label: "未匹配", compactLabel: "未匹配" });
  expect(next({ state: "effective", used_tokens: 0, limit_tokens: 300000 }).percent).toBe(0);
  expect(next({ state: "effective", used_tokens: 250000, limit_tokens: 240000, auto_compact_at_tokens: 367000, limit_kind: "main_rollover" }))
    .toMatchObject({ percent: 100, rollover: true, compacts: false, label: "准备换段", compactLabel: "换段" });
  expect(contextProgress(row)).toMatchObject({ percent: 35, limit: 367000, reading: { compact_boundary: { post_tokens: 120000 } } });
  expect(next({ used_tokens: 50000, context_window: 100000, compact_threshold_tokens: 90000 }).percent).toBeUndefined();
  expect(next({ used_tokens: 50000, limit_tokens: 250000 }).percent).toBe(20);
});

import { expect, it } from "vitest";
import { overviewBackgroundTasks, overviewContextReading } from "./session-overview-data";
import type { Session } from "./types";

it("fills each missing facet field without overriding a measured zero", () => {
  const session = {
    context_window: 250_000, context_tokens: 195_000,
    input_tokens: 8_000, cache_read_tokens: 187_000, cache_write_tokens: 0, output_tokens: 45_000,
    facets: { context_telemetry: { input_tokens: 0, output_tokens: 802, reasoning_tokens: 308 } },
  } as Session;
  expect(overviewContextReading(session)).toEqual({
    context_window: 250_000, used_tokens: 195_000, input_tokens: 0, cached_input_tokens: 187_000,
    cache_write_tokens: 0, output_tokens: 802, reasoning_tokens: 308,
  });
});

it("keeps an empty native generation separate from the previous session window", () => {
  const row = { context_window: 250000, facets: { context_telemetry: { state: "awaiting_confirmation" } } } as Session;
  expect(overviewContextReading(row).context_window).toBeUndefined();
});

it("keeps legacy shell tasks while native outcomes supersede stale rows", () => {
  const session = {
    background: [
      { id: "keep", kind: "shell", command: "/bin/bash -lc 'cd /work/example && make check'" },
      { id: "closed", kind: "shell", command: "make test" },
      { id: "monitor", kind: "monitor" },
    ],
    background_ended: [{ id: "ended", kind: "shell", command: "make build", exit_code: 1 }],
    facets: { background_tasks: { items: [{ id: "closed", kind: "async_command", title: "Check", status: "stopped", can_stop: false }] } },
  } as Session;
  expect(overviewBackgroundTasks(session).map(({ id, title, status }) => [id, title, status])).toEqual([
    ["closed", "Check", "stopped"], ["keep", "make check", "running"], ["ended", "make build", "failed"],
  ]);
});

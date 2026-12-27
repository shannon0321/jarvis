// The model and its thinking effort in English (#5032): Cindy's compact effort labels where there is little room. Persona's English
// "Very high" is "Extra" there and "Max" stays; the tooltip and the effort's own title keep the full name. The catalog is English
// before the modules load, as on an English page (some effort names are read once, at load).
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { initI18n } from "../../i18n";
import type { Session } from "../../lib/types";

await initI18n("en");
const { contextProgress, contextLabel } = await import("../../lib/context-progress");
const { pillEffort } = await import("../../lib/model-words");
const { ModelPill } = await import("./ModelPill");

it("says Extra for Very high and Max as it is, in the row only", () => {
  expect(pillEffort("xhigh")).toBe("Extra");
  expect(pillEffort("max")).toBe("Max");
  expect(pillEffort("high")).toBe("High");
  const html = renderToStaticMarkup(<ModelPill current={{ engine: "claude", provider: "gateway", model: "Opus 5.5", effort: "xhigh" }} onModel={() => {}} onLevel={() => {}} />);
  expect(html).toContain(">Extra</span>");
  expect(html).toContain('title="Claude Code · Opus 5.5 · gateway · Very high"');
  expect(html).toContain('aria-label="Select model. Current: Opus 5.5"');
  expect(html).toContain('aria-label="Select thinking effort. Current: Very high" title="Thinking effort · Very high"');
});

it("names exact context counts and status in the English ring tooltip", () => {
  const session = (telemetry: NonNullable<Session["facets"]>["context_telemetry"]): Session =>
    ({ machine_id: "m1", session_id: "s1", title: "Main", cwd: "/app", status: "idle", state: "idle", facets: { context_telemetry: telemetry } }) as Session;
  const name = (reading: Parameters<typeof session>[0]) => contextLabel(contextProgress(session(reading)));
  expect(name({ state: "effective", limit_kind: "main_rollover", used_tokens: 500, limit_tokens: 400 }))
    .toBe("Session info · Context · 500 / 400 tokens · New segment after this turn");
  expect(name({ state: "awaiting_confirmation", limit_tokens: 400 })).toContain("Pending");
  expect(name({ state: "mismatch", used_tokens: 200, limit_tokens: 400 })).toBe("Session info · Context · 200 tokens · Mismatch");
  expect(contextLabel(contextProgress({ ...session({ state: "effective", used_tokens: 100, limit_tokens: 400 }), compaction: { state: "running", started_at: "2026-12-27T00:00:00Z" } })))
    .toContain("100 / 400 tokens · Compacting");
});

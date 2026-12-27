// The model and its thinking effort in English (#5032): Cindy's compact effort labels where there is little room. Persona's English
// "Very high" is "Extra" there and "Max" stays; the tooltip and the effort's own title keep the full name. The catalog is English
// before the modules load, as on an English page (some effort names are read once, at load).
import { renderToStaticMarkup } from "react-dom/server";
import { expect, it } from "vitest";
import { initI18n } from "../../i18n";
import type { Session } from "../../lib/types";

await initI18n("en");
const { contextProgress } = await import("../../lib/context-progress");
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

it("shortens English context status labels for narrow bars while preserving full labels", () => {
  const session = (telemetry: NonNullable<Session["facets"]>["context_telemetry"]): Session =>
    ({ machine_id: "m1", session_id: "s1", title: "Main", cwd: "/app", status: "idle", state: "idle", facets: { context_telemetry: telemetry } }) as Session;
  expect(contextProgress(session({ state: "effective", limit_kind: "main_rollover", used_tokens: 500, limit_tokens: 400 }), true))
    .toMatchObject({ label: "Next segment", compactLabel: "Next" });
  expect(contextProgress(session({ state: "awaiting_confirmation", limit_tokens: 400 })))
    .toMatchObject({ label: "Pending", compactLabel: "Wait", pending: true });
  expect(contextProgress(session({ state: "mismatch", used_tokens: 200, limit_tokens: 400 })))
    .toMatchObject({ label: "Mismatch", compactLabel: "Check", mismatch: true });
  expect(contextProgress({ ...session({ state: "effective", used_tokens: 100, limit_tokens: 400 }), compaction: { state: "running", started_at: "2026-12-27T00:00:00Z" } }))
    .toMatchObject({ label: "Compacting", compactLabel: "Compact" });
});

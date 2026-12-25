import { describe, expect, it } from "vitest";
import {
  buildAgentFacets,
  buildEvidenceSnippet,
  matchesSearchScope,
  parseSearchQuery,
  sessionHarnessId,
  sessionHasError,
  sessionModelId,
  sessionProjectName,
  type EvalContext,
} from "./agent-chatlist-filter";
import { agentSearchHit, conditionCount, conditionValue, conditionValues, dropConditions, hasSearchOperators, toggleCondition } from "./agent-search";
import type { Machine, Session } from "./types";

const NOW = Date.parse("2026-11-09T12:00:00Z");

const machines: Machine[] = [
  { id: "gcp", name: "Cloud Dev", online: true },
  { id: "mac", name: "Mac Studio", online: true },
];

const mkSession = (id: string, patch: Partial<Session> = {}): Session => ({
  machine_id: "gcp",
  session_id: id,
  title: `Session ${id}`,
  cwd: "/workspace/persona",
  repo_root: "/workspace/persona",
  status: "working",
  state: "working",
  agent: "claude",
  model: "claude-opus-5-5",
  updated_at: "2026-11-09T10:00:00Z",
  last_text: "Finished running tests and updated the filter strip.",
  ...patch,
});

const baseCtx: EvalContext = {
  machines,
  pins: { spaces: [], sessions: ["gcp/s-pinned"] },
  interactions: [],
  now: NOW,
};

describe("session metadata extractors & facet building", () => {

  it("extracts harness, project, model, and error status", () => {
    const s1 = mkSession("s1", { agent: "claude-code", model: "claude-opus-5-5[1m]", repo_root: "/code/persona" });
    const s2 = mkSession("s2", { agent: "", launcher: "codex-gpt-5", model: "", repo_root: undefined, cwd: "/code/weather", turn_error: "rate_limited" });
    expect(sessionHarnessId(s1)).toBe("claude");
    expect(sessionProjectName(s1)).toBe("persona");
    expect(sessionModelId(s1)).toBe("opus 5.5 1M");
    expect(sessionHasError(s1)).toBe(false);

    expect(sessionHarnessId(s2)).toBe("codex");
    expect(sessionProjectName(s2)).toBe("weather");
    expect(sessionModelId(s2)).toBe("gpt-5");
    expect(sessionHasError(s2)).toBe(true);
  });

  it("keeps a gateway's routed model with its prefix", () => {
    expect(sessionModelId(mkSession("s", { model: "passthrough/route-gemini-4-carbon/gemini-4-carbon" }))).toBe("passthrough/route-gemini-4-carbon/gemini-4-carbon");
    expect(sessionModelId(mkSession("s", { model: "route-a/gemini-4-carbon" }))).toBe("route-a/gemini-4-carbon");
    expect(sessionModelId(mkSession("s", { model: "passthrough/claude-opus-5-5[1m]" }))).toBe("passthrough/claude-opus-5-5[1m]");
  });

  it("builds facet counts across harnesses, projects, models, machines, and pins", () => {
    const list = [
      mkSession("s-pinned", { agent: "claude", model: "claude-opus-5-5", repo_root: "/code/persona", machine_id: "gcp" }),
      mkSession("s2", { agent: "codex", model: "gpt-5", repo_root: "/code/persona", machine_id: "gcp" }),
      mkSession("s3", { agent: "claude", model: "gemini-4-argon-medium", repo_root: "/code/orca", machine_id: "mac" }),
    ];
    const facets = buildAgentFacets(list, machines, baseCtx.pins);
    expect(facets.pinned).toBe(1);
    expect(facets.harnesses.map((h) => [h.id, h.count])).toEqual([
      ["claude", 2],
      ["codex", 1],
    ]);
    expect(facets.projects.map((p) => [p.id, p.count])).toEqual([
      ["persona", 2],
      ["orca", 1],
    ]);
    expect(facets.machines.map((m) => [m.id, m.count])).toEqual([
      ["gcp", 2],
      ["mac", 1],
    ]);
  });

});

describe("structured inline query operators & search scopes", () => {
  it("parses machine:, project:, harness:, model:, state:, is:pinned, is:error, and since: operators", () => {
    const parsed = parseSearchQuery("machine:gcp project:persona harness:claude model:opus state:working is:pinned is:error since:24h filter bug");
    expect(parsed.machines).toEqual(["gcp"]);
    expect(parsed.projects).toEqual(["persona"]);
    expect(parsed.harnesses).toEqual(["claude"]);
    expect(parsed.models).toEqual(["opus"]);
    expect(parsed.states).toEqual(["working"]);
    expect(parsed.pinned).toBe(true);
    expect(parsed.hasErrors).toBe(true);
    expect(parsed.since).toBe("24h");
    expect(parsed.terms).toEqual(["filter", "bug"]);
    expect(parsed.text).toBe("filter bug");
  });

  it("isolates search scopes (title, conversation without tools, user, assistant, errors)", () => {
    const s = mkSession("s1", {
      title: "Refactor sidebar navigation",
      asks: "Should we keep the legacy grouping?",
      last_text: "Running `vitest`\nUpdated the filter bar component cleanly.",
      turn_error: "502 Bad Gateway from upstream model",
    });

    expect(matchesSearchScope(s, ["sidebar"], "title", baseCtx)).toBe(true);
    expect(matchesSearchScope(s, ["legacy"], "title", baseCtx)).toBe(false);

    // "conversation" (Without tools) strips "Running `vitest`" tool noise
    expect(matchesSearchScope(s, ["vitest"], "conversation", baseCtx)).toBe(false);
    expect(matchesSearchScope(s, ["component"], "conversation", baseCtx)).toBe(true);

    // "user" matches user questions/goals
    expect(matchesSearchScope(s, ["legacy"], "user", baseCtx)).toBe(true);
    expect(matchesSearchScope(s, ["Gateway"], "user", baseCtx)).toBe(false);

    // "assistant" matches model prose
    expect(matchesSearchScope(s, ["cleanly"], "assistant", baseCtx)).toBe(true);

    // "errors" matches sessions with errors
    expect(matchesSearchScope(s, ["Gateway"], "errors", baseCtx)).toBe(true);
  });

  it("builds role-attributed evidence snippets with highlighted match", () => {
    const s = mkSession("s1", {
      title: "Agent Tab Upgrade",
      goal: { objective: "Please add multi-select harness filter pills" } as Session["goal"],
      last_text: "Implemented composable filter bar and pinned rows.",
      asks: "Should the legacy grouping stay?",
      turn_error: "Connection reset by peer during stream",
    });
    // what the Agent said or asks finds it and is never quoted
    for (const word of ["composable", "legacy"]) expect([matchesSearchScope(s, [word], "all", baseCtx), buildEvidenceSnippet(s, word, "all", baseCtx)]).toEqual([true, null]);

    const userEv = buildEvidenceSnippet(s, "harness", "all", baseCtx);
    expect(userEv?.role).toBe("user");
    expect(userEv?.match.toLowerCase()).toBe("harness");

    const errEv = buildEvidenceSnippet(s, "peer", "errors", baseCtx);
    expect(errEv?.role).toBe("error");
    expect(errEv?.match.toLowerCase()).toBe("peer");
  });

  it("keeps an emoji whole where the text before the match is cut", () => {
    // the 28 units before the match start on the second unit of an emoji
    const ev = buildEvidenceSnippet(mkSession("s1", { goal: { objective: "xxxxx😀" + "y".repeat(27) + "needle" + "z".repeat(10) } as Session["goal"] }), "needle", "user", baseCtx);
    expect(ev?.before).toBe("…😀" + "y".repeat(27));
  });

  it("keeps an emoji whole where the text after the match is cut", () => {
    // the 52 units after the match end on the first unit of an emoji
    const ev = buildEvidenceSnippet(mkSession("s1", { goal: { objective: "needle" + "z".repeat(51) + "😀" + "tail" } as Session["goal"] }), "needle", "user", baseCtx);
    expect(ev?.after).toBe("z".repeat(51) + "😀…");
  });

  it("keeps an emoji whole where the errors scope's fallback line is cut", () => {
    // the fallback line is the error text cut at 90 units
    const ev = buildEvidenceSnippet(mkSession("s1", { turn_error: "e".repeat(89) + "😀" + "tail" }), "nothing-like-it", "errors", baseCtx);
    expect(ev?.match).toBe("e".repeat(89) + "😀");
  });
});

// ⌘K's match for an Agent (#6589): the list's operators narrow, then the name, the project or computer, what is inside.
describe("agentSearchHit", () => {
  const s = mkSession("a", { title: "Parser rewrite", machine_id: "mac", cwd: "/workspace/orca", repo_root: "/workspace/orca", branch: "fix-timeouts", last_text: "Retry after the socket closed" });
  const ctx: EvalContext = { ...baseCtx, pins: { spaces: [], sessions: [] } };
  const hit = (q: string) => agentSearchHit(s, q, ctx);

  it("ranks the name, then the project or computer, then what is inside", () => {
    expect(hit("parser").score).toBe(100);
    expect(hit("rewrite").score).toBe(80);
    expect(hit("orca").score).toBe(60);
    expect(hit("studio parser").score).toBe(60);
    expect(hit("socket").score).toBe(40);
    // found by what it said, which its row does not quote
    expect(hit("socket").snippet).toBeUndefined();
    expect(hit("fix-timeouts").score).toBe(40);
    expect(hit("orca nowhere").score).toBe(0);
  });

  it("narrows with the operators, which alone match at 30, and nothing typed matches at 1", () => {
    expect(hit("machine:studio").score).toBe(30);
    expect(hit("machine:cloud").score).toBe(0);
    expect(hit("project:orca socket").score).toBe(40);
    expect(hit("model:opus parser").score).toBe(100);
    expect(hit("is:pinned parser").score).toBe(0);
    expect(hit("").score).toBe(1);
  });

  it("tells a query with operators from plain words", () => {
    expect(hasSearchOperators("machine:mac")).toBe(true);
    expect(hasSearchOperators("parser is:error")).toBe(true);
    expect(hasSearchOperators("error handling")).toBe(false);
    expect(hasSearchOperators("state:bogus")).toBe(false);
    expect(hasSearchOperators("")).toBe(false);
  });
});

describe("⌘K's Filter writes the list's operators into the query (#6589)", () => {
  it("adds a condition after the words, takes it out when chosen again, any case", () => {
    expect(toggleCondition("parser", "machine", "box")).toBe("parser machine:box");
    expect(toggleCondition("parser machine:box", "machine", "mac")).toBe("parser machine:box machine:mac");
    expect(toggleCondition("parser Machine:BOX", "machine", "box")).toBe("parser");
    expect(toggleCondition("", "is", "pinned")).toBe("is:pinned");
  });
  it("keeps one time window", () => {
    expect(toggleCondition("since:24h parser", "since", "7d", true)).toBe("parser since:7d");
  });
  it("reads an operator's values and counts the operators, the words apart", () => {
    expect(conditionValues("parser machine:box project:blog machine:mac machine:", "machine")).toEqual(["box", "mac"]);
    expect(conditionCount("parser machine:box is:pinned")).toBe(2);
    expect(conditionCount("ratio 3:2")).toBe(0);
    expect(hasSearchOperators("since:7d")).toBe(true);
  });
  it("drops one operator's values, or every operator and leaves the words", () => {
    expect(dropConditions("parser machine:box project:blog machine:mac", "machine")).toBe("parser project:blog");
    expect(dropConditions("parser machine:box is:pinned since:7d crash")).toBe("parser crash");
  });
  it("offers only values an operator can spell", () => {
    expect(conditionValue("persona")).toBe(true);
    expect(conditionValue("My Project")).toBe(false);
    expect(conditionValue("")).toBe(false);
  });
});

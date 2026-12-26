import { describe, expect, it } from "vitest";
import { hasProof, proofPaths, shipped } from "./proof";
import type { Todo, TodoAgent } from "./todos";

const at = "2026-11-10T08:00:00Z";
const agent = (machine_id: string, session_id: string, cwd: string, patch: Partial<TodoAgent> = {}): TodoAgent => ({ machine_id, session_id, cwd, linked_at: at, ...patch });
const worker = agent("mac", "w", "/w/app");
/** A task with one criterion for each note, met as `by` recorded it. */
const task = (notes: { evidence?: string; by?: string }[], patch: Partial<Todo> = {}): Todo => ({
  id: "t", title: "Build it", created_at: at, updated_at: at, agents: [worker],
  supervision: { supervisor: "conv_main", done_when: notes.map((_, i) => `c${i}`), criteria: notes.map((note, i) => ({ criterion: `c${i}`, state: "met", ...note })) },
  ...patch,
});

describe("proofPaths", () => {
  it("reads a team's evidence on the computer of whoever recorded it, in its own directory", () => {
    const helper = agent("linux", "h", "/srv/app", { assignment: { title: "Server" } });
    const todo = task([
      { evidence: "截图 /w/app/qa/home.png 和 /w/app/qa/dark.png", by: "agent:mac/w" },
      { evidence: "Report: /srv/app/out/report.pdf", by: "agent:linux/h" },
      { evidence: "又看了一遍 /w/app/qa/home.png", by: "agent:mac/w" },
    ], { agents: [agent("mac", "w", "/w/app", { assignment: { title: "Web" } }), helper] });
    expect(proofPaths(todo)).toEqual([
      { mid: "mac", sid: "w", cwd: "/w/app", paths: ["/w/app/qa/home.png", "/w/app/qa/dark.png"] },
      { mid: "linux", sid: "h", cwd: "/srv/app", paths: ["/srv/app/out/report.pdf"] },
    ]);
  });

  it("takes the computer of whoever does the task where a conversation, the hub or nobody recorded it", () => {
    const todo = task([{ evidence: "见 /w/app/a.png", by: "supervisor:conv_main" }, { evidence: "见 /w/app/b.png", by: "judge" }, { evidence: "见 /w/app/c.png" }]);
    expect(proofPaths(todo)).toEqual([{ mid: "mac", sid: "w", cwd: "/w/app", paths: ["/w/app/a.png", "/w/app/b.png", "/w/app/c.png"] }]);
  });

  it("takes the computer of the supervisor Agent that looked", () => {
    const lead = agent("box", "lead", "/srv/review", { source: "leader" });
    const todo = task([{ evidence: "看过 /srv/review/shot.png", by: "supervisor:box/lead" }], { agents: [worker, lead] });
    expect(proofPaths(todo)).toEqual([{ mid: "box", sid: "lead", cwd: "/srv/review", paths: ["/srv/review/shot.png"] }]);
  });

  it("names nothing without a path, or without a computer to look on", () => {
    expect(proofPaths(task([{ evidence: "看过 PR 描述，单测通过", by: "agent:mac/w" }, {}]))).toEqual([]);
    // a path glued to a word is no path (replyPaths), and a note file is left to the link in the criteria list
    expect(proofPaths(task([{ evidence: "out=/w/app/a.png 和 /w/app/notes.md", by: "agent:mac/w" }]))).toEqual([]);
    expect(proofPaths(task([{ evidence: "见 /w/app/a.png", by: "supervisor:conv_main" }], { agents: [] }))).toEqual([]);
    expect(proofPaths({ ...task([]), supervision: undefined })).toEqual([]);
  });
});

describe("hasProof", () => {
  const bare: Todo = { id: "t", title: "Build it", created_at: at, updated_at: at, agents: [worker] };

  it("is there for checks, a delivery, a pull request or named files, and not otherwise", () => {
    expect(hasProof(bare)).toBe(false);
    expect(hasProof(task([{}]))).toBe(true);
    expect(hasProof({ ...bare, pr_url: "https://example.com/blog/pull/7" })).toBe(true);
    expect(hasProof({ ...bare, delivery: { state: "merged" } })).toBe(true);
    expect(hasProof({ ...bare, delivery: { state: "none" } })).toBe(false);
  });

  it("says live where it is live, and nothing of a task called off", () => {
    expect(shipped({ ...bare, delivery: { state: "live" } })?.state).toBe("live");
    expect(shipped({ ...bare, delivery: { state: "live" }, cancelled_at: at })).toBeNull();
    expect(shipped({ ...bare, delivery: { state: "pr" }, cancelled_at: at })).toBeNull();
  });
});

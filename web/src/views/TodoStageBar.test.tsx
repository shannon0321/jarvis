// Six code-task steps with aria-current="step"; general tasks hide them; how a PR/MR link is named (prLink).
// Missing or unknown stage kinds preserve the existing stage behavior. Finished work with nothing left to deploy
// (stage_done, #11590) ends with Done after the steps it went through.
import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { t } from "../i18n";
import { TODO_STAGES } from "../lib/todo-stage";
import { prLink } from "../lib/pr-link";
import { TodoStageBar } from "./TodoStageBar";

const html = (stage?: string, stageKind?: string, done?: boolean) =>
  renderToStaticMarkup(<TodoStageBar stage={stage} stageKind={stageKind} done={done} />);

/** Each step's state, in the order the bar draws them. */
function states(markup: string): Record<string, string> {
  return Object.fromEntries([...markup.matchAll(/data-stage="([\w-]+)" data-state="([\w-]+)"/g)].map((m) => [m[1], m[2]]));
}

function currentSteps(markup: string): string[] {
  return [...markup.matchAll(/data-stage="([\w-]+)"[^>]*aria-current="step"/g)].map((m) => m[1]);
}

describe("TodoStageBar", () => {
  it("draws nothing for absent, unknown or incorrectly cased stages", () => {
    expect(html()).toBe("");
    expect(html(undefined, "")).toBe("");
    expect(html("shipped")).toBe("");
    expect(html("PLAN")).toBe("");
  });

  it("hides general work from the first step through verification", () => {
    ["plan", "review", "verify", undefined, "shipped"].forEach((stage) => {
      expect(html(stage, "general")).toBe("");
    });
  });

  it("keeps the existing behavior for missing and unknown stage kinds", () => {
    const review = html("review", "code");
    expect(html("review", "")).toBe(review);
    expect(html("review", "future-kind")).toBe(review);
    expect(html("review", "GENERAL")).toBe(review);
    expect(html("shipped", "future-kind")).toBe("");
    expect(html(undefined, "code")).toBe("");
  });

  it("marks plan current when the hub sends it for code tasks awaiting approval", () => {
    const markup = html("plan", "code");
    expect(currentSteps(markup)).toEqual(["plan"]);
    expect(states(markup)).toEqual({ plan: "current", develop: "ahead", review: "ahead", merge: "ahead", deploy: "ahead", verify: "ahead" });
  });

  it("marks the steps before the current one done, the current one, and the rest ahead", () => {
    TODO_STAGES.forEach((stage, current) => {
      const markup = html(stage);
      expect(markup).toBe(html(stage, "code"));
      const steps = states(markup);
      expect(Object.keys(steps)).toEqual([...TODO_STAGES]);
      TODO_STAGES.forEach((s, i) => {
        expect(steps[s], `${stage} → ${s}`).toBe(i < current ? "done" : i === current ? "current" : "ahead");
      });
      expect(currentSteps(markup)).toEqual([stage]);
    });
  });

  it("is an ordered list of the six steps, in order and named", () => {
    const markup = html("review");
    expect(markup).toContain("<ol ");
    expect(markup).toContain('aria-label="' + t("todos.stage_label") + '"');
    const labels = ["stage_plan", "stage_develop", "stage_review", "stage_merge", "stage_deploy", "stage_verify"].map((k) => t(`todos.${k}`));
    const at = labels.map((label) => markup.indexOf(label));
    expect(at.every((i) => i >= 0)).toBe(true);
    expect([...at].sort((a, b) => a - b)).toEqual(at);
  });

  it("recognizes a terminal merge_requests segment across hosts, nested projects and URL suffixes", () => {
    const url = "http://review.example.org/group/subgroup/project/merge_requests/42/?view=diff#changes";
    const text = t("todos.stage_mr_n", { n: "42" });
    expect(prLink(url)).toEqual({ url, text, label: t("todos.stage_pr_label", { pr: text, host: "review.example.org" }) });
    expect(prLink("https://github.com/group/project/merge_requests/42?view=diff#changes")?.text).toBe(text);
    const pr = t("todos.stage_pr_n", { n: "7" });
    expect(prLink("https://example.com/project/pulls/7/")?.text).toBe(pr);
    expect(prLink("https://example.com/project/issues/7")?.text).toBe(pr);
    expect(prLink("https://example.com/not_merge_requests/7")?.text).toBe(pr);
  });

  it("names a PR address without a number just PR, and links nothing but http(s)", () => {
    expect(prLink("https://example.com/merge_requests")?.text).toBe(t("todos.stage_pr"));
    ["javascript:alert(1)", "data:text/html,x", "ftp://example.com/project/merge_requests/42", "not a url"].forEach((url) => expect(prLink(url)).toBeNull());
  });

  it("ends finished work with Done after the steps it went through, none of them current", () => {
    const markup = html("develop", "code", true);
    expect(states(markup)).toEqual({ plan: "done", develop: "done", done: "done" });
    expect(currentSteps(markup)).toEqual([]);
    expect(markup).toContain(t("todos.stage_done"));
    // Review, Merge, Deploy and Verified never happened: they are not drawn, let alone ticked.
    [t("todos.stage_review"), t("todos.stage_deploy"), t("todos.stage_verify")].forEach((label) => expect(markup).not.toContain(label));
    expect(markup.indexOf(t("todos.stage_develop"))).toBeLessThan(markup.indexOf(t("todos.stage_done")));
  });

  it("ends a merged change with nothing to deploy with Done after Merge", () => {
    const markup = html("merge", "code", true);
    expect(Object.keys(states(markup))).toEqual(["plan", "develop", "review", "merge", "done"]);
    expect(Object.values(states(markup)).every((state) => state === "done")).toBe(true);
  });

  it("draws no finished bar for general work, nor without a stage, and the open bar when not done", () => {
    expect(html("develop", "general", true)).toBe("");
    expect(html(undefined, "code", true)).toBe("");
    const open = html("develop", "code", false);
    expect(open).toBe(html("develop", "code"));
    expect(currentSteps(open)).toEqual(["develop"]);
  });
});

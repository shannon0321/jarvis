// @vitest-environment jsdom
import { act } from "react";
import { createRoot } from "react-dom/client";
import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it, vi } from "vitest";
import { t } from "../../i18n";
import type { ContextTelemetry, Session } from "../../lib/types";
import { type Bar, PageBar } from "../../ui/PageHead";
import { SessionOverview } from "./SessionOverview";

function renderOverview(session: Session): string {
  return renderToStaticMarkup(
    <SessionOverview
      id="ov-test"
      session={session}
      machineName="devbox"
      children={[]}
    />,
  );
}

describe("SessionOverview harness parity", () => {
  const session: Session = {
    machine_id: "m1", session_id: "s1", title: "Example session",
    cwd: "/work/project", repo_root: "/work/project", branch: "deploy",
    status: "idle", model: "example-model", effort: "xhigh",
  };

  /** What the meter says: the share, the numbers beside it, the sentence under it, and each row that is a part of the bar. */
  function meter(html: string) {
    const box = document.createElement("div");
    box.innerHTML = html;
    const context = box.querySelector("[data-overview-context]")!;
    const width = (el: Element) => Number.parseFloat((el as HTMLElement).style.width);
    const rows = [...context.querySelectorAll("[data-overview-segment]")].map((row) => [row.getAttribute("data-overview-segment"), ...[...row.querySelectorAll("dd")].map((dd) => dd.textContent)]);
    return {
      share: context.querySelector("strong")?.textContent, now: context.querySelector("[role=progressbar]")?.getAttribute("aria-valuenow"),
      numbers: context.querySelector("strong")?.nextElementSibling?.textContent, outlook: context.querySelector("[data-overview-outlook]")?.textContent,
      bar: [...context.querySelectorAll("[data-overview-segment-fill]")].map((el) => [el.getAttribute("data-overview-segment-fill"), Math.round(width(el))]),
      parts: rows.filter((row) => row[2]), beside: rows.filter((row) => !row[2]).map((row) => row.slice(0, 2)),
    };
  }
  it("measures an Agent against where its CLI compacts, and promises nothing where that is not known", () => {
    const at = (reading: Partial<ContextTelemetry>) => meter(renderOverview({ ...session, agent: "claude", facets: { context_telemetry: { used_tokens: 80_000, context_window: 200_000, ...reading } } }));
    expect(at({ limit_tokens: 160_000, compact_threshold_tokens: 160_000 })).toMatchObject({ share: "50% 已用", numbers: "80K / 160K", outlook: "还剩 80K，满了会自动压缩", bar: [["used", 50]], parts: [] });
    expect(at({ limit_tokens: 200_000 })).toMatchObject({ share: "40% 已用", numbers: "80K / 200K", outlook: "还剩 120K" });
    // full is said in words: 170K of 160K is no hundred percent of anything
    expect(at({ used_tokens: 170_000, limit_tokens: 160_000, compact_threshold_tokens: 160_000 })).toMatchObject({ share: "已用满，马上自动压缩", now: "100", numbers: undefined, outlook: undefined });
    expect(at({ used_tokens: 200_000, limit_tokens: 200_000 })).toMatchObject({ share: "已用满", now: "100", numbers: undefined, outlook: undefined });
    // Antigravity counts its answer into the context, so the answer is a part of the bar. A turn can run past the limit:
    // the bar is full then, and its parts are parts of what is in it. It is not called full a token too early
    const agy = (used: number, cached: number) => at({ used_tokens: used, limit_tokens: 450_000, compact_threshold_tokens: 450_000, context_window: 1_048_576, input_tokens: 3_000, cached_input_tokens: cached, output_tokens: 1_500 });
    expect(agy(247_500, 243_000)).toEqual({
      share: "55% 已用", now: "55", numbers: "247.5K / 450K", outlook: "还剩 202.5K，满了会自动压缩", beside: [],
      bar: [["cached", 54], ["input", 1], ["output", 0]], parts: [["cached", "243K", "54.0%"], ["input", "3K", "0.7%"], ["output", "1.5K", "0.3%"]],
    });
    expect(agy(449_900, 445_400)).toMatchObject({ share: "99% 已用", outlook: "还剩 100，满了会自动压缩" });
    expect(agy(495_026, 490_526)).toMatchObject({ share: "已用满，马上自动压缩", now: "100", numbers: undefined, outlook: undefined,
      parts: [["cached", "490.5K", "99.1%"], ["input", "3K", "0.6%"], ["output", "1.5K", "0.3%"]] });
    // a Manager from before the limit: the count is still true, a share would be a guess
    expect(at({})).toMatchObject({ share: undefined, now: undefined, outlook: undefined });
  });

  it("lists parts that add up to the bar: categories while they fit, else the last request, and what neither names", () => {
    const categories = (messages: number) => [
      { key: "tools", label_kind: "tool_definitions", tokens: 80_000, exact: false }, { key: "messages", label_kind: "messages", tokens: messages, exact: false },
      { key: "free", label_kind: "free_space", tokens: 400_000, exact: false, allocation: "free" }, { key: "reserve", label_kind: "autocompact_buffer", tokens: 33_000, exact: false, allocation: "buffer" }];
    const at = (messages: number) => meter(renderOverview({ ...session, agent: "claude", facets: { context_telemetry: {
      used_tokens: 340_000, limit_tokens: 850_000, compact_threshold_tokens: 850_000, context_window: 1_000_000, input_tokens: 0, cached_input_tokens: 340_000, output_tokens: 481, segments: categories(messages) } } }));
    const fits = at(230_000);
    expect(fits.parts).toEqual([["tool_definitions", "≈80K", "9.4%"], ["messages", "≈230K", "27.1%"], ["unattributed", "≈30K", "3.5%"]]);
    expect(fits.bar.reduce((sum, [, width]) => sum + Number(width), 0)).toBe(40);
    expect(fits.beside).toEqual([["cached", "340K"], ["input", "0"], ["output", "481"]]);
    // estimates that come to more than was measured explain nothing
    expect(at(300_000)).toMatchObject({ parts: [["cached", "340K", "40.0%"], ["input", "0", "0.0%"]], beside: [["output", "481"]] });
  });

  it("keeps ended shell tasks folded and estimates of the transcript out of the meter", () => {
    const html = renderOverview({
      ...session, agent: "agy",
      context_breakdown: { source: "estimated", tool_outputs: 176_300 },
      background_ended: [{ id: "ordinary", kind: "shell", command: "cd /work && false", started_at: "2026-01-01T00:00:00Z" }],
      facets: { context_telemetry: { used_tokens: 349_000, limit_tokens: 900_000, input_tokens: 0, cached_input_tokens: 349_000, output_tokens: 481 } },
    });
    expect(html).toContain("data-overview-runtime");
    expect(html).toContain('data-overview-effort="xhigh"');
    expect(html).toContain("example-model");
    expect(html).toContain("deploy");
    expect(html).not.toContain('data-overview-segment="tool_outputs"');
    expect(html).not.toContain("ordinary");
    expect(html).not.toContain("cd /work");
  });

  it("displays a measured count without inventing a window or reusing cumulative tokens", () => {
    const html = renderOverview({ ...session, agent: "claude", output_tokens: 120_000,
      facets: { context_telemetry: { used_tokens: 42_000 } } });
    expect(html).toContain("42K");
    expect(html).not.toContain('role="progressbar"');
    expect(html).toContain('data-overview-segment="total_output"');
    expect(html).not.toContain('data-overview-segment="output"');
  });

  it("keeps deferred tools out of the meter and exposes native inventory", () => {
    const html = renderOverview({ ...session, facets: { context_telemetry: {
      used_tokens: 559_100, context_window: 800_000, compact_threshold_tokens: 720_000, limit_tokens: 720_000,
      segments: [
        { key: "messages", label_kind: "messages", tokens: 332_100, exact: false },
        { key: "tools", label_kind: "mcp_tools_deferred", allocation: "deferred", tokens: 68_600, exact: false,
          item_count: 1, items: ["example__lookup"] },
      ],
    } } });
    expect(html).toContain("559.1K / 720K");
    expect(html).toContain("332.1K");
    expect(html).toContain('data-overview-segment-fill="messages"');
    expect(html).not.toContain('data-overview-segment-fill="mcp_tools_deferred"');
    expect(html).toContain("68.6K");
    expect(html).toContain("160.9K");
    expect(html).toContain('aria-expanded="false"');
  });

  it("puts running tasks first and folds all finished tasks", async () => {
    const tasks = Array.from({ length: 5 }, (_, i) => ({
      id: String(i), kind: "async_command" as const, title: `Example task ${i}`, detail_command: `cd /work && echo ${i}`,
      status: i === 4 ? "running" as const : "completed" as const, duration_ms: 2500, can_stop: false,
    }));
    const scope = globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean };
    const previous = scope.IS_REACT_ACT_ENVIRONMENT;
    scope.IS_REACT_ACT_ENVIRONMENT = true;
    const container = document.createElement("div");
    const root = createRoot(container);
    try {
      await act(async () => root.render(<SessionOverview id="test" machineName="devbox" children={[]}
        session={{ ...session, facets: { background_tasks: { items: tasks } } }} />));
      const section = container.querySelector("[data-overview-background]")!;
      expect(section.querySelector("[data-overview-task]")?.getAttribute("data-overview-task")).toBe("running");
      expect(section.querySelectorAll("[data-overview-task]")).toHaveLength(1);
      await act(async () => section.querySelector("button")!.click());
      expect(section.querySelectorAll("[data-overview-task]")).toHaveLength(5);
      expect(section.querySelector("details code")?.textContent).toBe("$ cd /work && echo 4");
    } finally {
      await act(async () => root.unmount());
      scope.IS_REACT_ACT_ENVIRONMENT = previous;
    }
  });

  it("leads back to its Agent from its head, to the team and the side sessions, and on a phone changes the name", async () => {
    const scope = globalThis as typeof globalThis & { IS_REACT_ACT_ENVIRONMENT?: boolean };
    const previous = scope.IS_REACT_ACT_ENVIRONMENT;
    scope.IS_REACT_ACT_ENVIRONMENT = true;
    const container = document.createElement("div");
    const root = createRoot(container);
    const does = { close: vi.fn(), team: vi.fn(), sides: vi.fn() };
    const show = (page: Bar, team = {}) => act(async () => root.render(
      <PageBar.Provider value={page}>
        <SessionOverview id="test" session={session} machineName="devbox" children={[]} {...team} />
      </PageBar.Provider>));
    const rows = () => [...container.querySelectorAll<HTMLButtonElement>("[data-overview-more] button")];
    try {
      const bar = { name: t("chat-chatview.session_overview"), under: "Release worker", back: does.close };
      await show(bar);
      expect(rows()).toEqual([]);
      act(() => container.querySelector<HTMLButtonElement>("header [data-page-back]")!.click());
      expect(does.close).toHaveBeenCalledOnce();
      await show(bar, { team: { needs: false, onToggle: does.team }, sides: { count: 2, needs: true, onToggle: does.sides } });
      expect(rows().map((row) => [row.textContent, row.querySelector('[data-state="needs_you"]') !== null])).toEqual([[t("chat-chatview.team"), false], [t("chat-chatview.side_sessions_count", { count: 2 }), true]]);
      act(() => rows().forEach((row) => row.click()));
      expect([does.team, does.sides].map((fn) => fn.mock.calls.length)).toEqual([1, 1]);
      await show({ ...bar, phone: {} });
      expect(container.querySelector("[data-page-back]")?.textContent).toBe("Release worker");
      expect(rows().map((row) => row.textContent)).toEqual([t("chat-chatview.rename")]);
      await act(async () => rows()[0].click());
      await act(async () => vi.dynamicImportSettled());
      expect(document.querySelector('[role="dialog"] input')).not.toBeNull();
    } finally {
      await act(async () => root.unmount());
      scope.IS_REACT_ACT_ENVIRONMENT = previous;
    }
  });
});

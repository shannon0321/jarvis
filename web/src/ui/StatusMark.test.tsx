import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { STATE_LABEL, stateName } from "../lib/state-labels";
import type { AgentState } from "../lib/types";
import { markOf, StatusMark, type MarkShape } from "./StatusMark";

const ALL = Object.keys(STATE_LABEL) as AgentState[];

describe("state → mark", () => {
  it("draws waiting in the background as a still clock, apart from working (#6045)", () => {
    const mark = renderToStaticMarkup(<StatusMark state="working" waiting />);
    expect(mark).toContain('aria-label="等待中"');
    expect(mark).toContain('width="12"');
    expect(mark).not.toContain("busy");
    expect(renderToStaticMarkup(<StatusMark state="idle" waiting />)).toContain('data-shape="wait"');
    expect(renderToStaticMarkup(<StatusMark state="idle" />)).toContain('data-shape="blank"');
  });
  it("draws each state with the shape and color it is known by", () => {
    const want: Record<AgentState, [MarkShape, string]> = {
      working: ["arc", "var(--status-working)"],
      needs_you: ["alert", "var(--status-needs)"],
      unread: ["dot", "var(--status-unread)"],
      idle: ["blank", "var(--status-idle)"],
      unknown: ["dot", "var(--status-idle)"],
      offline: ["ring", "var(--status-offline)"],
    };
    for (const st of ALL) expect([markOf(st).shape, markOf(st).color]).toEqual(want[st]);
  });

  it("keeps the states apart by shape, not only by color", () => {
    const shapes = (["working", "needs_you", "unread", "idle", "offline"] as const).map((s) => markOf(s).shape);
    expect(new Set(shapes).size).toBe(shapes.length);
  });

  it("draws only the working mark as a precision ring track with a turning arc (30 of 100)", () => {
    const arc = renderToStaticMarkup(<StatusMark state="working" />);
    expect(arc).toContain("<svg");
    expect(arc).toContain('stroke-opacity="0.2"');
    expect(arc).toContain('stroke-dasharray="30 70"');
    expect(arc).toContain('pathLength="100"');
    for (const st of ALL.filter((s) => s !== "working")) expect(renderToStaticMarkup(<StatusMark state={st} />)).not.toContain("stroke-dasharray");
  });

  it("says the state to a screen reader, or stays out of the way when a label sits beside it", () => {
    for (const st of ALL) expect(renderToStaticMarkup(<StatusMark state={st} />)).toContain(`role="img" aria-label="${STATE_LABEL[st]}"`);
    const quiet = renderToStaticMarkup(<StatusMark state="working" label={false} />);
    expect(quiet).toContain('aria-hidden="true"');
    expect(quiet).not.toContain("aria-label");
  });

  it("takes its size from tokens: sm for dense rows, md otherwise", () => {
    expect(renderToStaticMarkup(<StatusMark state="idle" size="sm" />)).toContain('data-size="sm"');
    expect(renderToStaticMarkup(<StatusMark state="idle" />)).toContain('data-size="md"');
    expect(renderToStaticMarkup(<StatusMark state="idle" />)).not.toMatch(/width:|height:/);
  });
});

describe("a finished turn nobody has looked at (#9751, #14447)", () => {
  it("draws Just finished and Finished, not opened as the dot of what is unread, each under its own word", () => {
    const unopened = renderToStaticMarkup(<StatusMark state="idle" unopened />);
    expect(unopened).toContain('data-shape="dot"');
    expect(unopened).not.toContain("<svg");
    expect(unopened).toContain('data-state="unopened"');
    expect(unopened).toContain("--mark-color:var(--status-unread)");
    expect(unopened).toContain(`aria-label="${stateName("unopened")}"`);
    // Just finished's word wins while it lasts, Awaiting Reply's over both
    const finished = renderToStaticMarkup(<StatusMark state="idle" finished unopened />);
    expect(finished).toContain('data-state="just_finished"');
    expect(finished).toContain(`aria-label="${stateName("just_finished")}"`);
    expect(renderToStaticMarkup(<StatusMark state="idle" awaiting unopened />)).toContain('data-state="awaits_reply"');
    expect(renderToStaticMarkup(<StatusMark state="idle" awaiting />)).not.toContain("--status-unread");
  });

  it("leaves every other state as it is", () => {
    expect(renderToStaticMarkup(<StatusMark state="unread" unopened />)).toContain('data-state="unread"');
    expect(renderToStaticMarkup(<StatusMark state="offline" unopened />)).toContain('data-shape="ring"');
    expect(renderToStaticMarkup(<StatusMark state="working" unopened />)).toContain("<svg");
    expect(renderToStaticMarkup(<StatusMark state="idle" />)).toContain("--mark-color:var(--status-idle)");
  });
});

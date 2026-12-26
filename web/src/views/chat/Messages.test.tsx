import { renderToStaticMarkup } from "react-dom/server";
import { describe, expect, it } from "vitest";
import type { UserMessage } from "../../lib/timeline-types";
import type { Injected } from "../../lib/types";
import { InjectedHint, PeerMessage, keepLineBreaks } from "./Messages";

describe("PeerMessage", () => {
  it("draws the sender and its words as Markdown", () => {
    const text = "**web branch rebased onto master**\n\nChecks pass.\n\n- **Why:** master changed the mock file";
    const msg = { id: "p1", text, images: [], contexts: [], from: "worker-1" } as unknown as UserMessage;
    const html = renderToStaticMarkup(<PeerMessage msg={msg} />);
    expect(html).toContain("来自 worker-1");
    expect(html).toContain("<strong>web branch rebased onto master</strong>");
    expect(html).toMatch(/<li[^>]*>.*<strong>Why:<\/strong>/s);
    expect(html).not.toContain("**");
  });

  it("keeps a single line break as a break", () => {
    expect(keepLineBreaks("Report is in /tmp/r.md\nAll checks pass.\n\n- a\n- b")).toBe("Report is in /tmp/r.md  \nAll checks pass.\n\n- a  \n- b");
    const msg = { id: "p2", text: "Report is in /tmp/r.md\nAll checks pass.", images: [], contexts: [], from: "docs" } as unknown as UserMessage;
    expect(renderToStaticMarkup(<PeerMessage msg={msg} />)).toMatch(/r\.md<br\/?>/);
  });
});

describe("InjectedHint", () => {
  const draw = (injected: Partial<Injected>) =>
    renderToStaticMarkup(<InjectedHint msg={{ id: "i1", text: "", images: [], injected: { line: "Nightly check", ...injected } } as unknown as UserMessage} sid="s" />);

  // its marks cannot be pressed, so none is the brand's orange (DESIGN_SYSTEM.md 2.1): amber needs you, violet runs by itself
  it("colours its mark by what it means", () => {
    for (const [injected, icon, tone] of [
      [{ kind: "task_notice", state: "needs" }, "ask", "text-attention"],
      [{ kind: "followup", state: "wake" }, "bell", "text-ai"],
      [{ kind: "followup", state: "daily" }, "clock", "text-ink-3"],
    ] as const) {
      const html = draw(injected);
      expect(html).toMatch(new RegExp(`data-icon="${icon}"[^>]*class="[^"]*\\b${tone}\\b`));
      expect(html).not.toMatch(/text-accent(?!-)/);
    }
  });

  it("gives only a pill that can be pressed a finger's room", () => {
    expect(draw({ kind: "followup", state: "daily", detail: "Read the mail" })).toMatch(/<button[^>]*\btouch-hit\b/);
    expect(draw({ kind: "followup", state: "daily" })).not.toContain("touch-hit");
  });
});

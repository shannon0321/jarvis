import { describe, expect, it } from "vitest";
import { renderToStaticMarkup } from "react-dom/server";
import { agentId, isMarked, MARKED_AGENTS, markId } from "../lib/agent-kind";
import { AgentMark, SessionMark } from "./AgentMark";
import { ProviderMark } from "./model-panel/ProviderMark";

const draw = (agent: string | undefined, props: Partial<Parameters<typeof AgentMark>[0]> = {}) => renderToStaticMarkup(<AgentMark agent={agent} size={14} {...props} />);
// the image's address: an <img src> or a mask's url() (Vite inlines files this small as data URIs, so it is the whole file)
const src = (html: string) => /(?:src="|url\(&quot;)(.+?)(?:"|&quot;)/.exec(html)?.[1];

describe("AgentMark", () => {
  it("draws each known agent's own image, no two alike", () => {
    const sources = MARKED_AGENTS.map((a) => src(draw(a)));
    expect(sources.every(Boolean)).toBe(true);
    expect(new Set(sources).size).toBe(MARKED_AGENTS.length);
    expect(draw("")).toBe(draw("claude")); // Claude Code reports nothing
    expect(draw("claude-code")).toBe(draw("claude"));
    expect(MARKED_AGENTS).toEqual(["claude", "codex", "agy"]);
  });

  it("draws the one-color marks as templates in the text color and Claude in its own brand color", () => {
    for (const a of MARKED_AGENTS.filter((x) => x !== "claude")) {
      const html = draw(a);
      expect(html).toContain("bg-current");
      expect(html).toContain("mask");
      expect(html).not.toContain("<img");
    }
    expect(draw("claude")).toContain("<img");
    expect(draw("codex")).toContain("text-ink-2"); // read in light and dark: the text color, not a fixed one
    expect(draw("codex", { className: "text-current" })).not.toContain("text-ink-2");
  });

  it("gives Antigravity's other names its mark everywhere while the id stays as reported", () => {
    expect(agentId("antigravity")).toBe("antigravity");
    expect(isMarked("antigravity")).toBe(false);
    const aliases = ["antigravity", "antigravity-cli", "Google Antigravity"];
    expect(aliases.map((a) => markId(a))).toEqual(["agy", "agy", "agy"]);
    for (const alias of aliases) {
      const html = draw(alias);
      expect(html).toContain('data-agent-mark="agy"');
      expect(html).toContain('aria-label="Antigravity CLI"');
      expect(src(html)).toBe(src(draw("agy")));
    }
    const provider = renderToStaticMarkup(<ProviderMark engine="antigravity" />);
    expect(provider).toContain('data-agent-mark="agy"');
    expect(provider).not.toContain('data-agent-mark="generic"');
    expect(renderToStaticMarkup(<ProviderMark engine="omp" />)).toContain('data-agent-mark="generic"');
  });

  it("says which agent it is, in the interface language", () => {
    expect(draw("claude")).toContain('role="img"');
    expect(draw("claude")).toContain('aria-label="Claude Code"');
    expect(draw("agy")).toContain('aria-label="Antigravity CLI"');
  });

  it("is only decoration where the text beside it names the agent", () => {
    const html = draw("codex", { decorative: true });
    expect(html).toContain('aria-hidden="true"');
    expect(html).not.toContain("aria-label");
    expect(html).not.toContain("role=");
  });

  it("draws a crisp inset letter tile for an agent with no mark, in the same box", () => {
    for (const [agent, label, letter] of [["omp", "Oh My Pi", "O"], ["amp", undefined, "A"], ["pi", undefined, "P"], ["opencode", undefined, "O"], ["cursor", undefined, "C"]] as const) {
      const html = draw(agent, { label });
      expect(html).toContain('data-agent-mark="letter"');
      expect(html).toContain("ring-line/60");
      expect(html).toContain(`>${letter}</span>`);
      expect(html).not.toContain("<img");
      expect(html).toContain("width:14px;height:14px");
    }
    expect(draw("omp")).toContain('aria-label="omp"');
    expect(draw("omp", { label: "Oh My Pi" })).toContain('aria-label="Oh My Pi"');
  });

  it("keeps every mark in a box of the size asked, centred, whatever its shape", () => {
    for (const a of [...MARKED_AGENTS, "antigravity", "omp"]) {
      const html = draw(a, { size: 18 });
      expect(html).toMatch(/^<span [^>]*class="relative inline-flex shrink-0 items-center justify-center/);
      expect(html).toContain("width:18px;height:18px");
    }
  });

  it("draws each mark at its share of the box", () => {
    const inner = (a: string) => Number(/width:(\d+)px/.exec(draw(a, { size: 32 }).replace("width:32px;height:32px", ""))?.[1]);
    expect(MARKED_AGENTS.map(inner)).toEqual([32, 32, 32]);
  });
});

describe("AgentMark's client (#6390)", () => {
  it("badges the command line's mark with </>, and says so", () => {
    for (const a of ["claude", "codex", "agy"]) {
      const html = draw(a, { surface: "cli" });
      expect(html).toContain('data-agent-badge="cli"');
      expect(html).toContain('data-agent-surface="cli"');
    }
    expect(draw("claude", { surface: "cli" })).toContain('aria-label="Claude Code（命令行版）"'); // tests run in zh-Hans
    expect(draw("codex", { surface: "desktop" })).toContain('aria-label="Codex（桌面版）"');
  });

  it("draws the desktop app's mark and an unknown client's as before, with no badge", () => {
    expect(draw("codex", { surface: "desktop" })).not.toContain("data-agent-badge");
    expect(draw("codex")).not.toContain("data-agent-badge");
    expect(draw("codex")).toContain('aria-label="Codex"');
  });

  it("keeps the badge compact and readable on the smallest marks without covering the glyph", () => {
    const side = (size: number) => Number(/data-agent-badge="cli"[^>]*width:(\d+)px/.exec(draw("codex", { surface: "cli", size }))?.[1]);
    expect(side(13)).toBe(7);
    expect(side(14)).toBe(8);
    expect(side(16)).toBe(9);
  });
});

describe("SessionMark", () => {
  it("badges a session whose agent runs on the command line", () => {
    expect(renderToStaticMarkup(<SessionMark s={{ agent: "codex", agent_surface: "cli" }} size={14} />)).toBe(draw("codex", { surface: "cli" }));
    expect(renderToStaticMarkup(<SessionMark s={{ agent: "codex", agent_surface: "web" }} size={14} />)).toBe(draw("codex"));
  });

  it("is the mark of the session's agent", () => {
    const html = renderToStaticMarkup(<SessionMark s={{ agent: "agy" }} size={14} />);
    expect(html).toBe(draw("agy"));
    expect(renderToStaticMarkup(<SessionMark s={{ agent: "pi", source_kind: "runtime" }} size={14} />)).toContain('data-agent-mark="letter"');
    expect(renderToStaticMarkup(<SessionMark s={{ agent: "claude", source_kind: "codex_history" }} size={14} />)).toBe(draw("codex"));
    expect(renderToStaticMarkup(<SessionMark s={{ agent: "dsh", agent_label: "DSH" }} size={14} />)).toContain('aria-label="DSH"');
  });
});

describe("AgentMark's label (#8142)", () => {
  it("draws the mark its label names for an agent with none of its own, and keeps an agent's own mark", () => {
    expect(src(draw("acme", { label: "Claude Code" }))).toBe(src(draw("claude")));
    expect(src(draw("acme", { label: "Antigravity · Official" }))).toBe(src(draw("agy")));
    expect(src(draw("codex", { label: "Antigravity" }))).toBe(src(draw("codex")));
    expect(draw("acme", { label: "Cursor" })).toContain('data-agent-mark="letter"');
  });
});

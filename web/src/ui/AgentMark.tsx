// The mark of the agent that runs in a row, a header, a pane or a launcher (#3391): drawn as the owner publishes it, like
// BrandMark (CLAUDE.md: brand marks are not redrawn), in a fixed box so a column of rows lines up, centred, at the share
// of the box its shape takes. Next to the state dot, never in its place. The one-color marks are templates drawn in
// the text color, so they read in light and dark and in a selected button; Claude keeps its coral.
// An agent with no mark of its own (a compatible CLI, a runtime, whatever else herdr reports) draws its first
// letter on a plain tile of the same box.
//
// Where each mark comes from (also in AGENTS/THIRD_PARTY_NOTICES.md). Simple Icons (SI) releases the files under CC0; the
// marks stay their owners' trademarks and are shown only to say which agent a row is.
//   claude    SI 16.36.0 `claude.svg` (source claude.ai), coral #D97757 as in apple/…/Brands/brand-claude
//   codex     OpenAI Blossom, github.com/openai/openai-cookbook `chatgpt-blossom-black.svg`, as apple/…/Brands/brand-openai
//   agy       Lobe Icons 1.104.0 Antigravity monochrome mark
import { t } from "../i18n";
import { agentLetter, agentName, isMarked, markId, sessionAgent, type AgentSurface, type MarkedAgent } from "../lib/agent-kind";
import { cx } from "./atoms";
import { Icon } from "./icons";
import claudeMark from "./brands/claude.svg";
import codexMark from "./brands/codex.svg";
import agyMark from "./brands/agy.svg?no-inline";

// `fit`: the share of the box the mark is drawn at. Round and full-bleed shapes fill it; a square or a tall one is
// pulled in so it does not look bigger than its neighbours (iOS: `Theme.Brand.optical`).
const MARKS: Record<MarkedAgent, { src: string; template?: boolean; fit: number }> = {
  claude: { src: claudeMark, fit: 1 },
  codex: { src: codexMark, template: true, fit: 1 },
  agy: { src: agyMark, template: true, fit: 1 },
};

/**
 * `agent` is what the node reports ("" is Claude Code); `label` the runtime's own name for an agent the app does not
 * know, whose mark is drawn when it names an agent that has one (a runtime's provider named "Antigravity", markId); `surface`
 * the client it runs in (#6390): the command line's mark carries a </> badge on its lower right, the desktop app's
 * none. `size` is the box. The mark says what it is (role=img, "Claude Code, command line"); `decorative` for a place
 * that names the agent in text right beside it.
 */
export function AgentMark({ agent, label, surface, size = 14, decorative, className }: { agent?: string; label?: string; surface?: AgentSurface; size?: number; decorative?: boolean; className?: string }) {
  const id = markId(agent, label);
  const agentNamed = agentName(agent, label);
  const name = markName(id, agent, label, surface);
  const a11y = decorative ? { "aria-hidden": true as const } : { role: "img" as const, "aria-label": name };
  const box = cx("relative inline-flex shrink-0 items-center justify-center", className ?? "text-ink-2");
  const badge = surface === "cli" && <CliBadge size={size} />;
  if (id === "unknown" && !label?.trim()) {
    return <span {...a11y} data-agent-mark="generic" className={box}><Icon name="agent" size={size} /></span>;
  }
  if (!isMarked(id)) {
    return (
      <span {...a11y} data-agent-mark="letter" data-agent-surface={surface} className={box} style={{ width: size, height: size }}>
        <span
          aria-hidden
          className="flex items-center justify-center bg-inset font-semibold leading-none ring-1 ring-inset ring-line/60"
          style={{ width: Math.round(size * 0.92), height: Math.round(size * 0.92), borderRadius: Math.max(3, Math.round(size * 0.28)), fontSize: Math.max(8, Math.round(size * 0.58)) }}
        >
          {agentLetter(agentNamed)}
        </span>
        {badge}
      </span>
    );
  }
  const { src, template, fit } = MARKS[id];
  const px = Math.round(size * fit);
  const mask = `url("${src}") center / contain no-repeat`;
  return (
    <span {...a11y} data-agent-mark={id} data-agent-surface={surface} className={box} style={{ width: size, height: size }}>
      {template ? (
        <span aria-hidden className="block bg-current" style={{ width: px, height: px, mask, WebkitMask: mask }} />
      ) : (
        <img src={src} alt="" aria-hidden width={px} height={px} style={{ width: px, height: px }} />
      )}
      {badge}
    </span>
  );
}

/**
 * The command line's badge (#6390): </> on a compact keycap tile at the mark's lower right, crisp surface and border
 * so it reads cleanly in light and dark without obscuring the brand glyph down to 13 px launcher marks.
 */
function CliBadge({ size }: { size: number }) {
  const side = Math.max(7, Math.round(size * 0.54));
  return (
    <span
      aria-hidden
      data-agent-badge="cli"
      className="pointer-events-none absolute flex items-center justify-center rounded-[2.5px] bg-surface text-ink ring-1 ring-line-strong"
      style={{ width: side, height: side, right: -Math.round(side * 0.32), bottom: -Math.round(side * 0.28) }}
    >
      <svg viewBox="0 0 12 12" width={side - 1} height={side - 1} fill="none" stroke="currentColor" strokeWidth={1.65} strokeLinecap="round" strokeLinejoin="round">
        <path d="M3.8 3.7 1.6 6l2.2 2.3M8.2 3.7 10.4 6 8.2 8.3M6.8 2.8 5.2 9.2" />
      </svg>
    </span>
  );
}

/** What a mark says it is: the agent's name, with the client it runs in ("Codex, command line"). */
function markName(id: string, agent?: string, label?: string, surface?: AgentSurface): string {
  const fallback = isMarked(id) ? t(`agent-mark.${id}`) : undefined;
  const named = agentName(agent, label?.trim() || fallback);
  return surface ? t("agent-mark.with_surface", { agent: named, surface: t(`agent-mark.surface_${surface}`) }) : named;
}

/** The mark of a session's agent. */
export function SessionMark({ s, ...rest }: { s: Parameters<typeof sessionAgent>[0] } & Omit<Parameters<typeof AgentMark>[0], "agent" | "label" | "surface">) {
  return <AgentMark {...sessionAgent(s)} {...rest} />;
}

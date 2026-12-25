// Sticky 32px live summary strip for the right column when the middle screen focuses a specific Agent.
// Never renders on Main Chat (enforced by both `agent` prop and `conversationRole`).
// Still component (fixed 32px / 44px touch, zero height animation) so the unified tree's Glide engine
// glides it and the tree together in one 440ms DEPTH transaction.
import { useMemo } from "react";
import { t } from "../../i18n";
import { foregroundTools, liveStripSummary, type LiveStripSummary } from "../../lib/agent-live-summary";
import { conversationRole, isAgentRole } from "../../lib/conversation-role";
import { useInspectorChat } from "../../lib/inspector-chat";
import { openInspector } from "../../lib/panel";
import { getSession, useStore } from "../../lib/store";
import { workDuration } from "../../lib/work-groups";
import { cx, Spinner, useNow } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { turnPhaseWords } from "../chat/WorkGroup";
import type { AgentRef } from "./rail-context";

/** Hook returning the focused Agent's live strip summary, or null when Main Chat is focused or no Agent session exists. */
export function useAgentLiveSummary(agent?: AgentRef): { key: string; summary: LiveStripSummary } | null {
  const session = useStore((s) => {
    if (!agent) return undefined;
    const row = getSession(agent.mid, agent.sid);
    return isAgentRole(conversationRole(s, agent.mid, agent.sid, row)) ? row : undefined;
  });
  const chat = useInspectorChat(agent?.mid, agent?.sid);
  const fgTools = useMemo(() => foregroundTools(chat?.items, session), [chat?.items, session]);
  const phase = session?.facets?.turn_phase ?? (session?.facets?.start_phase === "first_turn_sent" ? "submitting" : session?.starting ? "starting" : undefined);
  const phaseText = turnPhaseWords(phase);
  const needsTick = Boolean(
    session && (
      fgTools.some((tool) => tool.startedAt !== undefined)
      || Boolean(session.activity_at)
      || Boolean(session.wait)
      || Boolean(session.background_waiting)
    ),
  );
  const now = useNow(1000, needsTick);
  return useMemo(() => {
    if (!agent || !session) return null;
    return {
      key: `${agent.mid}/${agent.sid}`,
      summary: liveStripSummary(session, fgTools, now, phaseText),
    };
  }, [agent, session, fgTools, now, phaseText]);
}

function ElapsedTag({ since }: { since: number }) {
  const now = useNow(1000);
  const text = workDuration(Math.max(0, now - since), { minimumSeconds: 0 });
  return <span data-live-elapsed className="min-w-[3.5ch] shrink-0 text-right font-mono text-submeta text-ink-3 tabular-nums">{text}</span>;
}

/** Shared one-line telemetry content rendered inside AgentLiveStrip (desktop rail) and RailStrip (1024px/390px fold). */
export function AgentStripContent({ summary }: { summary: LiveStripSummary }) {
  const { contextPercent, contextTone, compacting, foreground, backgroundActive, subagentsActive } = summary;
  const chipTone = contextTone === "danger"
    ? "bg-red-tint text-red"
    : contextTone === "warn"
      ? "bg-amber/15 text-attention"
      : "bg-field text-ink-2";

  const counts: string[] = [];
  if (backgroundActive > 0) counts.push(t("cockpit.inspector_bg_count", { count: backgroundActive }));
  if (subagentsActive > 0) counts.push(t("cockpit.inspector_subagent_count", { count: subagentsActive }));

  return (
    <>
      {contextPercent != null && (
        <span data-live-context className={cx("shrink-0 rounded-chip px-1.5 py-0.5 text-submeta leading-none font-medium tabular-nums", chipTone)}>
          {`${contextPercent}%`}
        </span>
      )}
      {compacting ? (
        <span className="flex min-w-0 flex-1 items-center gap-1.5 text-ink">
          <Spinner size={11} className="shrink-0 text-status-working" />
          <span className="min-w-0 truncate">{t("chat-runningstatusbar.compacting")}</span>
        </span>
      ) : foreground ? (
        <span className="flex min-w-0 flex-1 items-center gap-1.5">
          {foreground.kind === "terminal" ? (
            <span aria-hidden className="size-1.5 shrink-0 rounded-full bg-amber" />
          ) : foreground.waiting ? (
            <Icon name="clock" size={12} className="shrink-0 text-status-waiting" />
          ) : (
            <Spinner size={11} className="shrink-0 text-status-working" />
          )}
          <span className={cx("min-w-0 truncate", foreground.waiting ? "text-ink-2" : "font-medium text-ink", foreground.kind === "tool" && "font-mono text-submeta")} title={foreground.text}>
            {foreground.text}
          </span>
          {!foreground.waiting && foreground.startedAt !== undefined && <ElapsedTag since={foreground.startedAt} />}
        </span>
      ) : (
        <span className="min-w-0 flex-1 truncate text-ink-3">
          {counts.length > 0 ? t("cockpit.inspector_title") : t("cockpit.inspector_idle")}
        </span>
      )}
      {counts.length > 0 && (
        <span data-live-counts className="shrink-0 whitespace-nowrap text-submeta text-ink-3 tabular-nums">
          {counts.join(" · ")}
        </span>
      )}
      <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />
    </>
  );
}

/** Sticky 32px live summary strip rendered as the first unit of TaskBrief / MissionRail when an Agent is focused.
 *  Strictly hidden on Main Chat. Once shown for a focused Agent, stays mounted without flickering between commands. */
export function AgentLiveStrip({ agent }: { agent?: AgentRef }) {
  const live = useAgentLiveSummary(agent);
  if (!live) return null;
  return (
    <div
      data-agent-live-strip
      data-flip="agent-live-strip"
      data-sticky-unit=""
      className="sticky top-0 z-10 flex h-8 shrink-0 border-b border-line/70 bg-canvas [@media(pointer:coarse)]:h-11"
    >
      <button
        type="button"
        data-rail-stop
        data-agent-live-open
        aria-label={t("cockpit.inspector_open")}
        onClick={() => openInspector()}
        className="flex h-full min-w-0 flex-1 items-center gap-2 px-3.5 text-left text-label transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover active:bg-hover-2"
      >
        <span key={live.key} className="ck-swap flex min-w-0 flex-1 items-center gap-2" style={{ animationDuration: "120ms" }}>
          <AgentStripContent summary={live.summary} />
        </span>
      </button>
    </div>
  );
}

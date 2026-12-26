// What a task waits for, under its name: a row for each task or Agent it waits on (lib/wait-chain.ts), the worst first, each
// leading to it. It lies flat on the ground of what is under way, and nothing beside a row says once more that it opens.
// In a narrow band, by its own width and not the window's (the column drags down to a phone's width), the word of work
// under way goes: the blue arc has said it.
import type { ReactNode } from "react";
import { t } from "../../i18n";
import { runsOn } from "../../lib/agent-runs";
import { ownTitle, useAgentTitle } from "../../lib/agent-title";
import { openAgentBeside, openTask } from "../../lib/handoff";
import { litBy } from "../../lib/lit";
import { stateName } from "../../lib/state-labels";
import { staticRunsLine } from "../../lib/unified-tree";
import type { WaitChain as Chain, WaitState, WaitUpstream } from "../../lib/wait-chain";
import { lasted } from "../../lib/waits";
import { AgentMark, SessionMark } from "../../ui/AgentMark";
import { cx } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Mark } from "./Row";
import "./unified-tree.css";

/** What a mark says, in a word, for whoever cannot see it. */
export function waitStateWord(state: WaitState): string | undefined {
  if (state === "unknown") return undefined;
  if (state === "done") return t("cockpit.finished");
  if (state === "undone") return t("lib-todos.review_cancelled");
  const names = { needs: "needs_you", failed: "failed", live: "working", handed: "working", waits: "waiting", away: "offline", agent: "idle" } as const;
  return stateName(names[state]);
}

/** Its name: a task's title, an Agent's as its row in the sidebar has it. */
export function useWaitTitle(item: WaitUpstream): string {
  const ref = item.kind === "agent" ? item.agent : undefined;
  const named = useAgentTitle(ref?.mid, ref?.sid ?? "");
  return item.kind === "agent" ? ownTitle(named ?? item.title) : item.title;
}

/** Where a press on it leads, none where only a name is known, and the task it lights under the pointer. */
export function waitTarget(item: WaitUpstream): { open?: () => void; lit: readonly string[] } {
  if (item.kind === "task") return { open: () => openTask(item.todoId, item.title), lit: [item.todoId] };
  const { agent, on } = item;
  return { open: agent && (() => openAgentBeside(agent.mid, agent.sid)), lit: on ? [on.id] : [] };
}

/** The word at the end of its row, where its mark does not say enough; `low` goes where the band is narrow. */
function endWord(item: WaitUpstream): { text: string; tone: string; low?: boolean } | undefined {
  if (item.kind === "task" && item.ending) return { text: item.ending, tone: "text-red" };
  if (item.state === "needs") return { text: stateName("needs_you"), tone: "font-medium text-attention" };
  if (item.state === "failed") return { text: stateName("failed"), tone: "text-red" };
  if (item.state === "done") return { text: t("cockpit.finished"), tone: "text-green" };
  if (item.state === "live" || item.state === "handed") return { text: stateName("working"), tone: "ut-wait-low text-ink-3", low: true };
  return undefined;
}

/** What there is to know of it, in a line under its name: that it ended without being done, who does it, the task it is on
 *  or what it runs on. */
function Context({ item }: { item: WaitUpstream }) {
  const doer = item.kind === "task" ? item.worker : undefined;
  const named = useAgentTitle(doer?.mid, doer?.sid ?? "");
  let logo: ReactNode, words = "", tone = "";
  if (item.kind === "agent") {
    const { session, on } = item;
    logo = session && <SessionMark s={session} size={12} decorative />;
    words = on ? t("cockpit.wait_in", { title: on.title }) : session ? staticRunsLine(runsOn({ cwd: session.cwd ?? "" }, session, "")) : "";
  } else if (item.broken) {
    [words, tone] = [t("cockpit.wait_ended"), "text-red"];
  } else if (item.byMain) {
    [logo, words] = [<Icon name="main" size={12} />, t("cockpit.with_main")];
  } else if (doer) {
    logo = doer.session ? <SessionMark s={doer.session} size={12} decorative /> : <AgentMark agent={doer.agent} size={12} decorative />;
    words = ownTitle(named ?? doer.title);
  } else if (item.parent) {
    words = t("cockpit.wait_in", { title: item.parent });
  }
  if (!logo && !words) return null;
  return (
    <span data-blocker-context className="mt-0.5 flex min-w-0 items-center gap-1.5 text-label leading-4 text-ink-3">
      {logo}<span className={cx("min-w-0 truncate", tone)}>{words}</span>
    </span>
  );
}

/** One of them: its mark, its name, a line on it, and a word where the mark does not say enough. */
function Blocker({ item }: { item: WaitUpstream }) {
  const title = useWaitTitle(item), { open, lit } = waitTarget(item), word = endWord(item);
  const broken = item.kind === "task" && item.broken;
  // said once: by the word at the end where there is one that stays, else by the mark
  const spoken = word && !word.low ? undefined : waitStateWord(item.state);
  const tip = [title, item.kind === "task" && item.parent && t("cockpit.wait_in", { title: item.parent })].filter(Boolean).join("\n");
  const shape = "ut-wait grid w-full min-h-10 items-start gap-x-2.5 px-2.5 py-2 text-left pointer-coarse:min-h-11";
  const body = (
    <>
      <span {...spoken ? { role: "img", "aria-label": spoken } : { "aria-hidden": true }}><Mark state={item.state} calm={item.state !== "live"} /></span>
      <span className="min-w-0">
        <span data-blocker-title className={cx("block truncate text-meta leading-5 font-medium", broken ? "text-ink-3 line-through" : "text-ink")}>{title}</span>
        <Context item={item} />
      </span>
      {word && <span data-blocker-end aria-hidden={word.low} className={cx("ut-wait-end truncate text-label leading-5", word.tone)}>{word.text}</span>}
    </>
  );
  if (!open) return <div data-blocker={item.key} title={tip} className={shape}>{body}</div>;
  return (
    <button type="button" data-rail-stop data-blocker={item.key} title={tip} onClick={open} {...litBy(lit, "rail")}
      className={cx(shape, "rounded-[8px] transition-colors duration-(--dur-touch) focus-ring-inset hover:bg-hover-2 active:bg-hover-2")}>{body}</button>
  );
}

export function WaitChain({ chain: { waitingOn, since }, now }: { chain: Chain; now: number }) {
  if (!waitingOn.length) return null;
  const broke = waitingOn.some(({ state }) => state === "failed");
  const waited = lasted(since, now);
  return (
    <section data-wait-chain aria-label={t("cockpit.waiting_on")} className="@container mx-2.5 mb-2 rounded-[12px] bg-(--rail-tint) p-1">
      <p className="flex items-center gap-1.5 px-2.5 pt-1.5 pb-1 text-label text-ink-3">
        <Icon name={broke ? "alertCircle" : "clock"} size={12} className={cx("shrink-0", broke && "text-red")} />
        <span className="min-w-0 truncate tabular-nums">{t("cockpit.waiting_on")}{waitingOn.length > 1 && ` · ${waitingOn.length}`}</span>
        {waited && <span className="ml-auto shrink-0 pl-2 tabular-nums">{waited}</span>}
      </p>
      <ul className="ut-waits">{waitingOn.map((item) => <li key={item.key}><Blocker item={item} /></li>)}</ul>
    </section>
  );
}

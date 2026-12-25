import { useState, type ReactNode } from "react";
import { formatNumber, t } from "../../i18n";
import { contextShare, sessionContextCompacting } from "../../lib/context-usage";
import { errorText } from "../../lib/api";
import { ago, baseName } from "../../lib/format";
import { formatTokens as abbreviateTokens } from "../../lib/tokens";
import { overviewContextReading } from "../../lib/session-overview-data";
import type { Session } from "../../lib/types";
import { Collapse, cx, toast, useNow } from "../../ui/atoms";
import { Chevron } from "../../ui/icons/IconTurn";

export const overviewRow = "flex min-h-8 min-w-0 items-center gap-2.5 text-meta";
export const overviewButton = "rounded-control text-left hover:bg-hover focus-ring-inset [@media(pointer:coarse)]:min-h-11";
export const overviewHeading = "text-meta font-medium text-ink-2";

const formatTokens = (tokens: number) => abbreviateTokens(tokens, 1);

const blue = "bg-[var(--usage-input)]";
const green = "bg-[var(--usage-cache-read)]";
const purple = "bg-[var(--usage-cache-write)]";
const orange = "bg-[var(--usage-output)]";
const neutral = "bg-ink-3/60";

function category(kind: string): { label: string; color: string; description?: string } | undefined {
  switch (kind) {
    case "messages": return { label: t("chat-sessionoverview.messages"), color: blue };
    case "system_tools": return { label: t("chat-sessionoverview.system_tools"), color: orange };
    case "mcp_tools": return { label: t("chat-sessionoverview.mcp_tools"), color: green, description: t("chat-sessionoverview.mcp_description") };
    case "memory_files": return { label: t("chat-sessionoverview.memory_files"), color: neutral, description: t("chat-sessionoverview.memory_description") };
    case "skills": return { label: t("chat-sessionoverview.skills"), color: purple, description: t("chat-sessionoverview.skills_description") };
    case "system_prompt": return { label: t("chat-sessionoverview.system_prompt"), color: neutral };
    case "mcp_instructions": return { label: t("chat-sessionoverview.mcp_instructions"), color: neutral };
    case "custom_agents": return { label: t("chat-sessionoverview.custom_agents"), color: neutral };
    case "mcp_tools_deferred": return { label: t("chat-sessionoverview.mcp_deferred"), color: neutral };
    case "system_tools_deferred": return { label: t("chat-sessionoverview.system_deferred"), color: neutral };
    case "tool_definitions": return { label: t("chat-sessioninsights.breakdown_tools_and_mcp"), color: green };
    case "tool_outputs": return { label: t("chat-sessioninsights.breakdown_tool_outputs"), color: orange };
    case "unattributed": return { label: t("chat-sessionoverview.unattributed"), color: purple };
  }
}

function OverviewDisclosure({ label, count, children }: { label: string; count: number; children: ReactNode }) {
  const [open, setOpen] = useState(false);
  return (
    <div>
      <button type="button" aria-expanded={open} onClick={() => setOpen(!open)}
        className={cx(overviewRow, overviewButton, "w-full px-1 text-ink-2")}>
        <Chevron open={open} size={14} className="text-ink-3" />
        <span className="min-w-0 flex-1 truncate">{label}</span>
        <span className="shrink-0 tabular-nums">{formatNumber(count)}</span>
      </button>
      <Collapse open={open} lazy>{children}</Collapse>
    </div>
  );
}

function inventoryOf(parts: readonly { item_count?: number; items?: string[] }[]) {
  return {
    count: parts.reduce((sum, part) => sum + (part.item_count ?? 0), 0),
    names: parts.flatMap((part) => part.items ?? []),
  };
}

function Inventory({ label, count, names }: { label: string; count: number; names: string[] }) {
  if (count === 0 || names.length === 0) return null;
  return (
    <OverviewDisclosure label={label} count={count}>
      <ul className="space-y-1 pb-2 pl-6 text-label text-ink-3">
        {names.map((name, index) => <li key={index} className="truncate" title={name}>{name}</li>)}
        {count > names.length && <li>{t("chat-sessionoverview.more_items", { count: count - names.length })}</li>}
      </ul>
    </OverviewDisclosure>
  );
}

interface ContextPart { key: string; label_kind?: string; label: string; color: string; tokens: number; exact?: boolean; description?: string }

/** `inBar`: the row is a part of the bar, in its colour there, with its share of `full` where that is known. */
function ContextRow({ part, inBar, full }: { part: ContextPart; inBar?: boolean; full?: number }) {
  const { label, tokens, description } = part;
  return (
    <div className="overview-context-row grid min-h-6 items-baseline gap-x-2" data-overview-segment={part.label_kind ?? part.key}>
      <dt className="flex min-w-0 items-center gap-2 text-ink-2" title={description ?? label}>
        <span className={cx("size-2.5 shrink-0 rounded-[3px]", inBar && part.color)} aria-hidden="true" />
        <span className={cx("min-w-0 truncate", description && "underline decoration-dotted decoration-ink-3/60 underline-offset-4")}>{label}</span>
      </dt>
      <dd className="text-right text-ink-2" title={part.exact ? formatNumber(tokens) : t("chat-sessionoverview.estimate_title")}>
        {!part.exact && "≈"}{formatTokens(tokens)}
      </dd>
      <dd className="text-right text-ink-3">
        {full && formatNumber(tokens / full, { style: "percent", minimumFractionDigits: 1, maximumFractionDigits: 1 })}
      </dd>
    </div>
  );
}

export function OverviewContext({ session, lastCompacted, onCompact, compactDisabled, rules, openRule }: {
  session: Session;
  lastCompacted?: string;
  onCompact?: () => Promise<unknown>;
  compactDisabled?: boolean;
  rules: readonly string[];
  openRule: (path: string) => void;
}) {
  const [pending, setPending] = useState(false);
  const [breakdownOpen, setBreakdownOpen] = useState(false);
  const last = session.compaction?.state === "done" ? session.compaction.finished_at : undefined;
  const compactedAt = last && Date.parse(last) >= Date.parse(lastCompacted ?? last) ? last : lastCompacted;
  const now = useNow(60_000, Boolean(compactedAt));
  const reading = overviewContextReading(session);
  const compacting = sessionContextCompacting(session);
  if (!Object.values(reading).some((value) => value != null) && session.output_tokens == null && !onCompact && !compacting && !compactedAt && !rules.length) return null;

  const used = reading.used_tokens;
  const limit = reading.limit_tokens || undefined; // where it is full: the Manager's word, never worked out here
  // a long turn can run past the limit: the bar is full then, and its parts are parts of what is in it
  const full = limit && Math.max(limit, used ?? 0);
  const share = used != null && limit ? contextShare(used, limit) : undefined;
  const compacts = Boolean(reading.compact_threshold_tokens); // known to compact by itself once it is full
  // in words once it is full: a turn can run past the limit, and no figures of that make a hundred percent
  const said = share == null ? undefined : share < 100 ? t("chat-sessionoverview.used", { percent: share }) : t(compacts ? "chat-sessionoverview.full_compacts" : "chat-sessionoverview.full");
  const shareTone = share == null ? "text-ink" : share >= 90 ? "text-red" : share >= 80 ? "text-attention" : "text-ink";
  const singleFill = share != null && share >= 90 ? "bg-red" : share != null && share >= 80 ? "bg-amber" : blue;

  const segments = (reading.segments ?? []).flatMap((part) => {
    const display = category(part.label_kind);
    return display ? [{ ...part, ...display }] : [];
  });
  const deferred = segments.filter((part) => part.allocation === "deferred");
  const occupied = segments.filter((part) => !part.allocation || part.allocation === "used");
  const counter = (key: string, tokens: number | undefined, label: string, color: string): ContextPart[] => tokens == null ? [] : [{ key, tokens, label, color, exact: true }];
  const sent = [
    ...counter("cached", reading.cached_input_tokens, t("chat-sessionoverview.cached"), green),
    ...counter("input", reading.input_tokens, t("chat-sessionoverview.input"), blue),
    ...counter("cache_write", reading.cache_write_tokens, t("chat-sessionoverview.cache_write"), purple),
  ];
  const answered = counter("output", reading.output_tokens, t("chat-sessionoverview.output"), orange);
  const sum = (parts: ContextPart[]) => parts.reduce((total, part) => total + part.tokens, 0);
  // What the context is made of: its categories, else the last request, with its answer where the CLI counts that too.
  // Only what fits in the measured context explains it. What is left is named, so that the rows add up to the bar.
  const named = used == null ? [] : [occupied, [...sent, ...answered], sent].find((parts) => sum(parts) > 0 && sum(parts) <= used) ?? [];
  const rest = named.length > 0 && used != null ? used - sum(named) : 0;
  const inBar: ContextPart[] = rest <= 0 ? named :
    [...named, { key: "unattributed", label: t("chat-sessionoverview.unattributed"), color: neutral, tokens: rest, exact: named.every((part) => part.exact) }];
  const beside = [
    ...sent, ...answered,
    ...counter("reasoning", reading.reasoning_tokens, t("chat-sessionoverview.reasoning"), purple),
    ...(reading.output_tokens == null ? counter("total_output", session.output_tokens, t("chat-sessionoverview.total_output"), orange) : []),
  ].filter((part) => !named.some((other) => other.key === part.key));
  const mcp = inventoryOf(segments.filter((part) => part.label_kind === "mcp_tools" || part.label_kind === "mcp_tools_deferred"));
  const memory = inventoryOf(segments.filter((part) => part.label_kind === "memory_files"));
  const skills = inventoryOf(segments.filter((part) => part.label_kind === "skills"));
  const hasBreakdown = inBar.length > 0 || deferred.length > 0 || beside.length > 0
    || (mcp.count > 0 && mcp.names.length > 0) || (memory.count > 0 && memory.names.length > 0)
    || (skills.count > 0 && skills.names.length > 0) || rules.length > 0;

  const ahead = compacting ? t("chat-sessioninsights.compacting") : used != null && limit && used < limit
    ? t(compacts ? "chat-sessionoverview.left_compacts" : "chat-sessionoverview.left", { tokens: formatTokens(limit - used) }) : undefined;
  const lastCompact = compactedAt && t("chat-sessionoverview.last_compact", { time: ago(compactedAt, now) });
  const outlookText = ahead ?? lastCompact;

  const compact = async () => {
    if (pending || compacting || compactDisabled || !onCompact) return;
    setPending(true);
    try { await onCompact(); } catch (error) { toast(errorText(error), "error"); }
    finally { setPending(false); }
  };

  return (
    <section className="inspector-section" data-overview-context>
      <div className="flex items-baseline justify-between gap-2 tabular-nums">
        <h3 className={overviewHeading}>{t("chat-sessioninfo.context")}</h3>
        {used != null && !said && (
          <span className="whitespace-nowrap text-meta text-ink-3">
            {limit ? `${formatTokens(used)} / ${formatTokens(limit)}` : t("chat-sessioninfo.tokens", { value: formatTokens(used) })}
          </span>
        )}
      </div>
      {used != null && said && (
        <div className="mt-1.5 flex items-baseline justify-between gap-2 tabular-nums">
          <strong className={cx("text-card-title font-semibold", shareTone)}>{said}</strong>
          {share !== 100 && <span className="ml-auto whitespace-nowrap text-meta text-ink-3">
            {limit ? `${formatTokens(used)} / ${formatTokens(limit)}` : t("chat-sessioninfo.tokens", { value: formatTokens(used) })}
          </span>}
        </div>
      )}
      {used != null && full && share != null && (
        <div className="mt-1.5 flex h-1.5 overflow-hidden rounded-full bg-ink-3/15" role="progressbar"
          aria-label={t("chat-sessioninfo.context")} aria-valuenow={share} aria-valuemin={0} aria-valuemax={100}
          aria-valuetext={said}>
          {(inBar.length ? inBar : [{ key: "used", label: "", tokens: used, color: singleFill }]).map((part) => (
            <span key={part.key} data-overview-segment-fill={part.label_kind ?? part.key}
              className={cx("overview-context-fill shrink-0", part.color)} style={{ width: `${100 * part.tokens / full}%` }} />
          ))}
        </div>
      )}
      {(outlookText || onCompact) && (
        <div className="mt-2 flex items-center justify-between gap-2">
          <p className="min-w-0 text-label tabular-nums text-ink-3" data-overview-outlook title={ahead ? undefined : compactedAt}>
            {outlookText}
          </p>
          {onCompact && (
            <button type="button" disabled={compactDisabled || compacting || pending} onClick={() => { void compact(); }}
              className="touch-hit h-7 shrink-0 whitespace-nowrap rounded-chip border border-line-strong bg-transparent px-2.5
                text-label font-medium text-ink-2 transition-colors hover:bg-hover hover:text-ink disabled:opacity-50" data-overview-compact>
              {t("chat-sessionoverview.compact")}
            </button>
          )}
        </div>
      )}
      {ahead && lastCompact && (
        <p className="mt-1 text-submeta tabular-nums text-ink-3" title={compactedAt}>{lastCompact}</p>
      )}
      {hasBreakdown && (
        <div className="mt-1.5">
          <button
            type="button"
            data-overview-breakdown-toggle
            aria-expanded={breakdownOpen}
            onClick={() => setBreakdownOpen((open) => !open)}
            className="touch-hit -mx-1.5 flex min-h-7 w-[calc(100%+12px)] items-center gap-1.5 rounded-control px-1.5 text-left text-label text-ink-3 transition-colors hover:bg-hover hover:text-ink focus-ring-inset [@media(pointer:coarse)]:min-h-11"
          >
            <Chevron open={breakdownOpen} size={13} className="text-ink-3" />
            <span>{t("chat-sessionoverview.breakdown")}</span>
          </button>
          <Collapse open={breakdownOpen} lazy>
            <div className="pt-1.5">
              {inBar.length > 0 && (
                <dl className="text-meta tabular-nums">
                  {inBar.map((part) => <ContextRow key={part.key} part={part} inBar full={full} />)}
                </dl>
              )}
              {[deferred, beside].map((parts, i) => parts.length > 0 && (
                <dl key={i} className="mt-2 text-meta tabular-nums">
                  {parts.map((part) => <ContextRow key={part.key} part={part} />)}
                </dl>
              ))}
              <div className="mt-1 empty:hidden">
                <Inventory label={t("chat-sessionoverview.mcp_tools")} {...mcp} />
                <Inventory label={t("chat-sessionoverview.memory_files")} {...memory} />
                <Inventory label={t("chat-sessionoverview.skills")} {...skills} />
                {rules.length > 0 && (
                  <OverviewDisclosure label={t("chat-sessionoverview.rule_files")} count={rules.length}>
                    <ul className="pl-6">
                      {rules.map((rule) => (
                        <li key={rule}><button type="button" onClick={() => openRule(rule)} className={cx(overviewRow, overviewButton, "w-full px-1 text-ink-3")}>
                          <span className="truncate" title={rule}>{baseName(rule)}</span>
                        </button></li>
                      ))}
                    </ul>
                  </OverviewDisclosure>
                )}
              </div>
            </div>
          </Collapse>
        </div>
      )}
    </section>
  );
}

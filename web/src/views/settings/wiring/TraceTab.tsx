// The record: what the manager saw since it started, newest first and redacted, with what it does not cover said
// first. Older pages are added under it, on request.
import { Fragment, useState } from "react";
import { t } from "../../../i18n";
import { tRich } from "../../../i18n/rich";
import { errorText } from "../../../lib/api";
import { ago, clock } from "../../../lib/format";
import { prefillPersona } from "../../../lib/outbox";
import { href, onLinkClick } from "../../../lib/router";
import type { WiringTrace, WiringTraceRow } from "../../../lib/types";
import { readWiringTrace } from "../../../lib/wiring";
import { Button, cx } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { StatusMark } from "../../../ui/StatusMark";
import { Group, SettingsHint } from "../SettingsParts";
import { Chips, dotted, Fact, OpenRow, Rows, STALE_DIM_MS, Unread, useDelayed, useRead } from "./parts";
import { eventName, outcomeName, ruleTitle, stageName, toolName, traceDuration } from "./words";

const FILTERS = ["all", "blocked", "attention", "inbox", "a2a"] as const;
type Filter = (typeof FILTERS)[number];
const PARAMS: Record<Filter, Record<string, string>> = {
  all: {}, blocked: { outcome: "denied,asked,allowed" }, attention: { outcome: "failed,uncertain" }, inbox: { domain: "inbox" }, a2a: { domain: "a2a" },
};

/** What happened, as a sentence: who or what, and how it went. A hook's own records leave its name out (`named`). */
export function traceSentence(r: WiringTraceRow, named = true): string {
  const outcome = outcomeName(r.outcome);
  switch (r.domain) {
    case "tool":
    case "a2a":
      return t("wiring.trace_call", { tool: toolName(r.source_id ?? ""), outcome });
    case "inbox":
      return t("wiring.trace_inbox", { rule: ruleTitle(r.rule_id ?? ""), outcome });
    case "hook":
      return named && r.rule_id ? t("wiring.trace_rule", { name: r.rule_id, outcome }) : t("wiring.trace_hook", { moment: eventName(r.event), outcome });
    case "wiring":
      if (r.rule_id === "*") return t("wiring.trace_pause_all", { outcome });
      if (r.rule_id) return t("wiring.trace_pause_rule", { name: r.rule_id, outcome });
      return t("wiring.trace_pause_source", { name: r.source_id ?? "", outcome });
  }
  return t("wiring.trace_other", { event: eventName(r.event), outcome });
}

/** Red for what did not work, amber for what waits for the owner to look, else a plain dot. */
function outcomeMark(outcome: string) {
  if (outcome === "failed") return <Icon name="alertCircle" size={12} className="text-red" />;
  if (outcome === "uncertain") return <StatusMark state="needs_you" size="sm" />;
  return <span aria-hidden="true" className="size-1.5 rounded-full bg-ink-3" />;
}

/** One record on a line: its time and its sentence. */
export function TraceLine({ row }: { row: WiringTraceRow }) {
  return (
    <span className="flex min-w-0 items-baseline gap-2">
      <span className="shrink-0 text-ink-3 tabular-nums">{clock(row.at)}</span>
      <span className="min-w-0 flex-1 truncate">{traceSentence(row, false)}</span>
    </span>
  );
}

export function TraceTab({ turn, arrive = false }: { turn: number; arrive?: boolean }) {
  const [filter, setFilter] = useState<Filter>("all");
  // Keep previous coverage and rows on screen across filter changes; seed from the page SWR cache when revisiting.
  const read = useRead(`trace:${filter}`, (signal) => readWiringTrace(PARAMS[filter], signal), turn);
  const newest = read.data;
  const [more, setMore] = useState<{ after: number; pages: WiringTrace[] } | null>(null);
  const [olderError, setOlderError] = useState("");
  const [busy, setBusy] = useState(false);
  const [open, setOpen] = useState(0);

  const pages = newest ? [newest, ...(more?.after === read.version ? more.pages : [])] : [];
  const last = pages[pages.length - 1];
  const rows = pages.flatMap((p) => p.items);
  const error = read.error || olderError;
  const waiting = read.stale && !read.error;
  const dim = useDelayed(waiting, STALE_DIM_MS);
  const again = () => {
    setOlderError("");
    read.reload();
  };
  const older = async () => {
    setBusy(true);
    setOlderError("");
    const after = read.version;
    try {
      const page = await readWiringTrace({ ...PARAMS[filter], cursor: last!.next_cursor });
      setMore((m) => ({ after, pages: [...(m?.after === after ? m.pages : []), page] }));
    } catch (e) {
      setOlderError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  if (!newest) return <Unread error={error} onRetry={again} />;
  return (
    <div data-wiring-trace="" className={arrive ? "motion-arrive motion-reduce:animate-none!" : undefined}>
      <Coverage coverage={newest.coverage} />
      <div className="mb-3">
        <Chips label={t("wiring.trace_filters")} value={filter} onPick={(f) => { setFilter(f); setOpen(0); setOlderError(""); }}
          items={FILTERS.map((f) => ({ key: f, label: t(`wiring.filter_${f}`) }))} />
      </div>
      {error && <Unread error={error} onRetry={again} />}
      <div aria-busy={waiting || undefined} className={cx("transition-opacity duration-(--dur-state) motion-reduce:transition-none", dim && "opacity-70")}>
        {rows.length === 0 && <Group anchor="wiring-no-records"><SettingsHint>{t("wiring.no_records")}</SettingsHint></Group>}
        {rows.length > 0 && (
          <Rows label={t("wiring.tab_trace")}>
            {rows.map((r) => (
              <OpenRow key={r.seq} id={`t${r.seq}`} open={open === r.seq} onToggle={() => setOpen(open === r.seq ? 0 : r.seq)}
                lead={outcomeMark(r.outcome)}
                title={traceSentence(r)} sub={dotted([clock(r.at), r.domain === "hook" && r.rule_id && eventName(r.event)])}>
                <Detail row={r} />
              </OpenRow>
            ))}
          </Rows>
        )}
        {last?.coverage.resnapshot_required && (
          <div className="mt-2 flex items-center gap-2 text-label text-ink-2">
            <span className="min-w-0 flex-1">{t("wiring.reset_notice")}</span>
            <Button size="sm" onClick={again}>{t("wiring.show_latest")}</Button>
          </div>
        )}
        {last?.next_cursor && (
          <div className="mt-2 flex justify-end">
            <Button size="sm" busy={busy} disabled={waiting} onClick={() => void older()}>{t("wiring.load_older")}</Button>
          </div>
        )}
      </div>
    </div>
  );
}

/** What the record holds and what it cannot: said before the rows, not after them. A computer that is offline is named
 *  by a link to its page. */
function Coverage({ coverage }: { coverage: WiringTrace["coverage"] }) {
  // names in one paragraph would share their 44 px touch squares, so several take a row each on a touch screen
  const several = coverage.offline_nodes.length > 1;
  const offline = coverage.offline_nodes.map((n) => {
    const to = { name: "machine", mid: n.id } as const;
    const name = <a href={href(to)} onClick={(e) => onLinkClick(e, to)} className="touch-hit text-accent-ink underline-offset-2 hover:underline">{n.name}</a>;
    const said = n.last_observed_at
      ? tRich("wiring.coverage_offline_since", { name, time: ago(n.last_observed_at) })
      : tRich("wiring.coverage_offline", { name });
    return several ? <span className="pointer-coarse:block pointer-coarse:py-3">{said}</span> : said;
  });
  const receipts = t("wiring.coverage_receipts", { days: 30 });
  const lines = [
    t("wiring.coverage_since", { time: ago(coverage.started_at) }),
    receipts,
    coverage.ring_wrapped ? t("wiring.coverage_wrapped") : "",
    ...offline,
    coverage.unobserved.length > 0 ? t("wiring.coverage_unobserved") : "",
  ].filter(Boolean);
  // a Chinese full stop needs no space after it
  const space = receipts.endsWith("。") ? "" : " "; // i18n-ignore: punctuation, not text
  return (
    <p data-wiring-coverage="" className="mb-3 text-label leading-relaxed text-ink-3">
      {lines.map((line, i) => <Fragment key={i}>{i > 0 && space}{line}</Fragment>)}
    </p>
  );
}

function Detail({ row }: { row: WiringTraceRow }) {
  const took = traceDuration(row.duration_ms);
  return (
    <>
      <dl className="flex flex-col gap-1">
        <Fact name={t("wiring.detail_event")}>{eventName(row.event)}</Fact>
        <Fact name={t("wiring.detail_plane")}>{t(row.plane === "node" ? "wiring.plane_node" : "wiring.plane_manager")}</Fact>
        {row.rule_id && row.rule_id !== "*" && <Fact name={t("wiring.detail_rule")}><span className="font-mono">{row.rule_id}</span></Fact>}
        {row.stage && <Fact name={t("wiring.detail_stage")}>{stageName(row.stage)}</Fact>}
        <Fact name={t("wiring.detail_order")}><span className="font-mono tabular-nums">#{row.seq}</span></Fact>
        {row.causation_id && <Fact name={t("wiring.detail_causation")}><span className="font-mono">{row.causation_id}</span></Fact>}
        {took && <Fact name={t("wiring.detail_duration")}><span className="tabular-nums">{took}</span></Fact>}
      </dl>
      <div className="flex justify-end">
        <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_trace_text", { what: traceSentence(row) }))}>{t("wiring.ask_trace")}</Button>
      </div>
    </>
  );
}

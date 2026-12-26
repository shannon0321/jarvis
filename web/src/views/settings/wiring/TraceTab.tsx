// The record: what the manager saw since it started, newest first and redacted, with what it does not cover said
// first. Older pages are added under it, on request.
import { useEffect, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { ago, clock, duration } from "../../../lib/format";
import { prefillPersona } from "../../../lib/outbox";
import type { WiringTrace, WiringTraceRow } from "../../../lib/types";
import { readWiringTrace } from "../../../lib/wiring";
import { Button } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { StatusMark } from "../../../ui/StatusMark";
import { Group, SettingsHint } from "../SettingsParts";
import { Chips, dotted, Fact, OpenRow, Rows, Unread } from "./parts";
import { eventName, outcomeName, ruleTitle, toolName } from "./words";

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

export function TraceTab({ turn }: { turn: number }) {
  const [filter, setFilter] = useState<Filter>("all");
  const [pages, setPages] = useState<WiringTrace[]>([]);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const [again, setAgain] = useState(0);
  const [open, setOpen] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setPages([]);
    setError("");
    readWiringTrace(PARAMS[filter], controller.signal).then(
      (page) => { if (!controller.signal.aborted) setPages([page]); },
      (e: unknown) => { if (!controller.signal.aborted) setError(errorText(e)); },
    );
    return () => controller.abort();
  }, [filter, turn, again]);

  const newest = pages[0];
  const last = pages[pages.length - 1];
  const rows = pages.flatMap((p) => p.items);
  const older = async () => {
    setBusy(true);
    try {
      const page = await readWiringTrace({ ...PARAMS[filter], cursor: last.next_cursor });
      setPages((p) => [...p, page]);
    } catch (e) {
      setError(errorText(e));
    } finally {
      setBusy(false);
    }
  };
  return (
    <div data-wiring-trace="">
      {newest && <Coverage coverage={newest.coverage} />}
      <div className="mb-3">
        <Chips label={t("wiring.trace_filters")} value={filter} onPick={(f) => { setFilter(f); setOpen(0); }}
          items={FILTERS.map((f) => ({ key: f, label: t(`wiring.filter_${f}`) }))} />
      </div>
      {error && <Unread error={error} onRetry={() => setAgain((n) => n + 1)} />}
      {!newest && !error && <Unread error="" onRetry={() => {}} />}
      {newest && rows.length === 0 && <Group anchor="wiring-no-records"><SettingsHint>{t("wiring.no_records")}</SettingsHint></Group>}
      {rows.length > 0 && (
        <Rows label={t("wiring.tab_trace")}>
          {rows.map((r) => (
            <OpenRow key={r.seq} id={`t${r.seq}`} open={open === r.seq} onToggle={() => setOpen(open === r.seq ? 0 : r.seq)}
              lead={outcomeMark(r.outcome)}
              title={traceSentence(r)} sub={dotted([clock(r.at), r.domain === "hook" && r.rule_id && eventName(r.event)])}>
              {open === r.seq && <Detail row={r} />}
            </OpenRow>
          ))}
        </Rows>
      )}
      {last?.coverage.resnapshot_required && (
        <div className="mt-2 flex items-center gap-2 text-label text-ink-2">
          <span className="min-w-0 flex-1">{t("wiring.reset_notice")}</span>
          <Button size="sm" onClick={() => setAgain((n) => n + 1)}>{t("wiring.show_latest")}</Button>
        </div>
      )}
      {last?.next_cursor && (
        <div className="mt-2 flex justify-end">
          <Button size="sm" busy={busy} onClick={() => void older()}>{t("wiring.load_older")}</Button>
        </div>
      )}
    </div>
  );
}

/** What the record holds and what it cannot: said before the rows, not after them. */
function Coverage({ coverage }: { coverage: WiringTrace["coverage"] }) {
  const lines = [
    t("wiring.coverage_since", { time: ago(coverage.started_at) }),
    t("wiring.coverage_receipts", { days: 30 }),
    coverage.ring_wrapped ? t("wiring.coverage_wrapped") : "",
    ...coverage.offline_nodes.map((n) => n.last_observed_at
      ? t("wiring.coverage_offline_since", { name: n.name, time: ago(n.last_observed_at) })
      : t("wiring.coverage_offline", { name: n.name })),
    coverage.unobserved.length > 0 ? t("wiring.coverage_unobserved") : "",
  ].filter(Boolean);
  // a Chinese full stop needs no space after it
  const said = lines.reduce((all, line) => all + (all && !all.endsWith("。") ? " " : "") + line, ""); // i18n-ignore: punctuation, not text
  return <p data-wiring-coverage="" className="mb-3 text-label leading-relaxed text-ink-3">{said}</p>;
}

function Detail({ row }: { row: WiringTraceRow }) {
  return (
    <>
      <dl className="flex flex-col gap-1">
        <Fact name={t("wiring.detail_event")}><span className="font-mono">{row.event}</span></Fact>
        <Fact name={t("wiring.detail_plane")}>{t(row.plane === "node" ? "wiring.plane_node" : "wiring.plane_manager")}</Fact>
        {row.rule_id && row.rule_id !== "*" && <Fact name={t("wiring.detail_rule")}><span className="font-mono">{row.rule_id}</span></Fact>}
        <Fact name={t("wiring.detail_stage")}><span className="font-mono">{row.stage}</span></Fact>
        <Fact name={t("wiring.detail_order")}><span className="font-mono tabular-nums">#{row.seq}</span></Fact>
        {row.causation_id && <Fact name={t("wiring.detail_causation")}><span className="font-mono">{row.causation_id}</span></Fact>}
        {row.duration_ms !== undefined && <Fact name={t("wiring.detail_duration")}>{duration(row.duration_ms)}</Fact>}
      </dl>
      <div className="flex justify-end">
        <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_trace_text", { what: traceSentence(row) }))}>{t("wiring.ask_trace")}</Button>
      </div>
    </>
  );
}

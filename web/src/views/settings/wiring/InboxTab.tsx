// Channels & inbox: the ways in, the last day's flow and the rules over it, on one page; choosing a way in shows its
// rules below.
import { useLayoutEffect, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { ago, clock } from "../../../lib/format";
import { prefillPersona } from "../../../lib/outbox";
import { href, onLinkClick } from "../../../lib/router";
import type { Wiring, WiringInbox, WiringRow, WiringRunSummary } from "../../../lib/types";
import { readWiring, readWiringBrick, retryInboxRun, setContribution } from "../../../lib/wiring";
import { Button, cx, Switch, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Away, Here, StatusMark } from "../../../ui/StatusMark";
import { Group, SettingsHint } from "../SettingsParts";
import { Chip, dotted, Fact, Folded, LateBody, OpenRow, Pager, Rows, STALE_DIM_MS, Unread, useClearCache, useDelayed, useHeld, useRead, WaitContext } from "./parts";
import { channelState, ruleTitle, runReason, runState } from "./words";

const CLASSES = ["chat_plugins", "connectors", "http_push"] as const;
type Class = (typeof CLASSES)[number];
const classTitle = (c: Class) => t(c === "chat_plugins" ? "wiring.chat_title" : c === "connectors" ? "wiring.pull_title" : "wiring.push_title");

export function InboxTab({ turn, arrive = false, onHeader }: { turn: number; arrive?: boolean; onHeader: (h: Wiring) => void }) {
  const [source, setSource] = useState<{ id: string; name: string } | null>(null);
  const [page, setPage] = useState(1);
  const [listed, setListed] = useState<Class | null>(null);
  const [open, setOpen] = useState("");
  const read = useRead(`inbox:${source?.id ?? ""}:${page}`, (signal) => readWiring({ section: "inbox", source: source?.id, page }, signal), turn);
  const data = read.data;
  useLayoutEffect(() => { if (data) onHeader(data); }, [data, onHeader]);
  const views = useHeld();
  const show = (next: Class | null) => { views.hold(); setListed(next); };
  const inbox = data?.inbox;
  const waiting = read.stale && !read.error;
  const dim = useDelayed(waiting, STALE_DIM_MS);
  if (!inbox) return <Unread error={read.error} onRetry={read.reload} />;
  const pick = (id: string, name: string) => {
    setSource({ id, name });
    setPage(1);
    setOpen("");
    show(null);
  };
  return (
    <div data-wiring-inbox="" ref={views.box} style={views.style} className={arrive ? "motion-arrive motion-reduce:animate-none!" : undefined}>
      <WaitContext.Provider value={views.wait}>
        {read.error && <Unread error={read.error} onRetry={read.reload} />}
        {listed ? <ChannelList cls={listed} turn={turn} onBack={() => { show(null); read.reload(); }} onPick={pick} /> : (
          <div aria-busy={waiting || undefined} className={cx("transition-opacity duration-(--dur-state) motion-reduce:transition-none", dim && "opacity-70")}>
            <Ways inbox={inbox} onPick={pick} onList={show} onChanged={read.reload} />
            <Flow inbox={inbox} />
            {source && (
              <p className="mb-2 flex items-center gap-2 text-label text-ink-2">
                <span className="min-w-0 truncate">{t("wiring.source_filter", { name: source.name })}</span>
                <Button size="sm" tone="quiet" onClick={() => { setSource(null); setPage(1); }}>{t("wiring.show_all")}</Button>
              </p>
            )}
            <Flows key={data.list.page} rows={inbox.flows} retry={data.capabilities.inbox_retry} open={open} onOpen={setOpen} />
            <Pager list={data.list} onPage={(p) => { setPage(p); setOpen(""); }} />
          </div>
        )}
      </WaitContext.Provider>
    </div>
  );
}

const classNote = (c: Class) => (c === "chat_plugins" ? t("wiring.chat_note") : c === "http_push" ? t("wiring.push_note") : "");

/** The three kinds of way in: their rows when they all fit, else one card of how many, each listed on request. */
function Ways({ inbox, onPick, onList, onChanged }: { inbox: WiringInbox; onPick: (id: string, name: string) => void; onList: (c: Class) => void; onChanged: () => void }) {
  const groups = CLASSES.flatMap((c) => inbox.groups.filter((g) => g.class === c && g.count > 0).map((g) => ({ ...g, class: c })));
  if (groups.length === 0) return <Group anchor="wiring-no-channels"><SettingsHint>{t("wiring.no_channels")}</SettingsHint></Group>;
  const title = (c: Class, count: number) => t("wiring.channel_count", { title: classTitle(c), count });
  if (!inbox.channels) {
    return (
      <div className="mb-3">
        <Rows label={t("wiring.ways_title")}>
          {groups.map((g) => (
            <li key={g.class} data-wiring-ways={g.class} className="flex min-h-11 items-center gap-2 px-4 py-2">
              <span className="min-w-0 flex-1">
                <span className="block text-meta font-medium text-ink">{title(g.class, g.count)}</span>
                {classNote(g.class) && <span className="block text-label text-ink-3">{classNote(g.class)}</span>}
              </span>
              {!!g.attention && <Chip tone="attention">{t("wiring.ways_attention", { count: g.attention })}</Chip>}
              <Button size="sm" tone="quiet" onClick={() => onList(g.class)}>{t("wiring.view_all")}</Button>
            </li>
          ))}
        </Rows>
      </div>
    );
  }
  return (
    <>
      {groups.map((g) => (
        <section key={g.class} data-wiring-ways={g.class} className="mb-4">
          <h3 className="mb-2 truncate text-label font-medium text-ink-2">{title(g.class, g.count)}</h3>
          <ChannelRows rows={inbox.channels!.filter((r) => r.class === g.class)} label={title(g.class, g.count)} onPick={onPick} onChanged={onChanged} />
          {classNote(g.class) && <p className="mt-1.5 text-label text-ink-3">{classNote(g.class)}</p>}
        </section>
      ))}
    </>
  );
}

function channelMark(row: WiringRow) {
  if (row.partition === "exception") return row.state === "read_error" ? <Icon name="alertCircle" size={12} className="text-red" /> : <StatusMark state="needs_you" size="sm" />;
  if (row.state === "enabled") return <Here />;
  return <Away />;
}

function ChannelRows({ rows, label, onPick, onChanged }: { rows: WiringRow[]; label: string; onPick: (id: string, name: string) => void; onChanged: () => void }) {
  const [busy, setBusy] = useState("");
  const toggle = async (row: WiringRow, on: boolean) => {
    if (!row.toggle) return;
    setBusy(row.id);
    try {
      await setContribution(row.toggle, on);
      onChanged();
      toast(t(on ? "wiring.resumed_toast" : "wiring.paused_toast"), "ok", { label: t("wiring.undo"), run: () => void toggle(row, !on) });
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };
  return (
    <Rows label={label}>
      {rows.map((row) => (
        <li key={row.id} data-wiring-row={row.id} className="flex min-h-11 flex-wrap items-center gap-x-2.5 gap-y-1 px-4 py-2">
          <span className="flex w-3 shrink-0 justify-center">{channelMark(row)}</span>
          <span className="min-w-0 flex-1">
            <span className="block truncate text-meta font-medium text-ink">{row.title}</span>
            <span className="block truncate text-label text-ink-3 max-sm:whitespace-normal">
              {dotted([
                channelState(row.state),
                row.direct_main && t("wiring.direct_main"),
                row.class === "http_push" && row.received && t("wiring.push_count", { count: row.received }),
                row.class === "connectors" && row.last_observed_at && t("wiring.last_read", { time: ago(row.last_observed_at) }),
              ])}
            </span>
          </span>
          {row.source && !!row.rules_count && (
            <Button size="sm" tone="quiet" onClick={() => onPick(row.source!, row.title)}>{t("wiring.rules_link", { count: row.rules_count })}</Button>
          )}
          {row.toggle && <Switch on={row.enabled} disabled={busy === row.id} label={t("wiring.switch_label", { name: row.title })} onChange={(on) => void toggle(row, on)} />}
        </li>
      ))}
    </Rows>
  );
}

/** One class of way in, on its own pages; the switched-off ones are folded under them. */
function ChannelList({ cls, turn, onBack, onPick }: { cls: Class; turn: number; onBack: () => void; onPick: (id: string, name: string) => void }) {
  const [page, setPage] = useState(1);
  // a switch moves a way in between the list and the fold, so both are read again
  const [moved, setMoved] = useState(0);
  const clearCache = useClearCache();
  const onChanged = () => { clearCache(); setMoved((n) => n + 1); };
  const read = useRead(`inbox:channels:${cls}:${page}`, (signal) => readWiring({ section: "inbox", list: "channels", class: cls, page }, signal), turn + moved);
  const list = read.data?.list;
  const rows = [...(list?.exceptions ?? []), ...(list?.items ?? [])];
  return (
    <div>
      <div className="mb-2 flex items-center gap-2">
        <h3 className="min-w-0 flex-1 truncate text-meta font-semibold text-ink">{classTitle(cls)}</h3>
        <Button size="sm" tone="quiet" icon="chevronLeft" onClick={onBack}>{t("wiring.back_to_rules")}</Button>
      </div>
      {!list ? <Unread error={read.error} onRetry={read.reload} /> : (
        <>
          {rows.length > 0 && <ChannelRows rows={rows} label={classTitle(cls)} onPick={onPick} onChanged={onChanged} />}
          <Pager list={list} onPage={setPage} />
          <Folded count={list.counts.inactive}><OffChannels cls={cls} turn={turn + moved} onPick={onPick} onChanged={onChanged} /></Folded>
        </>
      )}
    </div>
  );
}

function OffChannels({ cls, turn, onPick, onChanged }: { cls: Class; turn: number; onPick: (id: string, name: string) => void; onChanged: () => void }) {
  const [page, setPage] = useState(1);
  const read = useRead(`inbox:channels:inactive:${cls}:${page}`, (signal) => readWiring({ section: "inbox", list: "channels", class: cls, status: "inactive", page }, signal), turn);
  const list = read.data?.list;
  return (
    <LateBody ready={Boolean(list)} error={read.error} onRetry={read.reload} unreadClassName="px-4 py-3">
      {list && (
        <>
          <ChannelRows rows={list.items ?? []} label={classTitle(cls)} onPick={onPick} onChanged={onChanged} />
          <Pager list={list} folded onPage={setPage} />
        </>
      )}
    </LateBody>
  );
}

/** What became of the last day's arrivals, and the way to them. */
function Flow({ inbox }: { inbox: WiringInbox }) {
  const f = inbox.flow;
  const inboxRoute = { name: "inbox" } as const;
  const metrics = f ? [
    { key: "received", text: t("wiring.flow_received", { count: f.received }), tone: "text-ink" },
    { key: "muted", text: t("wiring.flow_muted", { count: f.muted }), tone: "text-ink" },
    { key: "waiting", text: t("wiring.flow_waiting", { count: f.waiting }), tone: "text-ink" },
    { key: "delivered", text: t("wiring.flow_delivered", { count: f.delivered }), tone: "text-ink" },
    { key: "attention", text: t("wiring.flow_attention", { count: f.attention }), tone: f.attention ? "font-medium text-attention" : "text-ink" },
    { key: "unrouted", text: t("wiring.flow_unrouted", { count: f.unrouted }), tone: "text-ink-3" },
  ] : [];
  return (
    <div data-wiring-flow="" className="mb-3 rounded-card bg-surface p-3 shadow-card">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
        <span className="text-label text-ink-3">{t("wiring.flow_title", { days: inbox.settled_days })}</span>
        <a className="touch-hit text-label text-accent-ink underline-offset-2 hover:underline" href={href(inboxRoute)} onClick={(e) => onLinkClick(e, inboxRoute)}>{t("wiring.open_inbox")} ›</a>
      </div>
      {metrics.length > 0 && (
        <ul data-wiring-flow-metrics="" className="mt-2 grid grid-cols-2 gap-x-3 gap-y-1.5 rounded-control bg-inset px-3 py-2 text-meta tabular-nums shadow-hairline sm:grid-cols-3">
          {metrics.map((m) => (
            <li key={m.key} className="min-w-0">
              <span className={cx("block truncate", m.tone)}>{m.text}</span>
            </li>
          ))}
        </ul>
      )}
      {inbox.next_flush_at && <p className="mt-2 text-label text-ink-3">{t("wiring.next_flush", { time: clock(inbox.next_flush_at) })}</p>}
    </div>
  );
}

/** A rule's counts over the day. */
function flowCounts(row: WiringRow) {
  return dotted([
    row.delivered && t("wiring.flow_delivered_count", { count: row.delivered }),
    row.waiting && t("wiring.flow_waiting_count", { count: row.waiting }),
    row.uncertain && t("wiring.flow_uncertain_count", { count: row.uncertain }),
    row.failed && t("wiring.flow_failed_count", { count: row.failed }),
    row.gated && t("wiring.flow_gated_count", { count: row.gated }),
  ]);
}

/** A group shows its first few rules; the rest on request. */
const FOLD = 5;

function Flows({ rows, retry, open, onOpen }: { rows: WiringRow[]; retry: boolean; open: string; onOpen: (id: string) => void }) {
  const [unfolded, setUnfolded] = useState<string[]>([]);
  if (rows.length === 0) return <Group anchor="wiring-no-rules"><SettingsHint>{t("wiring.no_rules")}</SettingsHint></Group>;
  const groups = (["gate", "consume"] as const).map((g) => ({ g, rows: rows.filter((r) => r.group === g) })).filter((x) => x.rows.length > 0);
  const exceptions = rows.filter((r) => r.partition === "exception");
  // the ones that want a look stand first, then by what their rules do
  const list = (some: WiringRow[], label: string) => (
    <Rows label={label}>
      {some.map((row) => (
        <OpenRow key={row.id} id={row.id} open={open === row.id} onToggle={() => onOpen(open === row.id ? "" : row.id)}
          lead={row.partition === "exception" ? <StatusMark state="needs_you" size="sm" /> : row.paused ? <Icon name="pause" size={12} className="text-ink-3" /> : <span aria-hidden="true" className="size-1.5 rounded-full bg-ink-3" />}
          title={ruleTitle(row.title)} sub={flowCounts(row)}
          chips={row.paused ? <Chip>{t("wiring.state_paused")}</Chip> : undefined}>
          <Runs row={row} retry={retry} />
        </OpenRow>
      ))}
    </Rows>
  );
  return (
    <div className="flex flex-col gap-3">
      {exceptions.length > 0 && list(exceptions, t("wiring.alerts"))}
      {groups.map(({ g, rows: all }) => {
        const some = all.filter((r) => r.partition !== "exception");
        if (some.length === 0) return null;
        const title = t(`wiring.group_${g}`);
        const shown = unfolded.includes(g) ? some : some.slice(0, FOLD);
        return (
          <section key={g}>
            <h3 className="mb-2 text-label font-medium text-ink-2">{title}</h3>
            {list(shown, title)}
            {shown.length < some.length && (
              <div className="mt-1.5">
                <Button size="sm" tone="quiet" onClick={() => setUnfolded((u) => [...u, g])}>{t("wiring.more_rules", { count: some.length - shown.length })}</Button>
              </div>
            )}
          </section>
        );
      })}
    </div>
  );
}

function Runs({ row, retry }: { row: WiringRow; retry: boolean }) {
  const read = useRead(`brick:flow:${row.id}`, (signal) => readWiringBrick(row.id, {}, signal));
  const [busy, setBusy] = useState("");
  const again = async (run: WiringRunSummary) => {
    setBusy(run.run_id!);
    try {
      await retryInboxRun(run.run_id!);
      toast(t("wiring.sent_again"), "ok");
      read.reload();
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };
  const runs = read.data?.flow?.runs;
  // the sources it takes; a pushing one is named as it names itself
  const sources = (row.sources ?? []).map((s) => s.replace(/^http:/, ""));
  return (
    <LateBody ready={Boolean(runs)} error={read.error} onRetry={read.reload}>
      {runs && (
        <div className="flex flex-col gap-3">
          {sources.length > 0 && <dl><Fact name={t("wiring.detail_from")}>{sources.join(" · ")}</Fact></dl>}
          {runs.length > 0 && (
            <ul data-wiring-runs="" className="divide-y divide-line overflow-hidden rounded-control bg-inset shadow-hairline">
              {runs.map((run) => (
                <li key={`${run.item_id} ${run.version}`} className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2">
                  <Chip tone={run.state === "failed" ? "red" : run.state === "uncertain" ? "attention" : undefined}>{runState(run.state)}</Chip>
                  <span className="min-w-0 flex-1 truncate text-ink-3">{dotted([ago(run.created_at), run.reason && runReason(run.reason)])}</span>
                  {retry && run.run_id && (run.state === "failed" || run.state === "uncertain") && (
                    <Button size="sm" busy={busy === run.run_id} onClick={() => void again(run)}>{t("wiring.retry")}</Button>
                  )}
                </li>
              ))}
            </ul>
          )}
          <div className="flex justify-end">
            <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_rule_text", { name: ruleTitle(row.title) }))}>{t("wiring.ask_change")}</Button>
          </div>
        </div>
      )}
    </LateBody>
  );
}

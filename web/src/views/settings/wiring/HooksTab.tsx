// Hooks: the rules in force, the ones that want a look first, filtered by moment. Opening one shows its declaration,
// its latest records and a match check that runs nothing.
import { useEffect, useLayoutEffect, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { prefillPersona } from "../../../lib/outbox";
import type { Tab } from "../../../lib/settings-href";
import type { Wiring, WiringDryRun, WiringRow } from "../../../lib/types";
import { dryRunWiring, pauseWiring, readWiring, readWiringBrick } from "../../../lib/wiring";
import { Button, Collapse, cx, Switch, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Chevron } from "../../../ui/icons/IconTurn";
import { SearchField } from "../../../ui/SearchField";
import { StatusMark } from "../../../ui/StatusMark";
import { Group, SettingsHint } from "../SettingsParts";
import { Chip, Chips, dotted, Fact, Folded, LateBody, OpenRow, Pager, Rows, STALE_DIM_MS, Unread, useDelayed, useRead } from "./parts";
import { TraceLine } from "./TraceTab";
import { effectName, eventName, originName, stateWords } from "./words";

const PHASES = ["all", "tools", "session", "task", "inbox", "a2a"];
/** Fewer rules than this need no filters or search. */
const MANY = 8;

export function HooksTab({ turn, arrive = false, onHeader, onOpenTab }: { turn: number; arrive?: boolean; onHeader: (h: Wiring) => void; onOpenTab: (tab: Tab) => void }) {
  const [phase, setPhase] = useState("all");
  const [query, setQuery] = useState("");
  const [asked, setAsked] = useState("");
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState("");
  // the words are asked for once the typing stops
  useEffect(() => {
    const trimmed = query.trim();
    if (trimmed === asked) return;
    const timer = setTimeout(() => { setAsked(trimmed); setPage(1); }, 250);
    return () => clearTimeout(timer);
  }, [query, asked]);
  const read = useRead(`hooks:${phase}:${asked}:${page}`, (signal) => readWiring({ section: "hooks", phase, q: asked, page }, signal), turn);
  const data = read.data;
  useLayoutEffect(() => { if (data) onHeader(data); }, [data, onHeader]);
  const total = data?.hooks?.phase_counts.all ?? 0;
  const list = data?.list;
  const rows = list ? [...(list.exceptions ?? []), ...(list.items ?? [])] : [];
  const filtered = phase !== "all" || asked !== "";
  const count = (p: string) => data?.hooks?.phase_counts[p] ?? 0;
  const waiting = read.stale && !read.error;
  const dim = useDelayed(waiting, STALE_DIM_MS);
  if (!data) return <Unread error={read.error} onRetry={read.reload} />;
  return (
    <div data-wiring-hooks="" className={arrive ? "motion-arrive motion-reduce:animate-none!" : undefined}>
      {(total >= MANY || filtered) && (
        <div className="mb-3 flex flex-col gap-2">
          <Chips label={t("wiring.phases")} value={phase} onPick={(p) => { setPhase(p); setPage(1); setOpen(""); }}
            items={PHASES.map((p) => ({ key: p, label: t(`wiring.phase_${p}`), count: count(p) || undefined }))} />
          <SearchField value={query} onChange={setQuery} placeholder={t("wiring.search_hooks")} className="pointer-coarse:h-11" />
        </div>
      )}
      {phase === "a2a" && (
        <p className="mb-3 text-label">
          <button type="button" className="touch-hit text-accent-ink underline-offset-2 hover:underline" onClick={() => onOpenTab("connections")}>{t("wiring.external_link")} ›</button>
        </p>
      )}
      {read.error && <Unread error={read.error} onRetry={read.reload} />}
      <div aria-busy={waiting || undefined} className={cx("transition-opacity duration-(--dur-state) motion-reduce:transition-none", dim && "opacity-70")}>
        {rows.length === 0 && !list?.counts.inactive && <Group anchor="wiring-no-hooks"><SettingsHint>{t(filtered ? "wiring.no_match" : "wiring.no_hooks")}</SettingsHint></Group>}
        {rows.length > 0 && <HookRows rows={rows} braked={data.alerts.all_hooks_paused === true} open={open} onOpen={setOpen} onChanged={read.reload} />}
        {list && <Pager list={list} onPage={(p) => { setPage(p); setOpen(""); }} />}
        <Folded count={list?.counts.inactive ?? 0}>
          <InactiveRows key={`${phase} ${asked}`} phase={phase} q={asked} turn={turn} open={open} onOpen={setOpen} />
        </Folded>
      </div>
    </div>
  );
}

function mark(row: WiringRow) {
  if (row.state === "tripped") return <StatusMark state="needs_you" size="sm" />;
  if (row.paused || row.state === "held") return <Icon name="pause" size={12} className="text-ink-3" />;
  if (row.state === "invalid") return <Icon name="alertCircle" size={12} className="text-red" />;
  if (row.partition === "exception") return <StatusMark state="needs_you" size="sm" />;
  return <span aria-hidden="true" className="size-1.5 rounded-full bg-ink-3" />;
}

/** The rule in a sentence: its own summary, else the moment and what it does. */
const sentence = (row: WiringRow) => row.summary || t("wiring.sentence", { moment: eventName(row.event ?? ""),
  effect: row.event === "InboxReceived" && row.action === "transform_payload" ? t("wiring.effect_file") : effectName(row.action, row.handler) });

function hits(row: WiringRow): string {
  if (row.hits_since_start === undefined) return "";
  return t(row.counter_window === "retained" ? "wiring.hits_retained" : "wiring.hits", { count: row.hits_since_start });
}

function HookRows({ rows, braked, open, onOpen, onChanged }: { rows: WiringRow[]; braked: boolean; open: string; onOpen: (id: string) => void; onChanged: () => void }) {
  const [busy, setBusy] = useState("");
  const pause = async (row: WiringRow, paused: boolean) => {
    setBusy(row.id);
    try {
      await pauseWiring({ target: "hook", id: row.id, paused });
      onChanged();
      toast(t(paused ? "wiring.paused_toast" : "wiring.resumed_toast"), "ok", { label: t("wiring.undo"), run: () => void pause(row, !paused) });
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };
  // one switched off by its definition has nothing to pause
  const switches = rows.some((row) => row.pausable && row.enabled);
  // a gate the breaker stopped but that still refuses is on: switching it off lifts it
  const on = (row: WiringRow) => (row.state === "tripped" ? row.closed === true : !row.paused);
  // while the brake holds every hook, one rule's switch changes nothing
  const stuck = (row: WiringRow) => row.state === "held" || (braked && row.state === "tripped");
  return (
    <Rows label={t("wiring.tab_hooks")}>
      {rows.map((row) => {
        // the brake is said above the list, a held row showing it by its mark and its switch; off is said by the fold
        const words = row.state === "held" || row.state === "disabled" ? "" : stateWords(row.state);
        return (
          <OpenRow key={row.id} id={row.id} open={open === row.id} onToggle={() => onOpen(open === row.id ? "" : row.id)}
            lead={mark(row)} title={row.title} muted={!row.enabled} sub={dotted([sentence(row), hits(row)])}
            chips={<>
              <Chip>{t(row.mode === "gate" ? "wiring.mode_gate" : "wiring.mode_observe")}</Chip>
              {words && <Chip tone={row.partition === "exception" ? "attention" : undefined}>{words}</Chip>}
            </>}
            inset={switches}
            trailing={row.pausable && row.enabled && <Switch on={on(row)} disabled={busy === row.id || stuck(row)} label={t("wiring.pause_label", { name: row.title })} onChange={(next) => void pause(row, !next)} />}>
            <HookDetail row={row} busy={busy === row.id} onRetry={() => void pause(row, false)} />
          </OpenRow>
        );
      })}
    </Rows>
  );
}

/** What a tripped rule does now, and the way out: only a stored rule's breaker can be reset from here. */
function trippedWords(row: WiringRow): string {
  if (!row.closed) return "wiring.tripped_open";
  if (row.origin === "store") return "wiring.tripped_closed";
  return row.pausable ? "wiring.tripped_closed_extension" : "wiring.tripped_closed_file";
}

function HookDetail({ row, busy, onRetry }: { row: WiringRow; busy: boolean; onRetry: () => void }) {
  const read = useRead(`brick:hook:${row.id}`, (signal) => readWiringBrick(row.id, {}, signal));
  const [shown, setShown] = useState(false);
  const hook = read.data?.hook;
  return (
    <LateBody ready={Boolean(hook)} error={read.error} onRetry={read.reload}>
      {hook && (
        <div className="flex flex-col gap-3">
          <dl className="flex flex-col gap-1">
            <Fact name={t("wiring.detail_event")}>{eventName(hook.event)}</Fact>
            <Fact name={t("wiring.detail_plane")}>{t(hook.plane === "node" ? "wiring.plane_node" : "wiring.plane_manager")}</Fact>
            <Fact name={t("wiring.detail_from")}>{originName(hook.origin_file)}</Fact>
          </dl>
          {row.state === "tripped" && (
            <div className="flex flex-wrap items-center gap-2">
              <p className="min-w-48 flex-1 text-attention">{t(trippedWords(row))}</p>
              {row.origin === "store" && <Button size="sm" icon="retry" busy={busy} onClick={onRetry}>{t("wiring.untrip")}</Button>}
            </div>
          )}
          {!row.pausable && <p className="text-ink-3">{t("wiring.file_rule")}</p>}
          {/* an inbox rule takes by sender, source and title, which the check's tool and command cannot say */}
          {row.enabled && hook.event !== "InboxReceived" && <DryRun row={row} event={hook.event} />}
          <div>
            <button type="button" aria-expanded={shown} onClick={() => setShown((s) => !s)} className="touch-hit flex items-center gap-1 text-label text-ink-2 hover:text-ink">
              <Chevron open={shown} size={11} />{t("wiring.declaration")}
            </button>
            <Collapse open={shown} lazy>
              <pre className="mt-2 max-h-64 overflow-auto rounded-control bg-inset p-2.5 font-mono text-label whitespace-pre-wrap break-words text-ink shadow-hairline">{hook.raw_declaration}</pre>
              {hook.declaration_truncated && <p className="mt-1 text-ink-3">{t("wiring.declaration_truncated")}</p>}
            </Collapse>
          </div>
          {hook.recent.length > 0 && (
            <div>
              <p className="mb-1 text-ink-3">{t("wiring.recent")}</p>
              <ul className="flex flex-col gap-0.5">{hook.recent.map((r) => <li key={r.seq}><TraceLine row={r} /></li>)}</ul>
            </div>
          )}
          <div className="flex justify-end">
            <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_hook_text", { name: row.title }))}>{t("wiring.ask_hook")}</Button>
          </div>
        </div>
      )}
    </LateBody>
  );
}

/** Which way the rule would answer a made-up invocation; nothing runs. */
function DryRun({ row, event }: { row: WiringRow; event: string }) {
  const [tool, setTool] = useState("");
  const [command, setCommand] = useState("");
  const [result, setResult] = useState<WiringDryRun | null>(null);
  const [busy, setBusy] = useState(false);
  const run = async () => {
    setBusy(true);
    try {
      setResult(await dryRunWiring({ event, rule_id: row.rule_id, tool_name: tool.trim() || undefined, command: command.trim() || undefined, path: command.trim() || undefined }));
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy(false);
    }
  };
  const match = result?.matches[0];
  const verdictText = (() => {
    if (!result) return "";
    if (result.invalid.length > 0) return t("wiring.dry_broken");
    if (!match) return t("wiring.dry_miss");
    if (match.paused) return t("wiring.dry_paused");
    const effect = effectName(match.action, match.would_execute_handler);
    return t(match.would_execute_handler ? "wiring.dry_would" : "wiring.dry_hit", { effect });
  })();
  const [lastVerdict, setLastVerdict] = useState("");
  if (verdictText && verdictText !== lastVerdict) setLastVerdict(verdictText);
  return (
    <form data-wiring-dry-run="" className="flex flex-col gap-2 rounded-control bg-inset p-3 shadow-hairline" onSubmit={(e) => { e.preventDefault(); void run(); }}>
      <p className="font-medium text-ink">{t("wiring.dry_title")}</p>
      <div className="flex flex-wrap items-center gap-2">
        <SearchField icon={false} value={tool} onChange={(v) => { setTool(v); setResult(null); }} placeholder={t("wiring.dry_tool")} className="min-w-0 max-w-full flex-1 basis-48 pointer-coarse:h-11" />
        <SearchField icon={false} value={command} onChange={(v) => { setCommand(v); setResult(null); }} placeholder={t("wiring.dry_command")} className="min-w-0 max-w-full flex-1 basis-48 pointer-coarse:h-11" />
        <Button type="submit" busy={busy}>{t("wiring.dry_run")}</Button>
      </div>
      <p className="text-ink-3">{t("wiring.dry_note")}</p>
      <Collapse open={Boolean(result)} lazy>
        <p role={result ? "status" : undefined} data-wiring-verdict={result ? "" : undefined} className="border-t border-line pt-2 text-meta text-ink">{lastVerdict}</p>
      </Collapse>
    </form>
  );
}

function InactiveRows({ phase, q, turn, open, onOpen }: { phase: string; q: string; turn: number; open: string; onOpen: (id: string) => void }) {
  const [page, setPage] = useState(1);
  const read = useRead(`hooks:inactive:${phase}:${q}:${page}`, (signal) => readWiring({ section: "hooks", phase, q, status: "inactive", page }, signal), turn);
  const list = read.data?.list;
  return (
    <LateBody ready={Boolean(list)} error={read.error} onRetry={read.reload} unreadClassName="px-4 py-3">
      {list && (
        <>
          <HookRows rows={list.items ?? []} braked={read.data?.alerts.all_hooks_paused === true} open={open} onOpen={onOpen} onChanged={read.reload} />
          <Pager list={list} folded onPage={(p) => { setPage(p); onOpen(""); }} />
        </>
      )}
    </LateBody>
  );
}

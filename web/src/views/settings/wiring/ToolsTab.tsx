// Tools & MCP: what a new conversation of the chosen kind declares up front, against the tightest cap, and one row for
// each place its tools come from. Opening a row shows its tools, read only.
import { useLayoutEffect, useState } from "react";
import { formatList, t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { ago } from "../../../lib/format";
import { prefillPersona } from "../../../lib/outbox";
import type { Wiring, WiringRow, WiringTool } from "../../../lib/types";
import { pauseWiring, readWiring, readWiringBrick, reloadWiringSource } from "../../../lib/wiring";
import { Button, Collapse, cx, Menu, Switch, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Chevron } from "../../../ui/icons/IconTurn";
import { Away, Here, StatusMark } from "../../../ui/StatusMark";
import { Group, SettingsHint } from "../SettingsParts";
import { Chip, chipClass, Chips, dotted, Fact, Folded, LateBody, OpenRow, Pager, Rows, STALE_DIM_MS, Unread, useDelayed, useRead } from "./parts";
import { kb, kindName, originName, sourceTitle, stateWords, toolName, transportName } from "./words";

/** The kinds with a chip of their own; a menu holds the rest. */
const PICKS = ["main", "supervisor", "worker", "scheduled"];

export function ToolsTab({ turn, arrive = false, onHeader }: { turn: number; arrive?: boolean; onHeader: (h: Wiring) => void }) {
  const [kind, setKind] = useState("main");
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState("");
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const read = useRead(`tools:${kind}:${page}`, (signal) => readWiring({ section: "tools", kind, page }, signal), turn);
  const data = read.data;
  useLayoutEffect(() => { if (data) onHeader(data); }, [data, onHeader]);
  const pick = (k: string) => {
    setKind(k);
    setPage(1);
  };
  const role = data?.tools?.roles[0];
  const shown = data?.tools?.kind ?? kind;
  const waiting = read.stale && !read.error;
  const dim = useDelayed(waiting, STALE_DIM_MS);
  const rest = (data?.tools?.role_options ?? []).map((o) => o.kind).filter((k) => !PICKS.includes(k));
  const away = rest.includes(kind);
  if (!role) return <Unread error={read.error} onRetry={read.reload} />;
  return (
    <div data-wiring-tools="" className={arrive ? "motion-arrive motion-reduce:animate-none!" : undefined}>
      <div className="mb-3">
        <Chips label={t("wiring.kinds")} value={kind} onPick={pick} items={PICKS.map((k) => ({ key: k, label: kindName(k) }))}
          trailing={rest.length > 0 && (
            <button type="button" aria-haspopup="menu" aria-expanded={menu !== null} aria-pressed={away ? true : undefined}
              onClick={(e) => setMenu(menu ? null : e.currentTarget)} className={chipClass(away)}>
              {away ? kindName(kind) : t("wiring.more_kinds")}
              <Chevron open={menu !== null} from="down" size={12} className="text-ink-3" />
            </button>
          )} />
        {menu && <Menu anchor={menu} width={208} onClose={() => setMenu(null)}
          items={rest.map((k) => ({ key: k, label: kindName(k), radio: true, checked: k === kind, onSelect: () => pick(k) }))} />}
      </div>

      {read.error && <Unread error={read.error} onRetry={read.reload} />}
      <div aria-busy={waiting || undefined} className={cx("transition-opacity duration-(--dur-state) motion-reduce:transition-none", dim && "opacity-70")}>
        <Budget role={role} kind={shown} />
        {data?.policy?.pending_revision !== undefined && (
          <p data-wiring-pending="" className="mb-3 text-label text-attention">
            {t("wiring.version_waiting", { active: data.policy.active_revision ?? "—" })}
          </p>
        )}
        <div className="mb-2 flex items-center justify-between gap-2">
          <h3 className="min-w-0 truncate text-label font-medium text-ink-2">{t("wiring.sources")}</h3>
          <button
            type="button"
            data-wiring-connect=""
            onClick={() => void prefillPersona(t("wiring.connect_source_text"))}
            className="touch-hit shrink-0 whitespace-nowrap text-label text-accent-ink underline-offset-2 hover:underline"
          >
            {t("wiring.connect_source")} ›
          </button>
        </div>
        <Sources rows={role.server_summaries} kind={shown} budgetApplies={role.budget_applies} open={open} onOpen={setOpen} onChanged={read.reload} />
        <Pager list={data!.list} onPage={(p) => { setPage(p); setOpen(""); }} />
        <Folded count={data!.list.counts.inactive}><InactiveRows kind={shown} turn={turn} open={open} onOpen={setOpen} /></Folded>
        <div className="mt-3"><Clients /></div>
      </div>
    </div>
  );
}

type OverTone = "attention" | "normal" | "muted";

const OVER_TONE_CLASS: Record<OverTone, string> = {
  attention: "text-attention",
  normal: "text-ink-2",
  muted: "text-ink-3",
};

/** How much the kind declares up front, against the tightest cap of the runtimes. */
function Budget({ role, kind }: { role: NonNullable<Wiring["tools"]>["roles"][number]; kind: string }) {
  const cap = role.budget_bytes ?? 0;
  const pct = cap > 0 ? Math.max(0, Math.min(100, (role.eager_bytes / cap) * 100)) : 0;
  const pinned = role.overflow ?? [];
  const hasPinned = pinned.length > 0;
  const hasOverflow = role.overflow_count > 0 || hasPinned;
  const extra = Math.max(0, role.overflow_count - pinned.length);
  const tone: OverTone = !role.budget_applies ? "muted" : hasPinned ? "attention" : "normal";
  const overText = (() => {
    if (!hasOverflow) return "";
    if (hasPinned) {
      const tools = formatList(pinned.map(toolName), { type: "conjunction", style: "narrow" });
      if (role.budget_applies) {
        const over = kb(Math.max(0, role.eager_bytes - cap));
        return extra > 0
          ? t("wiring.budget_pinned_now_more", { over, tools, count: extra })
          : t("wiring.budget_pinned_now", { over, tools, count: pinned.length });
      }
      return extra > 0
        ? t("wiring.budget_pinned_other_more", { tools, count: extra })
        : t("wiring.budget_pinned_other", { tools, count: pinned.length });
    }
    return role.budget_applies
      ? t("wiring.budget_auto_now", { cap: kb(cap), count: role.overflow_count })
      : t("wiring.budget_over_other", { count: role.overflow_count });
  })();
  const [lastOver, setLastOver] = useState<{ text: string; tone: OverTone } | null>(
    overText ? { text: overText, tone } : null,
  );
  if (overText && (lastOver?.text !== overText || lastOver?.tone !== tone)) {
    setLastOver({ text: overText, tone });
  }
  const barColor = hasPinned && role.budget_applies ? "bg-amber" : "bg-ink-3";
  return (
    <div data-wiring-budget="" className="mb-3 rounded-card bg-surface p-3 shadow-card">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
        <span className="text-meta font-medium text-ink">{t("wiring.budget_title", { kind: kindName(kind) })}</span>
        <span className="text-label text-ink-2 tabular-nums">{t("wiring.budget_value", { used: kb(role.eager_bytes), cap: kb(cap) })}</span>
      </div>
      <div aria-hidden="true" className="mt-2 h-1 overflow-hidden rounded-full bg-field">
        <div
          className={`h-full w-full rounded-full duration-(--dur-layout) motion-reduce:transition-none ${barColor}`}
          style={{
            transform: `translateX(${pct - 100}%)`,
            transitionProperty: "transform, background-color",
            transitionTimingFunction: "var(--ease-out-strong)",
          }}
        />
      </div>
      <Collapse open={hasOverflow} lazy>
        {lastOver && (
          <p className={`pt-2 text-label ${OVER_TONE_CLASS[lastOver.tone]}`}>
            {lastOver.text}
          </p>
        )}
      </Collapse>
      <p className="mt-1 text-label text-ink-3">{t("wiring.budget_note")}</p>
    </div>
  );
}

function counts(row: WiringRow) {
  return dotted([
    t(row.run_on === "computers" ? "wiring.runs_computers" : "wiring.runs_manager"),
    row.eager ? t("wiring.count_eager", { count: row.eager }) : "",
    row.lazy ? t("wiring.count_lazy", { count: row.lazy }) : "",
    row.ask ? t("wiring.count_ask", { count: row.ask }) : "",
    row.off ? t("wiring.count_off", { count: row.off }) : "",
  ]);
}

function mark(row: WiringRow) {
  if (row.paused) return <Icon name="pause" size={12} className="text-ink-3" />;
  if (row.health === "error") return <Icon name="alertCircle" size={12} className="text-red" />;
  if (row.partition === "exception") return <StatusMark state="needs_you" size="sm" />;
  if (row.enabled && row.health === "ready") return <Here />;
  return <Away />;
}

function Sources({ rows, kind, budgetApplies, open, onOpen, onChanged }: {
  rows: WiringRow[]; kind: string; budgetApplies: boolean; open: string; onOpen: (id: string) => void; onChanged: () => void;
}) {
  const [busy, setBusy] = useState("");
  const pause = async (row: WiringRow, paused: boolean) => {
    setBusy(row.id);
    try {
      await pauseWiring({ target: "source", id: row.id, paused });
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
  return (
    <Rows label={t("wiring.sources")}>
      {rows.map((row) => {
        const title = sourceTitle(row);
        const words = row.state === "disabled" ? "" : stateWords(row.state, row.health); // off is said by the fold
        return (
          <OpenRow key={row.id} id={row.id} open={open === row.id} onToggle={() => onOpen(open === row.id ? "" : row.id)}
            lead={mark(row)} title={title} muted={!row.enabled} sub={counts(row)}
            chips={<>
              {words && <Chip tone={row.partition === "exception" ? (row.health === "error" ? "red" : "attention") : undefined}>{words}</Chip>}
              {row.secret_isolated && <Chip>{t("wiring.secret_isolated")}</Chip>}
              {row.health !== "ready" && row.last_observed_at && <Chip>{t("wiring.last_seen", { time: ago(row.last_observed_at) })}</Chip>}
            </>}
            inset={switches}
            trailing={row.pausable && row.enabled && <Switch on={!row.paused} disabled={busy === row.id} label={t("wiring.pause_label", { name: title })} onChange={(on) => void pause(row, !on)} />}>
            <SourceDetail row={row} kind={kind} budgetApplies={budgetApplies} onChanged={onChanged} />
          </OpenRow>
        );
      })}
    </Rows>
  );
}

function SourceDetail({ row, kind, budgetApplies, onChanged }: { row: WiringRow; kind: string; budgetApplies: boolean; onChanged: () => void }) {
  const [lazy, setLazy] = useState(false);
  const [page, setPage] = useState(1);
  const [reloading, setReloading] = useState(false);
  // another kind's tools start from its first page
  const [of, setOf] = useState(kind);
  if (of !== kind) { setOf(kind); setLazy(false); setPage(1); }
  const read = useRead(`brick:source:${row.id}:${kind}:${lazy}:${page}`, (signal) =>
    readWiringBrick(row.id, { kind, include_lazy: lazy ? "1" : undefined, page }, signal));
  const tools = read.data?.tools;
  const canReload = Boolean(row.pausable && row.enabled && !row.paused && ((row.active_revision ?? 0) > 0 || row.activation_state === "active"));
  const reloadSource = async () => {
    setReloading(true);
    try {
      const res = await reloadWiringSource(row.id);
      onChanged();
      read.reload();
      toast(t("wiring.reloaded_toast", { count: res.tools?.length ?? 0 }), "ok");
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setReloading(false);
    }
  };
  return (
    <>
      <dl className="flex flex-col gap-1">
        <Fact name={t("wiring.detail_how")}>{transportName(row.transport, row.run_on)}</Fact>
        <Fact name={t("wiring.detail_where")}>{t(row.run_on === "computers" ? "wiring.runs_computers" : "wiring.runs_manager")}</Fact>
        <Fact name={t("wiring.detail_from")}>{originName(row.origin)}</Fact>
      </dl>
      {row.pending_revision !== undefined && (
        <p className="text-attention">{t("wiring.version_waiting", { active: row.active_revision ?? "—" })}</p>
      )}
      <LateBody ready={Boolean(tools)} error={read.error} onRetry={read.reload}>
        {tools && (
          <div className="flex flex-col gap-3">
            {tools.items.length > 0 && <ul className="divide-y divide-line overflow-hidden rounded-control bg-inset shadow-hairline">{tools.items.map((tool) => <ToolLine key={tool.name} tool={tool} budgetApplies={budgetApplies} />)}</ul>}
            {tools.folded_lazy_count > 0 && (
              <div><Button size="sm" tone="quiet" onClick={() => { setLazy(true); setPage(1); }}>{t("wiring.more_lazy", { count: tools.folded_lazy_count })}</Button></div>
            )}
            {tools.total_pages > 1 && (
              <Pager list={{ page: tools.page, total_pages: tools.total_pages, counts: { total: tools.total, exceptions: 0, regular: tools.total, inactive: 0 } }} onPage={setPage} />
            )}
          </div>
        )}
      </LateBody>
      <div className="flex flex-wrap justify-end gap-2">
        {canReload && (
          <Button size="sm" icon="retry" busy={reloading} onClick={() => void reloadSource()}>{t("wiring.reload_source")}</Button>
        )}
        <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_source_text", { name: sourceTitle(row) }))}>{t("wiring.ask_change")}</Button>
      </div>
    </>
  );
}

function ToolLine({ tool, budgetApplies }: { tool: WiringTool; budgetApplies: boolean }) {
  const pinnedOverflow = Boolean(tool.overflow && tool.override && tool.exposure === "eager");
  return (
    <li className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2">
      <span className="min-w-0 max-w-full flex-1 basis-48">
        <span className="block truncate text-meta text-ink">{toolName(tool.name)}</span>
        <span className="block truncate font-mono text-label text-ink-3">{tool.name}{tool.bytes ? ` · ${kb(tool.bytes)}` : ""}</span>
      </span>
      {/* the chips go to the next line together when the name leaves no room, and wrap there when one line is too short */}
      <span className="flex max-w-full flex-wrap gap-1.5">
        {tool.floor && <Chip>{t("wiring.floor")}</Chip>}
        {tool.override && <Chip>{t("wiring.override")}</Chip>}
        {tool.overflow && (pinnedOverflow
          ? <Chip tone={budgetApplies ? "attention" : undefined}>{t("wiring.over_limit")}</Chip>
          : <Chip>{t("wiring.auto_on_demand")}</Chip>)}
        <Chip>{t(`wiring.exposure_${tool.exposure}`)}</Chip>
        <Chip>{t(`wiring.approval_${tool.approval}`)}</Chip>
      </span>
    </li>
  );
}

/** The sources switched off. */
function InactiveRows({ kind, turn, open, onOpen }: { kind: string; turn: number; open: string; onOpen: (id: string) => void }) {
  const [page, setPage] = useState(1);
  const [of, setOf] = useState(kind);
  if (of !== kind) { setOf(kind); setPage(1); }
  const read = useRead(`tools:inactive:${kind}:${page}`, (signal) => readWiring({ section: "tools", kind, status: "inactive", page }, signal), turn);
  const role = read.data?.tools?.roles[0];
  const rows = role?.server_summaries;
  return (
    <LateBody ready={Boolean(rows)} error={read.error} onRetry={read.reload} unreadClassName="px-4 py-3">
      {rows && (
        <>
          <Sources rows={rows} kind={kind} budgetApplies={Boolean(role?.budget_applies)} open={open} onOpen={onOpen} onChanged={read.reload} />
          <Pager list={read.data!.list} folded onPage={(p) => { setPage(p); onOpen(""); }} />
        </>
      )}
    </LateBody>
  );
}

/** How each client loads what is declared: what each one is known to do, folded until asked. */
function Clients() {
  const [shown, setShown] = useState(false);
  return (
    <Group anchor="wiring-clients">
      <button type="button" aria-expanded={shown} onClick={() => setShown((s) => !s)}
        className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-2 transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11">
        <span className="flex-1">{t("wiring.clients")}</span>
        <Chevron open={shown} from="down" size={12} className="shrink-0 text-ink-3" />
      </button>
      <Collapse open={shown} lazy>
        <div>
          <SettingsHint>{t("wiring.clients_claude")}</SettingsHint>
          <SettingsHint>{t("wiring.clients_agy")}</SettingsHint>
          <SettingsHint>{t("wiring.clients_codex")}</SettingsHint>
          <SettingsHint>{t("wiring.clients_custom")}</SettingsHint>
        </div>
      </Collapse>
    </Group>
  );
}

// Tools & MCP: what a new conversation of the chosen kind declares up front, against the tightest cap, and one row for
// each place its tools come from. Opening a row shows its tools, read only.
import { useEffect, useState } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import { ago } from "../../../lib/format";
import { prefillPersona } from "../../../lib/outbox";
import type { Wiring, WiringRow, WiringTool } from "../../../lib/types";
import { pauseWiring, readWiring, readWiringBrick } from "../../../lib/wiring";
import { Button, Collapse, Menu, Switch, toast } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { Chevron } from "../../../ui/icons/IconTurn";
import { Away, Here, StatusMark } from "../../../ui/StatusMark";
import { SettingsHint, Group } from "../SettingsParts";
import { Chip, Chips, dotted, Fact, Folded, OpenRow, Pager, Rows, Unread, useRead } from "./parts";
import { kb, kindName, originName, sourceTitle, stateWords, toolName, transportName } from "./words";

/** The kinds with a chip of their own; a menu holds the rest. */
const PICKS = ["main", "supervisor", "worker", "scheduled"];

export function ToolsTab({ turn, onHeader }: { turn: number; onHeader: (h: Wiring) => void }) {
  const [kind, setKind] = useState("main");
  const [page, setPage] = useState(1);
  const [open, setOpen] = useState("");
  const [menu, setMenu] = useState<HTMLElement | null>(null);
  const read = useRead(`${kind} ${page} ${turn}`, (signal) => readWiring({ section: "tools", kind, page }, signal));
  const data = read.data;
  useEffect(() => { if (data) onHeader(data); }, [data]);
  const pick = (k: string) => {
    setKind(k);
    setPage(1);
    setOpen("");
  };
  const role = data?.tools?.roles[0];
  const rest = (data?.tools?.role_options ?? []).map((o) => o.kind).filter((k) => !PICKS.includes(k));
  const away = rest.includes(kind);
  return (
    <div data-wiring-tools="">
      <div className="mb-3">
        <Chips label={t("wiring.kinds")} value={kind} onPick={pick} items={PICKS.map((k) => ({ key: k, label: kindName(k) }))}
          trailing={rest.length > 0 && (
            <button type="button" aria-haspopup="menu" aria-expanded={menu !== null} aria-pressed={away ? true : undefined}
              onClick={(e) => setMenu(menu ? null : e.currentTarget)}
              className={`touch-hit inline-flex h-7 shrink-0 items-center gap-1.5 rounded-control px-2.5 text-meta whitespace-nowrap pointer-coarse:h-9 ${away ? "bg-accent-tint text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink"}`}>
              {away ? kindName(kind) : t("wiring.more_kinds")}
              <Chevron open={menu !== null} from="down" size={12} className="text-ink-3" />
            </button>
          )} />
        {menu && <Menu anchor={menu} width={208} onClose={() => setMenu(null)}
          items={rest.map((k) => ({ key: k, label: kindName(k), radio: true, checked: k === kind, onSelect: () => pick(k) }))} />}
      </div>

      {!role || data?.tools?.kind !== kind ? <Unread error={read.error} onRetry={read.reload} /> : (
        <>
          {read.error && <Unread error={read.error} onRetry={read.reload} />}
          <Budget role={role} kind={kind} />
          {data?.policy?.pending_revision !== undefined && (
            <p data-wiring-pending="" className="mb-3 text-label text-attention">
              {t("wiring.version_waiting", { active: data.policy.active_revision ?? "—" })}
            </p>
          )}
          <Sources rows={role.server_summaries} kind={kind} open={open} onOpen={setOpen} onChanged={read.reload} />
          <Pager list={data!.list} onPage={(p) => { setPage(p); setOpen(""); }} />
          <Folded count={data!.list.counts.inactive}><InactiveRows kind={kind} turn={turn} open={open} onOpen={setOpen} /></Folded>
          <div className="mt-3"><Clients /></div>
        </>
      )}
    </div>
  );
}

/** How much the kind declares up front, against the tightest cap of the runtimes. */
function Budget({ role, kind }: { role: NonNullable<Wiring["tools"]>["roles"][number]; kind: string }) {
  const cap = role.budget_bytes ?? 0;
  const over = cap > 0 && role.eager_bytes > cap;
  return (
    <div data-wiring-budget="" className="mb-3 rounded-card bg-surface p-3 shadow-card">
      <div className="flex flex-wrap items-baseline justify-between gap-x-3 gap-y-0.5">
        <span className="text-meta font-medium text-ink">{t("wiring.budget_title", { kind: kindName(kind) })}</span>
        <span className="text-label text-ink-2 tabular-nums">{t("wiring.budget_value", { used: kb(role.eager_bytes), cap: kb(cap) })}</span>
      </div>
      <div aria-hidden="true" className="mt-2 h-1 overflow-hidden rounded-full bg-field">
        <div className={over && role.budget_applies ? "h-full bg-amber" : "h-full bg-ink-3"} style={{ width: `${cap ? Math.min(100, (role.eager_bytes / cap) * 100) : 0}%` }} />
      </div>
      {role.overflow_count > 0 && (
        <p className={`mt-2 text-label ${role.budget_applies ? "text-attention" : "text-ink-3"}`}>
          {role.budget_applies
            ? t("wiring.budget_over_now", { over: kb(Math.max(0, role.eager_bytes - cap)), count: role.overflow_count })
            : t("wiring.budget_over_other", { count: role.overflow_count })}
        </p>
      )}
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

function Sources({ rows, kind, open, onOpen, onChanged }: { rows: WiringRow[]; kind: string; open: string; onOpen: (id: string) => void; onChanged: () => void }) {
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
            {open === row.id && <SourceDetail row={row} kind={kind} />}
          </OpenRow>
        );
      })}
    </Rows>
  );
}

function SourceDetail({ row, kind }: { row: WiringRow; kind: string }) {
  const [lazy, setLazy] = useState(false);
  const [page, setPage] = useState(1);
  const read = useRead(`${row.id} ${kind} ${lazy} ${page}`, (signal) =>
    readWiringBrick(row.id, { kind, include_lazy: lazy ? "1" : undefined, page }, signal));
  const tools = read.data?.tools;
  return (
    <>
      <dl className="flex flex-col gap-1">
        <Fact name={t("wiring.detail_how")}>{transportName(row.transport)}</Fact>
        <Fact name={t("wiring.detail_where")}>{t(row.run_on === "computers" ? "wiring.runs_computers" : "wiring.runs_manager")}</Fact>
        <Fact name={t("wiring.detail_from")}>{originName(row.origin)}</Fact>
      </dl>
      {row.pending_revision !== undefined && (
        <p className="text-attention">{t("wiring.version_waiting", { active: row.active_revision ?? "—" })}</p>
      )}
      {!tools ? <Unread error={read.error} onRetry={read.reload} /> : (
        <>
          {tools.items.length > 0 && <ul className="divide-y divide-line rounded-control border border-line">{tools.items.map((tool) => <ToolLine key={tool.name} tool={tool} />)}</ul>}
          {tools.folded_lazy_count > 0 && (
            <div><Button size="sm" tone="quiet" onClick={() => { setLazy(true); setPage(1); }}>{t("wiring.more_lazy", { count: tools.folded_lazy_count })}</Button></div>
          )}
          {tools.total_pages > 1 && (
            <Pager list={{ page: tools.page, total_pages: tools.total_pages, counts: { total: tools.total, exceptions: 0, regular: tools.total, inactive: 0 } }} onPage={setPage} />
          )}
        </>
      )}
      <div className="flex justify-end">
        <Button size="sm" icon="chat" onClick={() => void prefillPersona(t("wiring.ask_source_text", { name: sourceTitle(row) }))}>{t("wiring.ask_change")}</Button>
      </div>
    </>
  );
}

function ToolLine({ tool }: { tool: WiringTool }) {
  return (
    <li className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-1 px-3 py-2">
      <span className="min-w-48 flex-1">
        <span className="block truncate text-meta text-ink">{toolName(tool.name)}</span>
        <span className="block truncate font-mono text-label text-ink-3">{tool.name}{tool.bytes ? ` · ${kb(tool.bytes)}` : ""}</span>
      </span>
      {/* the chips go to the next line together when the name leaves no room */}
      <span className="flex gap-2">
        {tool.floor && <Chip>{t("wiring.floor")}</Chip>}
        {tool.override && <Chip>{t("wiring.override")}</Chip>}
        {tool.overflow && <Chip tone="attention">{t("wiring.over_limit")}</Chip>}
        <Chip>{t(`wiring.exposure_${tool.exposure}`)}</Chip>
        <Chip>{t(`wiring.approval_${tool.approval}`)}</Chip>
      </span>
    </li>
  );
}

/** The sources switched off. */
function InactiveRows({ kind, turn, open, onOpen }: { kind: string; turn: number; open: string; onOpen: (id: string) => void }) {
  const [page, setPage] = useState(1);
  const read = useRead(`${kind} ${page} ${turn}`, (signal) => readWiring({ section: "tools", kind, status: "inactive", page }, signal));
  const rows = read.data?.tools?.roles[0]?.server_summaries;
  if (!rows) return <div className="px-4 py-3"><Unread error={read.error} onRetry={read.reload} /></div>;
  return (
    <>
      <Sources rows={rows} kind={kind} open={open} onOpen={onOpen} onChanged={read.reload} />
      <Pager list={read.data!.list} folded onPage={(p) => { setPage(p); onOpen(""); }} />
    </>
  );
}

/** How each client loads what is declared: what each one is known to do, folded until asked. */
function Clients() {
  const [shown, setShown] = useState(false);
  return (
    <Group anchor="wiring-clients">
      <button type="button" aria-expanded={shown} onClick={() => setShown((s) => !s)}
        className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-2 hover:bg-hover focus-ring-inset pointer-coarse:min-h-11">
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

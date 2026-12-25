// Lazily loaded overlay for entity references: candidate disambiguation picker,
// historical decision detail card, and plan associated-tasks view. Loaded only
// on click so startup and idle bundles pay zero bytes.

import { formatDate, t } from "../i18n";
import {
  openEntityCandidate,
  useTodosByIds,
  type EntityReferenceOverlayPayload,
} from "../lib/entity-reference-live";
import { STATE_LABEL, stateName } from "../lib/state-labels";
import type { AgentState, EntityReferenceCandidate } from "../lib/types";
import { Button, cx, Dialog } from "./atoms";
import { Icon } from "./icons";
import { StatusMark } from "./StatusMark";

export interface EntityReferenceOverlayProps {
  open: boolean;
  payload: EntityReferenceOverlayPayload;
  onClose: () => void;
  onSelectCandidate: (candidate: EntityReferenceCandidate) => void;
}

function candidateAgentState(c: EntityReferenceCandidate): AgentState {
  if (c.offline || c.archived || c.status === "offline") return "offline";
  const st = c.status as AgentState;
  return Object.hasOwn(STATE_LABEL, st) ? st : "unknown";
}

function planStateLabel(state: string): string {
  if (state === "started") return t("entity-ref-overlay.plan_state_started");
  if (state === "dismissed") return t("entity-ref-overlay.plan_state_dismissed");
  return t("entity-ref-overlay.plan_state_open");
}

function decisionClosedStatus(state: string): string {
  switch (state) {
    case "pending":
      return stateName("needs_you");
    case "executing":
      return stateName("working");
    case "snoozed":
      return stateName("waiting");
    case "failed":
      return stateName("failed");
    default:
      return stateName("done");
  }
}

export function EntityReferenceOverlay({
  open,
  payload,
  onClose,
  onSelectCandidate,
}: EntityReferenceOverlayProps) {
  if (payload.mode === "candidates") {
    const title = payload.kind === "todo"
      ? t("entity-ref-overlay.pick_title_todo")
      : t("entity-ref-overlay.pick_title_agent");
    return (
      <Dialog open={open} onClose={onClose} title={title} width={520}>
        <div className="flex flex-col gap-3" data-entity-ref-picker>
          <p className="text-label text-ink-2">
            {t("entity-ref-overlay.pick_subtitle", { raw: payload.raw })}
          </p>
          {!payload.complete && (
            <div
              role="status"
              data-entity-ref-incomplete
              className="flex items-start gap-2 rounded-control border border-line bg-field px-3 py-2 text-label text-attention"
            >
              <Icon name="info" size={14} className="mt-0.5 shrink-0" />
              <span>{t("entity-ref-overlay.incomplete_notice")}</span>
            </div>
          )}
          <div className="flex max-h-[55vh] max-sm:max-h-none flex-col gap-1.5 overflow-y-auto p-ring -m-ring scroll-p-ring">
            {payload.candidates.map((c) => {
              const key = `${c.kind}:${c.machine_id ?? ""}:${c.id}`;
              const agentState = c.kind === "agent" ? candidateAgentState(c) : undefined;
              const statusText = c.kind === "agent"
                ? STATE_LABEL[agentState!]
                : c.done
                  ? t("entity-ref-overlay.done_badge")
                  : stateName("working");
              return (
                <div key={key} className="flex min-w-0 items-stretch gap-1.5">
                <button
                  type="button"
                  data-entity-candidate={c.id}
                  data-entity-candidate-machine={c.machine_id}
                  onClick={() => onSelectCandidate(c)}
                  className="flex min-w-0 flex-1 items-start gap-2.5 rounded-control border border-line bg-surface px-3 py-2.5 text-left transition-colors hover:border-line-strong hover:bg-hover"
                >
                  <span className="mt-1 flex w-4 shrink-0 justify-center">
                    {c.kind === "agent" && agentState ? (
                      <StatusMark state={agentState} size="sm" />
                    ) : (
                      <Icon
                        name={c.done ? "check" : "todo"}
                        size={14}
                        className={c.done ? "text-ink-3" : "text-accent-ink"}
                      />
                    )}
                  </span>
                  <span className="min-w-0 flex-1">
                    <span className="block truncate text-meta font-medium text-ink">
                      {c.title || t("entity-ref-overlay.untitled")}
                    </span>
                    <span className="mt-0.5 flex flex-wrap items-center gap-x-2 gap-y-0.5 text-label text-ink-2">
                      <span className="font-mono text-submeta text-ink-3">{c.id}</span>
                      {(c.machine_name || c.machine_id) && (
                        <span>{c.machine_name || c.machine_id}</span>
                      )}
                      <span>{statusText}</span>
                      {c.archived && (
                        <span className="rounded-chip bg-field px-1.5 py-0.5 text-submeta text-ink-2">
                          {t("entity-ref-overlay.archived_badge")}
                        </span>
                      )}
                    </span>
                  </span>
                  <Icon name="chevronRight" size={14} className="mt-1 shrink-0 text-ink-3" />
                </button>
                </div>
              );
            })}
          </div>
        </div>
      </Dialog>
    );
  }

  if (payload.mode === "decision") {
    const d = payload.decision;
    const picked = d.card.actions.find((a) => a.id === d.action_id);
    const at = d.closed_at || d.resolved_at || d.updated_at || d.created_at;
    return (
      <Dialog open={open} onClose={onClose} title={t("entity-ref-overlay.decision_title")} width={520}>
        <div className="flex flex-col gap-3" data-entity-ref-decision={d.id}>
          <div className="flex flex-wrap items-center gap-1.5 text-label text-ink-2">
            <span className="rounded-chip bg-field px-1.5 py-0.5 font-mono text-submeta text-ink-2">{d.id}</span>
            <span className="rounded-chip bg-field px-1.5 py-0.5 font-medium text-ink">
              {decisionClosedStatus(d.state)}
            </span>
            {d.card.source_label && (
              <span className="rounded-chip bg-field px-1.5 py-0.5">{d.card.source_label}</span>
            )}
            {at && Number.isFinite(Date.parse(at)) && (
              <time dateTime={at} className="text-ink-3">
                {formatDate(at, { dateStyle: "short", timeStyle: "short" })}
              </time>
            )}
          </div>
          <h3 className="text-card-title font-semibold text-ink [overflow-wrap:anywhere]">
            {d.card.title || d.id}
          </h3>
          {d.card.summary && (
            <p className="text-meta leading-relaxed text-ink-2 [overflow-wrap:anywhere]">{d.card.summary}</p>
          )}
          {!!d.card.facts?.length && (
            <dl className="grid min-w-0 grid-cols-[auto_minmax(0,1fr)] gap-x-3 gap-y-1 rounded-control bg-inset px-3 py-2 text-label">
              {d.card.facts.slice(0, 6).map((f, i) => [
                <dt key={`k${i}`} className="text-ink-3">{f.k}</dt>,
                <dd key={`v${i}`} className="min-w-0 text-ink-2 [overflow-wrap:anywhere]">{f.v}</dd>,
              ])}
            </dl>
          )}
          {d.custom_text ? (
            <p className="text-meta text-accent-ink [overflow-wrap:anywhere]">
              {t("entity-ref-overlay.decision_custom", { text: d.custom_text })}
            </p>
          ) : picked || d.action_id ? (
            <p className="text-meta text-accent-ink [overflow-wrap:anywhere]">
              {t("entity-ref-overlay.decision_answer", { answer: picked?.label ?? d.action_id ?? "" })}
            </p>
          ) : null}
          {d.note && (
            <p className="text-label text-ink-2 [overflow-wrap:anywhere]">
              {t("entity-ref-overlay.decision_note", { note: d.note })}
            </p>
          )}
          {d.outcome_summary && (
            <p className="text-label text-ink-2 [overflow-wrap:anywhere]">{d.outcome_summary}</p>
          )}
          {(d.todo_id || d.card.deep_link) && (
            <div className="flex flex-wrap items-center gap-2 border-t border-line pt-2.5">
              {d.todo_id && (
                <Button
                  size="sm"
                  tone="primary"
                  onClick={() => {
                    onClose();
                    openEntityCandidate({ kind: "todo", id: d.todo_id! });
                  }}
                >
                  {t("entity-ref-overlay.decision_open_todo")}
                </Button>
              )}
              {d.card.deep_link && (
                <a
                  href={d.card.deep_link}
                  target="_blank"
                  rel="noopener noreferrer"
                  className="inline-flex h-8 items-center gap-1 rounded-control px-2.5 text-label font-medium text-accent-ink hover:bg-hover hover:underline"
                >
                  <Icon name="external" size={13} />
                  <span>{t("entity-ref-overlay.decision_open_link")}</span>
                </a>
              )}
            </div>
          )}
        </div>
      </Dialog>
    );
  }

  return (
    <PlanOverlayDialog
      open={open}
      onClose={onClose}
      planId={payload.planId}
      title={payload.title}
      state={payload.state}
      todoIds={payload.todoIds}
    />
  );
}

function PlanOverlayDialog({
  open,
  onClose,
  planId,
  title,
  state,
  todoIds,
}: {
  open: boolean;
  onClose: () => void;
  planId: string;
  title?: string;
  state: string;
  todoIds: readonly string[];
}) {
  const rows = useTodosByIds(todoIds);
  return (
    <Dialog open={open} onClose={onClose} title={t("entity-ref-overlay.plan_title")} width={520}>
      <div className="flex flex-col gap-3" data-entity-ref-plan={planId}>
        <div className="flex flex-wrap items-center gap-2 text-label text-ink-2">
          <span className="rounded-chip bg-field px-1.5 py-0.5 font-mono text-submeta">{planId}</span>
          <span className="rounded-chip bg-field px-1.5 py-0.5 font-medium text-ink">
            {planStateLabel(state)}
          </span>
        </div>
        {title && <p className="text-meta font-medium text-ink [overflow-wrap:anywhere]">{title}</p>}
        {rows.length === 0 ? (
          <p className="text-meta text-ink-2">{t("entity-ref-overlay.plan_no_tasks")}</p>
        ) : (
          <div className="flex max-h-[55vh] max-sm:max-h-none flex-col gap-1.5 overflow-y-auto p-ring -m-ring scroll-p-ring">
            {rows.map((row) => (
              <div key={row.id} className="flex min-w-0 items-stretch gap-1.5">
              <button
                type="button"
                data-entity-plan-todo={row.id}
                onClick={() => {
                  onClose();
                  openEntityCandidate({ kind: "todo", id: row.id });
                }}
                className="flex min-w-0 flex-1 items-center gap-2.5 rounded-control border border-line bg-surface px-3 py-2 text-left transition-colors hover:border-line-strong hover:bg-hover"
              >
                <Icon
                  name={row.done ? "check" : "todo"}
                  size={14}
                  className={cx("shrink-0", row.done ? "text-ink-3" : "text-accent-ink")}
                />
                <span className="min-w-0 flex-1">
                  <span className="block truncate text-meta font-medium text-ink">
                    {row.title || row.id}
                  </span>
                  <span className="block font-mono text-submeta text-ink-3">{row.id}</span>
                </span>
                {row.statusLabel && (
                  <span className="shrink-0 text-label text-ink-2">{row.statusLabel}</span>
                )}
                <Icon name="chevronRight" size={14} className="shrink-0 text-ink-3" />
              </button>
              </div>
            ))}
          </div>
        )}
      </div>
    </Dialog>
  );
}

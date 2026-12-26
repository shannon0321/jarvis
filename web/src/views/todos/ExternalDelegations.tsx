import { useCallback, useEffect, useLayoutEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { ago } from "../../lib/format";
import { otherManager, pinManagerAt, useChosenManager } from "../../lib/manager-choice";
import {
  A2A_FILTER_ORDER, a2aActive, a2aArtifactViews, a2aStateKey, a2aV1StateKey, cancelA2ATask,
  getA2ATask, listA2ATasks, type A2AArtifactView, type A2AFilter,
} from "../../lib/peer-a2a";
import { href, navigate } from "../../lib/router";
import type { A2ACallbackRef, A2ATask } from "../../lib/types";
import { Button, Collapse, cx, IconButton, Loading, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { PageHead } from "../../ui/PageHead";
import { ErrorNotice } from "../../ui/ErrorNotice";
import { A2AChip, A2AStateBadge, A2AV1StateBadge } from "../../ui/A2ABadges";
import { A2AArtifactList } from "./A2AArtifactList";

const REFRESH_MS = 15_000;

function refText(ref: A2ACallbackRef): string {
  switch (ref.kind) {
    case "todo":
    case "decision":
    case "inbox":
      return t(`outbox.a2a_ref_${ref.kind}`);
    case "conversation":
      return ref.id === "main" ? t("outbox.a2a_ref_main") : t("outbox.a2a_ref_conversation");
  }
  return t("outbox.a2a_ref_conversation");
}

function intentText(intent: string): string {
  return ["send_message", "remind_review", "query_context", "recall_message"].includes(intent) ? t(`outbox.a2a_intent_${intent}`) : t("outbox.a2a_intent_custom");
}

type Props = { focus?: string };

export function ExternalDelegations(props: Props) {
  const manager = useChosenManager();
  useLayoutEffect(() => pinManagerAt(["/a2a"], otherManager(manager ?? undefined)), [manager]);
  return <Delegations key={manager} {...props} />;
}

function Delegations({ focus }: Props) {
  const [filter, setFilter] = useState<A2AFilter>("all");
  // what was read, and for which tab: one tab never shows another's tasks
  const [listing, setListing] = useState<{ scope: string; rows: A2ATask[] } | null>(null);
  const scope = focus ?? filter;
  const tasks = listing?.scope === scope ? listing.rows : null;
  const [failed, setFailed] = useState<{ scope: string; text: string } | null>(null);
  const error = failed?.scope === scope ? failed.text : "";
  const [busy, setBusy] = useState("");
  const asked = useRef(0);
  const load = useCallback(async () => {
    const n = ++asked.current;
    try {
      const rows = focus ? [await getA2ATask(focus)] : (await listA2ATasks(filter)).tasks;
      if (n !== asked.current) return;
      setListing({ scope, rows });
      setFailed(null);
    } catch (e) {
      if (n === asked.current) setFailed({ scope, text: errorText(e) });
    }
  }, [focus, filter, scope]);

  useEffect(() => {
    void load();
    const timer = window.setInterval(() => { if (document.visibilityState === "visible") void load(); }, REFRESH_MS);
    return () => { asked.current++; window.clearInterval(timer); };
  }, [load]);

  // load is a new function after each change of view, so a cancel answered after one leaves the new view's read alone
  const latest = useRef(load);
  latest.current = load;
  const cancel = async (task: A2ATask) => {
    setBusy(task.task_id);
    try {
      const next = await cancelA2ATask(task.task_id);
      if (latest.current === load) asked.current++;
      setListing((l) => l && { ...l, rows: l.rows.map((x) => (x.task_id === next.task_id ? next : x)) });
      toast(t("outbox.a2a_cancelled"), "ok");
    } catch (e) {
      toast(errorText(e), "error");
    } finally {
      setBusy("");
    }
  };

  return (
    <div className="flex h-full flex-col" data-delegations="">
      <PageHead><h1 className="min-w-0 flex-1 truncate text-card-title font-semibold text-ink">{t("todos.delegations")}</h1></PageHead>
      <div className="min-h-0 flex-1 overflow-y-auto">
        <div className="mx-auto flex max-w-[880px] flex-col gap-4 px-4 py-5 sm:px-8">
          <div className="flex flex-wrap items-center gap-2">
            {focus ? <Button tone="quiet" icon="chevronLeft" onClick={() => navigate({ name: "todos", view: "external" })}>
              {t("outbox.a2a_back")}
            </Button> : (
              <div className="flex flex-wrap items-center gap-1.5" role="tablist" aria-label={t("outbox.a2a_filter_label")}>
                {A2A_FILTER_ORDER.map((f) => (
                  <button key={f} type="button" role="tab" aria-selected={filter === f} onClick={() => setFilter(f)}
                    className={cx("touch-hit h-8 rounded-chip px-3 text-label transition-colors duration-(--dur-touch) active:bg-hover-2", filter === f ? "bg-hover font-semibold text-ink" : "text-ink-2 hover:bg-hover")}>
                    {t(`outbox.a2a_filter_${f}`)}
                  </button>
                ))}
              </div>
            )}
            <div className="ml-auto flex items-center gap-1">
              <a className="touch-hit text-label text-accent-ink" href={href({ name: "settings" }) + "?tab=connections"}
                onClick={(e) => {
                  if (!e.ctrlKey && !e.metaKey && !e.shiftKey && !e.altKey && e.button === 0) {
                    e.preventDefault();
                    navigate("/settings?tab=connections");
                  }
                }}>{t("outbox.a2a_manage")}</a>
              <IconButton icon="retry" label={t("outbox.refresh")} onClick={() => void load()} />
            </div>
          </div>
          {error && <ErrorNotice message={t("outbox.a2a_load_failed")} details={error} />}
          {!error && tasks === null && <Loading />}
          {tasks?.length === 0 && (
            <div className="flex flex-col items-center gap-2 py-16 text-center" role="status">
              <p className="text-card-title font-semibold text-ink">{t("outbox.a2a_empty")}</p>
              <p className="text-meta text-ink-2">{t("outbox.a2a_empty_detail")}</p>
              <Button tone="quiet" onClick={() => navigate({ name: "persona" })}>{t("outbox.a2a_back_chat")}</Button>
            </div>
          )}
          <ul className="flex flex-col gap-3" aria-label={t("todos.delegations")}>
            {tasks?.map((task) => <TaskRow key={task.task_id} task={task} peerName={task.peer_id}
              focused={focus === task.task_id} busy={busy} onCancel={(row) => void cancel(row)} />)}
          </ul>
        </div>
      </div>
    </div>
  );
}

/** Whether the peer's own A2A state says what the task's state already does (completed and TASK_STATE_COMPLETED):
 *  then its badge is not drawn twice. */
function sameState(task: A2ATask): boolean {
  const own = a2aV1StateKey(task.a2a_state);
  const ours = a2aStateKey(task.state);
  return !!own && !!ours && t(`outbox.a2a_v1_state_${own}`) === t(`outbox.a2a_state_${ours}`);
}

function TaskRow({ task, peerName, focused, busy, onCancel }: {
  task: A2ATask; peerName: string; focused: boolean; busy: string; onCancel: (task: A2ATask) => void;
}) {
  const [open, setOpen] = useState(false);
  const [artifacts, setArtifacts] = useState<A2AArtifactView[] | null>(null);
  const [failed, setFailed] = useState("");
  const count = task.artifact_count ?? 0;
  const toggle = async () => {
    const next = !open;
    setOpen(next);
    if (!next || artifacts) return;
    try {
      setFailed("");
      setArtifacts(a2aArtifactViews((await getA2ATask(task.task_id)).artifacts));
    } catch (e) {
      setFailed(errorText(e));
    }
  };
  const panel = `a2a-artifacts-${task.task_id}`;
  return (
    <li data-a2a-task={task.task_id} className={cx("flex flex-col gap-2 rounded-card bg-surface p-3", focused ? "shadow-[0_0_0_1px_var(--accent)]" : "shadow-card")}>
      <div className="flex flex-wrap items-center gap-1.5">
        <A2AStateBadge state={task.state} />
        {task.a2a_state && !sameState(task) && <A2AV1StateBadge state={task.a2a_state} />}
        <span className="inline-flex min-h-5 max-w-full break-all items-center rounded-chip bg-field px-2 text-label text-ink-2">{peerName}</span>
        {task.binding && task.binding !== "persona-push-v1" && (
          <A2AChip data-a2a-binding={task.binding}>{task.binding === "standard-a2a-v1" ? t("outbox.a2a_binding_standard") : task.binding === "reverse-pull-lease" ? t("outbox.a2a_binding_lease") : t("outbox.a2a_unknown")}</A2AChip>
        )}
        {task.intent !== "custom" && <span className="text-label text-ink-2">{intentText(task.intent)}</span>}
        <span className="ml-auto shrink-0 text-label text-ink-3">{ago(task.updated_at)}</span>
      </div>
      <p className="whitespace-pre-wrap break-words text-meta text-ink line-clamp-4">{task.instruction}</p>
      {task.state === "blocked_dlp" && (
        <p className="flex items-start gap-1.5 text-meta text-red">
          <Icon name="alertCircle" size={12} className="mt-1 shrink-0" />
          <span className="min-w-0 break-words">{t("outbox.a2a_blocked_hint")}</span>
        </p>
      )}
      {task.summary && (
        <div className="flex items-start gap-1.5 rounded-control bg-inset px-2.5 py-1.5 text-meta text-ink-2" data-a2a-summary="">
          {task.state === "completed" && <Icon name="check" size={12} className="mt-1 shrink-0 text-green" />}
          <span className="min-w-0 break-words"><span className="font-medium">{t("outbox.a2a_summary")}</span> {task.summary}</span>
        </div>
      )}
      {task.error && task.state !== "blocked_dlp" && <p className="text-meta text-ink-2">{t("outbox.last_error", { error: task.error })}</p>}
      {/* one child of the card: a folded list of artifacts takes no room, not even the gap */}
      <div>
        <div className="flex flex-wrap items-center gap-x-1.5 text-label text-ink-3">
          <span className="break-words">{t("outbox.a2a_returns_to", { where: refText(task.callback_ref) })}</span>
          {task.routed_at && <span>{t("outbox.a2a_routed")}</span>}
          <span className="ml-auto flex items-center gap-1">
            {count > 0 && (
              <Button size="sm" tone="quiet" icon="layers" expanded={open} aria-controls={panel} onClick={() => void toggle()} testId="a2a-artifacts-toggle">
                {t("outbox.a2a_artifacts_count", { count })}
              </Button>
            )}
            {a2aActive(task.state) && (
              <Button size="sm" tone="quiet" busy={busy === task.task_id} disabled={busy !== ""} onClick={() => onCancel(task)}>
                {t("outbox.a2a_cancel")}
              </Button>
            )}
          </span>
        </div>
        {count > 0 && (
          <Collapse open={open} lazy>
            <div id={panel} className="pt-3">
              {failed ? <p className="text-meta text-red">{t("outbox.a2a_artifacts_failed", { error: failed })}</p>
                : artifacts ? <A2AArtifactList artifacts={artifacts} /> : <Loading />}
            </div>
          </Collapse>
        )}
      </div>
    </li>
  );
}

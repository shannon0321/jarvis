// The `brief` item of a morning or evening routine's conversation: the fixed part of the run (what waits for the user,
// what happened in the last hours, what is to be verified), as the hub worked it out when the run started; the same
// rows as the Lark card, with task progress and questions that can wait
import { openAgent, openTask } from "../../lib/handoff";
import { navigate } from "../../lib/router";
import { conversationRoute } from "../../lib/conversation-page";
import { useRef, useState } from "react";
import { errorText } from "../../lib/api";
import { mainConversationMachine } from "../../lib/feed-cache";
import { outboxKey, sendToSession } from "../../lib/outbox";
import { pickedLauncher, pickedModel } from "../../lib/assistant-chat";
import { getState, putTodo, useStore } from "../../lib/store";
import { seeTodo } from "../../lib/todo-actions";
import { heldDelivery } from "../../lib/todos";
import { briefBody, failedKey, handledLater, type BriefBody, type BriefRow, type BriefUnshipped, type FeedItem } from "../../lib/feed";
import { shortDuration } from "../../lib/format";
import { formatDate, t } from "../../i18n";
import { Button, cx, toast } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { TodoStageBar } from "../TodoStageBar";

/** A section's rows shown at once (the hub cuts the lists as its card does; the totals say how many there were). */
export function Section({ icon, tint, title, children }: { icon: IconName; tint: string; title: string; children: React.ReactNode }) {
  return (
    <section className="border-t border-line py-2 first:border-t-0" data-brief-section>
      <div role="heading" aria-level={3} className="mb-1 flex items-center gap-2 text-[12.5px] font-medium text-ink-2">
        <span className={cx("flex size-6 items-center justify-center rounded-control", tint)}>
          <Icon name={icon} size={13} />
        </span>
        {title}
      </div>
      <div className="flex flex-col">{children}</div>
    </section>
  );
}

function More({ n, text = "assistant-brief.more" }: { n: number; text?: string }) {
  return n > 0 ? <div className="py-1 text-label text-ink-2">{t(text, { n })}</div> : null;
}

/** A link the hub gave, if it is a web address: anything else is not drawn as one. */
function webLink(link?: string): string | undefined {
  return link && /^https?:\/\//i.test(link) ? link : undefined;
}

/** Opens the chat a waiting or later row came from in the app (#12055), as iOS and Android do (#2320): an Agent's as the
 *  task rows open theirs (How Agents open: the side panel, or its page with the way back to this conversation), a
 *  Persona conversation as its page. */
function openChat(mid: string, sid: string) {
  const s = getState();
  const to = conversationRoute(mid, sid, s.sessions, s.assistant);
  if (to.name === "session") openAgent(mid, sid);
  else navigate(to);
}

/** Open on a waiting or later row: the chat it came from, in the app; from a hub that does not name it, the row's link
 *  in a new tab, as before. */
function RowOpen({ row }: { row: BriefRow }) {
  const title = t("assistant-brief.open_row", { title: row.title });
  const { machine_id: mid, session_id: sid } = row;
  if (mid && sid) return <Button title={title} onClick={() => openChat(mid, sid)}>{t("assistant-brief.open")}</Button>;
  const link = webLink(row.link);
  return link ? <Button href={link} title={title}>{t("assistant-brief.open")}</Button> : null;
}

/** What a row's meta line is made of: numbers and text only. A row typed as BriefRow cannot carry an object here: a
 *  to-do's `ask.from` is one, and spreading the ask into a row is a type error (#11794); rows off the wire go through
 *  lib/feed `briefRow`, which drops a field that is not text. */
export function meta(row: Pick<BriefRow, "waited_s" | "nudged" | "from">): string {
  const parts: string[] = [t("assistant-brief.waited", { wait: shortDuration(row.waited_s * 1000) })];
  if (row.nudged) parts.push(t("assistant-brief.nudged"));
  if (row.from) parts.push(row.from);
  return parts.join(" · ");
}

function WaitingRow({ row }: { row: BriefRow }) {
  return (
    <div className="@container" data-brief-row="waiting">
      {/* Narrow: the words take the whole width and the link drops under them, as in the Accept row (#5569) */}
      <div className="flex items-center gap-3 py-1.5 @max-md:flex-wrap @max-md:gap-y-2">
        <div className="min-w-0 flex-1 @max-md:w-full @max-md:flex-none">
          <div className="text-[13.5px] font-medium [overflow-wrap:anywhere]">{row.title}</div>
          <div className="text-label text-ink-2">{meta(row)}</div>
        </div>
        <RowOpen row={row} />
      </div>
    </div>
  );
}

export function TaskReviewRow({ row, stacked = false, hideTitle = false }: { row: BriefRow; stacked?: boolean; hideTitle?: boolean }) {
  return (
    <div className="@container" data-brief-row="accept">
      <div className={cx("flex items-center", stacked ? "flex-wrap gap-x-2 gap-y-3 py-0.5" : "gap-3 py-1.5 @max-md:flex-wrap @max-md:gap-y-2")}>
        <div className={cx("min-w-0", stacked ? "flex w-full flex-col gap-1.5" : "flex-1 @max-md:w-full @max-md:flex-none")}>
          {!hideTitle && <div className="text-meta font-semibold [overflow-wrap:anywhere]">{row.title}</div>}
          {row.verdict && <div className="text-meta [overflow-wrap:anywhere]" data-brief-verdict={row.outcome ?? "deployed"}>{row.verdict}</div>}
          {row.detail && <div className="text-label text-ink-2 [overflow-wrap:anywhere]">{row.detail}</div>}
          {row.recommend && <div className="text-label text-ink-2 [overflow-wrap:anywhere]" data-brief-recommend>{t("assistant-brief.recommend", { option: row.recommend })}</div>}
          <div className="text-label text-ink-2" data-brief-meta>{meta(row)}</div>
        </div>
        <Button title={t("assistant-brief.open_row", { title: row.title })} onClick={() => openTask(row.id)}>
          {t("assistant-brief.open")}
        </Button>
      </div>
    </div>
  );
}

/** What the Handled button of a question that can wait says: idle, the hub took it, or it was not in the queue any more. */
type Marking = "idle" | "busy" | "marked" | "handled";

function LaterRow({ row, conversation }: { row: BriefRow; conversation: string }) {
  const [state, setState] = useState<Marking>("idle");
  const mark = () => {
    if (state !== "idle") return;
    setState("busy");
    handledLater(row.id, conversation).then(
      (res) => setState(res),
      (e) => {
        setState("idle");
        toast(t("assistant-brief.later_failed", { error: errorText(e) }), "error");
      },
    );
  };
  return (
    <div className="flex items-center gap-3 py-1.5" data-brief-row="later">
      <div className="min-w-0 flex-1">
        <div className="text-[13.5px] font-medium [overflow-wrap:anywhere]">{row.title}</div>
        <div className="text-label text-ink-2">{meta(row)}</div>
      </div>
      <RowOpen row={row} />
      {state === "marked" || state === "handled" ? (
        <span className="shrink-0 text-[12.5px] text-ink-2" data-brief-marked={state}>
          {t(state === "marked" ? "assistant-brief.later_marked" : "assistant-brief.handled")}
        </span>
      ) : (
        <Button busy={state === "busy"} title={t("assistant-brief.later_done_row", { title: row.title })} onClick={mark}>
          {t("assistant-brief.later_done")}
        </Button>
      )}
    </div>
  );
}

/** Ship or leave, asked once. Ship only asks for it in the card's conversation, where Persona keeps every gate it has;
 *  both answers mark the task seen. Answered is read from the task, so every device and a reload agree. */
function UnshippedRow({ row, conversation }: { row: BriefUnshipped; conversation: string }) {
  const todo = useStore((s) => s.todos.find((x) => x.id === row.id));
  const [busy, setBusy] = useState<"ship" | "leave">();
  const asked = useRef(false); // the message went: a retry after a failed save only saves
  const stage = t(`todos.delivery_${row.state}`);
  const link = webLink(row.pr_url);
  const answered = Boolean(todo?.seen_at && todo.done_at && Date.parse(todo.seen_at) >= Date.parse(todo.done_at));

  const ask = async () => {
    const assistant = getState().assistant;
    const mid = assistant?.conversations.find((c) => c.session_id === conversation)?.machine_id ?? mainConversationMachine(assistant);
    if (!mid) return false;
    const key = outboxKey(mid, conversation);
    const text = t(link ? "assistant-brief.unshipped_message_pr" : "assistant-brief.unshipped_message", { title: row.title, id: row.id, stage, pr: link ?? "" });
    return sendToSession(mid, conversation, { text }, { launcher: pickedLauncher(key), model: pickedModel(key) });
  };
  const answer = async (choice: "ship" | "leave") => {
    if (!todo || busy) return;
    setBusy(choice);
    try {
      if (choice === "ship" && !asked.current) {
        asked.current = await ask();
        if (!asked.current) return toast(t("assistant-brief.unshipped_send_failed"), "error");
      }
      putTodo((await seeTodo(todo)).todo);
    } catch (e) {
      toast(t("assistant-brief.unshipped_save_failed", { error: errorText(e) }), "error");
    } finally {
      setBusy(undefined);
    }
  };

  return (
    <div className="flex flex-wrap items-center gap-x-3 gap-y-2 py-1.5" data-brief-row="unshipped">
      <div className="min-w-0 flex-1 basis-48">
        <div className="text-[13.5px] font-medium [overflow-wrap:anywhere]">{row.title}</div>
        <div className="text-label text-ink-2">
          {stage}
          {link && <> · <a href={link} target="_blank" rel="noreferrer" className="text-accent hover:underline">{t("assistant-brief.unshipped_link")}</a></>}
        </div>
      </div>
      {answered ? (
        <span className="shrink-0 text-[12.5px] text-ink-2" data-brief-settled>{t("assistant-brief.unshipped_settled")}</span>
      ) : todo?.done_at && heldDelivery(todo) ? (
        <div className="flex shrink-0 gap-2">
          <Button busy={busy === "ship"} disabled={!!busy} onClick={() => void answer("ship")}>{t("assistant-brief.unshipped_ship")}</Button>
          <Button tone="quiet" busy={busy === "leave"} disabled={!!busy} onClick={() => void answer("leave")}>{t("assistant-brief.unshipped_leave")}</Button>
        </div>
      ) : null}
    </div>
  );
}

function clock(iso: string): string {
  return formatDate(iso, { hour: "2-digit", minute: "2-digit" });
}

export function BriefCard({ item }: { item: FeedItem }) {
  const body: BriefBody | undefined = briefBody(item);
  if (!body) return null;
  const past = body.failed.length + body.done.length;
  return (
    <div className="flex flex-col rounded-card bg-surface p-4 shadow-card" data-testid="brief-card">
      <div className="mb-2 flex items-center gap-1.5 text-label font-medium text-ink-2">
        <Icon name="sun" size={13} />
        {body.title || t("assistant-brief.title")}
      </div>

      {body.waiting_unknown ? (
        <Section icon="ask" tint="bg-field text-attention" title={t("assistant-brief.waiting_head", { n: "?" })}>
          <div className="py-1 text-meta text-ink-2">{t("assistant-brief.waiting_unknown")}</div>
        </Section>
      ) : (
        <Section icon="ask" tint="bg-field text-attention" title={t("assistant-brief.waiting_head", { n: body.waiting.length })}>
          {body.waiting.length === 0 && <div className="py-1 text-meta text-ink-2">{t("assistant-brief.none")}</div>}
          {body.waiting.map((r) => (
            <WaitingRow key={r.id} row={r} />
          ))}
        </Section>
      )}

      <Section icon="clock" tint="bg-accent-tint text-accent" title={t("assistant-brief.past_head", { hours: body.hours, done: body.done_total, failed: body.failed_total })}>
        {past === 0 && <div className="py-1 text-meta text-ink-2">{t("assistant-brief.none")}</div>}
        {body.failed.map((x) => (
          <div key={`${x.kind}-${x.id}-${x.at}`} className="flex items-start gap-2 py-1 text-meta" data-brief-row="failed">
            <Icon name="stop" size={11} className="mt-1.5 shrink-0 text-attention" />
            <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
              <span className="font-medium">{x.title}</span> · {t(failedKey(x), { time: clock(x.at) })}
              {x.why && <span className="text-ink-2"> — {x.why}</span>}
            </div>
          </div>
        ))}
        {body.done.map((x) => (
          <div key={x.id} className="flex items-start gap-2 py-1 text-meta" data-brief-row="done">
            <Icon name="check" size={12} className="mt-1 shrink-0 text-green" />
            <div className="min-w-0 flex-1 [overflow-wrap:anywhere]">
              <span className="font-medium">{x.title}</span> · {clock(x.at)}
            </div>
          </div>
        ))}
        <More n={body.done_total + body.failed_total - past} />
      </Section>

      <Section icon="check" tint="bg-green-tint text-green" title={t("assistant-brief.accept_head", { n: body.accept.length })}>
        {body.accept.length === 0 && <div className="py-1 text-meta text-ink-2">{t("assistant-brief.none")}</div>}
        {body.accept.map((r) => (
          <TaskReviewRow key={r.id + (r.asked_at ?? "")} row={r} />
        ))}
      </Section>
      {body.unshipped.length > 0 && (
        <Section icon="send" tint="bg-field text-ink-2" title={t("assistant-brief.unshipped_head", { n: body.unshipped_total })}>
          {body.unshipped.map((r) => (
            <UnshippedRow key={r.id} row={r} conversation={item.conversation} />
          ))}
          <More n={body.unshipped_total - body.unshipped.length} />
        </Section>
      )}
      {body.later.length > 0 && (
        <Section icon="chat" tint="bg-field text-ink-2" title={t("assistant-brief.later_head", { n: body.later_total })}>
          {body.later.map((r) => (
            <LaterRow key={r.id} row={r} conversation={item.conversation} />
          ))}
          <More n={body.later_total - body.later.length} text="assistant-brief.later_more" />
        </Section>
      )}
      {body.progress_total > 0 && (
        <Section icon="gear" tint="bg-inset text-ink-2" title={t("assistant-brief.progress_head", { n: body.progress_total })}>
          {body.progress.map((p) => (
            <div key={p.id} className="flex flex-col gap-1 py-1.5" data-brief-row="progress">
              <div className="flex items-center gap-3">
                <div className="min-w-0 flex-1 text-[13.5px] font-medium [overflow-wrap:anywhere]">{p.title}</div>
                <Button onClick={() => openTask(p.id)}>{t("assistant-brief.open")}</Button>
              </div>
              <TodoStageBar stage={p.stage} stageKind={p.stage_kind} />
            </div>
          ))}
          <More n={body.progress_total - body.progress.length} />
        </Section>
      )}
    </div>
  );
}

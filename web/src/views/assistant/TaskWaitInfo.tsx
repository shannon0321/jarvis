import { formatDate, t } from "../../i18n";
import { isoTime } from "../../lib/format";
import { recheckWords, sameWords, selfLink, taskWait, type TaskWait } from "../../lib/task-wait-info";
import { waitSource } from "../../lib/task-wait";
import { href, onLinkClick } from "../../lib/router";
import type { Todo } from "../../lib/todos";
import { cx, useNow } from "../../ui/atoms";

function elapsed(since: number | undefined, now: number, request: boolean): string {
  if (since === undefined) return t("task-wait.age_unknown");
  const minutes = Math.max(0, Math.floor((now - since) / 60_000));
  const age = minutes < 1 ? t("task-wait.just_now") : minutes < 60 ? t("task-wait.minutes", { count: minutes }) :
    minutes < 1440 ? t("task-wait.hours", { count: Math.floor(minutes / 60) }) : t("task-wait.days", { count: Math.floor(minutes / 1440) });
  return t(request ? "task-wait.waiting_age" : "task-wait.parked_age", { age });
}

/** A source in words: a PR, an issue, a comment, a Lark thread by its name; any other link only as a link, never its
 *  address spelled out. */
function sourceLabel(source: string, todo: Todo): string {
  const url = new URL(source);
  const github = url.hostname === "github.com" && url.pathname.match(/^\/[^/]+\/[^/]+\/(pull|issues)\/([1-9]\d*)(?:\/files)?\/?$/);
  if (github) {
    const comment = /^#(?:issuecomment-|discussion_r|pullrequestreview-|r)\d+$/.test(url.hash);
    return t(`task-wait.source_${comment ? "comment" : github[1] === "pull" ? "pr" : "issue"}`, { number: github[2] });
  }
  if (url.hostname === "applink.feishu.cn" || url.hostname === "applink.larksuite.com") {
    const thread = todo.thread;
    if (url.pathname === "/client/thread/open" && thread?.channel === "feishu" && thread.title.trim() &&
      url.searchParams.get("open_chat_id") === thread.chat_id && url.searchParams.get("open_thread_id") === thread.thread_id) return thread.title.trim();
    const contact = todo.supervision?.parked?.evidence?.contact;
    if (waitSource(contact?.url) === source && contact?.channel.trim()) return contact.channel.trim();
    return t("task-wait.source_lark");
  }
  return t("task-wait.source_link");
}

/** What it waits on, in one phrase: "External change: the vendor's reply". */
function waitTarget(info: TaskWait): string {
  if (info.handoff) return `${t("task-wait.kind_todo_handoff")}${t("task-wait.target", { target: info.handoff.title })}`;
  const target = info.target || info.reason;
  return target ? `${t(`task-wait.kind_${info.kind}`)}${t("task-wait.target", { target })}` : t(`task-wait.kind_${info.kind}`);
}

/** One projection for the Assistant's task lists: what it waits on, since when, who was asked,
 *  what brings it back, its sources and when it is looked at again, each said once. It reads recorded evidence; it does
 *  not watch events or send messages. */
export function TaskWaitInfo({ todo }: { todo: Todo }) {
  const now = useNow(60_000);
  const info = taskWait(todo, now);
  if (!info) return null;
  const contact = info.contact;
  const contactTime = contact && formatDate(contact.sent_at, { dateStyle: "medium", timeStyle: "short" });
  const age = elapsed(info.since, now, info.sinceRequest);
  const recheck = info.until !== undefined && info.until > now ? recheckWords(info.until, now) : undefined;
  if (info.handoff) {
    const handoff = info.handoff;
    const target = { name: "todos", id: handoff.todo_id } as const;
    return <div data-task-wait-info={todo.id} data-wait-kind={info.kind} data-wait-overdue={info.overdue ? "true" : "false"}
      className="min-w-0 space-y-1 break-words text-xs text-ink-2">
      <div className="flex flex-wrap items-baseline gap-x-2 gap-y-1">
        <span>{t("task-wait.kind_todo_handoff")}</span>
        <a data-wait-target href={href(target)} className="inline-flex items-center text-accent-ink hover:underline pointer-coarse:min-h-11 pointer-coarse:min-w-11"
          onClick={(event) => { event.stopPropagation(); onLinkClick(event, target); }}>{handoff.title}</a>
        <span data-wait-age className="tabular-nums">{age}</span>
        {info.overdue && <span data-wait-due className="font-medium text-red">{t("task-wait.follow_up_due")}</span>}
      </div>
      <p data-wait-wake>{handoff.check}</p>
      {info.until && <p>{t("task-wait.handoff_deadline", { time: formatDate(info.until, { dateStyle: "medium", timeStyle: "short" }) })}</p>}
    </div>;
  }
  const said = info.target || info.reason;
  // what brings it back and why it waits, each only when it says something the line above does not
  const wake = info.wake && !sameWords(info.wake, said) ? info.wake : undefined;
  const reason = info.reason && !sameWords(info.reason, said) && !sameWords(info.reason, wake) ? info.reason : undefined;
  const contactURL = waitSource(contact?.url);
  const sourceLinks = info.sources.filter((url) => !selfLink(url, todo.id) && url !== contactURL);
  return <div data-task-wait-info={todo.id} data-wait-kind={info.kind} data-wait-overdue={info.overdue ? "true" : "false"}
    className="min-w-0 space-y-1 text-xs text-ink-2" onClick={(event) => {
      const target = event.target;
      // Plain waiting text still opens its task row; links, actions and the portalled editor do not.
      if (!(target instanceof Element) || !event.currentTarget.contains(target) || target.closest("a, button, summary, input, textarea")) event.stopPropagation();
    }}>
    <div className={cx("flex flex-wrap items-baseline gap-x-2 gap-y-1", info.overdue && "text-red")}>
      <span data-wait-target className="min-w-0 break-words">{waitTarget(info)}</span>
      <span data-wait-age className="min-w-0 break-words tabular-nums" title={info.since ? isoTime(info.since) : undefined}>{age}</span>
      {info.overdue && <span data-wait-due className="font-medium">{t("task-wait.follow_up_due")}</span>}
    </div>
    {contact && <a data-wait-contact href={contact.url} target="_blank" rel="noreferrer noopener" className="block break-words text-accent-ink hover:underline pointer-coarse:min-h-11">
      {t("task-wait.last_contact", { sender: contact.sender, time: contactTime ?? contact.sent_at, channel: contact.channel })}
    </a>}
    {contact && <p className="whitespace-pre-wrap break-words" data-wait-request>{t("task-wait.request", { request: contact.request })}</p>}
    {wake && <p data-wait-wake className="break-words">{t("task-wait.wake", { wake })}</p>}
    {reason && <p data-wait-reason className="break-words">{reason}</p>}
    {sourceLinks.map((url) => <a key={url} data-wait-source href={url} target="_blank" rel="noreferrer noopener" title={url} className="block break-all text-accent-ink hover:underline pointer-coarse:min-h-11">{sourceLabel(url, todo)}</a>)}
    {recheck && !info.overdue && <p data-wait-recheck className="text-ink-3">{recheck}</p>}
  </div>;
}

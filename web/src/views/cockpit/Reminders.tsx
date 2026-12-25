import { useRef, useState } from "react";
import { formatDate, t } from "../../i18n";
import { errorText } from "../../lib/api";
import { openTask } from "../../lib/handoff";
import { putTodo } from "../../lib/store";
import { personalTodoActions, setPersonalReminder, setPersonalTodoDone } from "../../lib/todo-actions";
import type { Todo } from "../../lib/todos";
import { Button, cx, Menu, useMenu } from "../../ui/atoms";
import { Mark, Row } from "./Row";

/** A reminder on the rail: when it is due, and in its place what can be done about it while it is pointed at. `due`: it asks from
 *  the tray now. */
export function ReminderRow({ todo, due }: { todo: Todo; due?: boolean }) {
  return (
    <li data-flip={todo.id} className="group/reminder relative">
      <Row mark={<Mark state={due ? "needs" : "reminder"} />} title={todo.title} task={todo.id} ids={[todo.id]} onOpen={() => openTask(todo.id)}
        end={todo.remind_at && <time dateTime={todo.remind_at} className="group-focus-within/reminder:invisible group-hover/reminder:invisible group-has-data-keep/reminder:invisible">{reminderWhen(todo.remind_at)}</time>} />
      <div className="absolute inset-y-0 right-1.5 hidden items-center group-focus-within/reminder:flex group-hover/reminder:flex has-data-keep:flex [@media(hover:none)]:!hidden">
        <ReminderActions todo={todo} compact />
      </div>
    </li>
  );
}

/** When it is due, as short as it can be said: tomorrow and its time, else the day and its time. */
function reminderWhen(at: string, now = Date.now()): string {
  const date = new Date(at);
  const time = formatDate(date, { hour: "2-digit", minute: "2-digit" });
  const days = Math.round((new Date(at).setHours(0, 0, 0, 0) - new Date(now).setHours(0, 0, 0, 0)) / 86_400_000);
  if (days === 0) return time;
  if (days === 1) return t("cockpit.tomorrow_at", { time });
  return formatDate(date, days > 1 && days < 7 ? { weekday: "short", hour: "2-digit", minute: "2-digit" } : { month: "short", day: "numeric" });
}

export function reminderAfterDays(days: number, now = new Date()): string {
  const date = new Date(now);
  date.setDate(date.getDate() + days);
  date.setHours(9, 0, 0, 0);
  return date.toISOString();
}

const UNDER = "absolute top-full right-0 z-10 w-64 rounded-control bg-surface p-2 shadow-float";

/** `compact`: on a row, where what is typed or went wrong stands on a card of its own under it. `data-keep`: something
 *  of it is open, so it stays when the pointer goes. */
export function ReminderActions({ todo, canComplete = true, compact }: { todo: Todo; canComplete?: boolean; compact?: boolean }) {
  const [busy, setBusy] = useState(false);
  const lock = useRef(false);
  const [error, setError] = useState("");
  const [custom, setCustom] = useState(false);
  const [date, setDate] = useState("");
  const menu = useMenu();
  if (!personalTodoActions(todo).includes("complete")) return null;

  const apply = async (write: () => Promise<Todo>) => {
    if (lock.current) return;
    lock.current = true;
    setBusy(true);
    setError("");
    try {
      putTodo(await write());
      setCustom(false);
    } catch (err) {
      setError(errorText(err));
    } finally {
      lock.current = false;
      setBusy(false);
    }
  };
  const defer = (at: string | null) => void apply(() => setPersonalReminder(todo, at));
  const at = Date.parse(date);
  return <>
    <div data-keep={Boolean(menu.anchor || custom || busy || error) || undefined} className={cx("flex items-center gap-1", !compact && "flex-wrap")}>
      {canComplete && <Button tone="quiet" size="sm" disabled={busy} onClick={() => void apply(() => setPersonalTodoDone(todo, true))}>{t("assistant-tasks.personal_complete")}</Button>}
      <button type="button" disabled={busy} onClick={menu.open} aria-haspopup="menu" aria-expanded={Boolean(menu.anchor)}
        className="touch-hit min-h-7 rounded-control px-2 text-meta font-medium text-ink-2 focus-ring-inset enabled:hover:bg-hover disabled:opacity-45">
        {t("cockpit.reminder_defer")}
      </button>
    </div>
    {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} items={[
      { key: "tomorrow", label: t("cockpit.reminder_tomorrow"), onSelect: () => defer(reminderAfterDays(1)) },
      { key: "week", label: t("cockpit.reminder_next_week"), onSelect: () => defer(reminderAfterDays(7)) },
      { key: "custom", label: t("cockpit.reminder_custom"), onSelect: () => setCustom(true) },
      ...(todo.remind_at ? [{ key: "clear", label: t("cockpit.reminder_clear"), onSelect: () => defer(null) }] : []),
    ]} />}
    {custom && <form className={cx("flex flex-wrap items-center gap-1", compact && UNDER)} onSubmit={(event) => {
      event.preventDefault();
      if (at > Date.now()) defer(new Date(at).toISOString());
    }}>
      <input className="min-w-0 max-w-full rounded-control border border-line bg-surface px-1 py-1 text-label text-ink"
        type="datetime-local" aria-label={t("cockpit.reminder_custom")} value={date} onChange={(event) => setDate(event.target.value)} required />
      <Button type="submit" size="sm" disabled={busy || !(at > Date.now())}>{t("common.save")}</Button>
      <Button tone="quiet" size="sm" onClick={() => setCustom(false)}>{t("common.cancel")}</Button>
    </form>}
    {error && <p role="alert" className={cx("text-label text-red", compact && !custom && UNDER)}>{error}</p>}
  </>;
}

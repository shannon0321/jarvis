// What stopped work waits for, in one line, the same wherever a task or an Agent is named. Why something waits is the manager's to say
// (`wait` on a session's row, and on a to-do's view): nothing here works it out.
import { t } from "../i18n";
import { shortDuration, stateOf } from "./format";
import { timeMs } from "./times";
import type { TodoWait } from "./todo-view-wire";
import type { Session } from "./types";
import { usageLimitAgent, usageLimitClock } from "./usage-limit";

/** How long past its time a wait still names it: after as long the manager drops a timer that woke nobody. */
const LATE_MS = 5 * 60_000;
const MINUTE_MS = 60_000;

export const dots = (...words: (string | false | undefined)[]) => words.filter(Boolean).join(" · ");
/** For how long, by the minute; "" for less than one, so that nothing moves by the second. */
export const lasted = (since: string | undefined, now: number) => { const at = timeMs(since); return at > 0 && now - at >= MINUTE_MS ? shortDuration(now - at) : ""; };
/** What a name is told apart by: the number it was given among others, else all of it. */
export const shortName = (name: string) => /[①-⑳]|#\d+/.exec(name)?.[0] ?? name;
/** What others wrote may say itself that it is a wait. */
const SAYS_WAIT = /^(?:等待|等|wait(?:ing|s)?\s+(?:for|on)\s)\s*/i;
/** A self-standing status label needs no leading "Waits for" / "等" ("已过审待发版", "Queued for release"). */
const IS_STATUS = /^(?:已|待|正在|排队)|中$|^(?:approved|queued|ready|pending|scheduled|holding|in\s+line)\b/i;
const bare = (what: string | undefined) => (what ?? "").trim().replace(SAYS_WAIT, "").replace(/[。.]$/, "");
/** Whose look it is. */
const looker = (who: string | undefined) => t(who === "main" ? "sidebar.main_chat" : "cockpit.role_supervisor");

/** When it is looked at again, or goes on: "14:42 再看", "16:10 恢复"; "" where nobody knows, and once that is long past. */
export function waitEnd(wait: TodoWait | undefined, now: number): string {
  const at = timeMs(wait?.until);
  return !wait || !at || now - at > LATE_MS ? "" : t(wait.kind === "model" ? "lib-usage-limit.back_at" : "lib-state-labels.wait_at", { time: usageLimitClock(wait.until!, now) });
}

function subject({ kind, who, what, more }: TodoWait): string {
  switch (kind) {
    case "model": return what || t("lib-usage-limit.short");
    case "timer": return t("lib-state-labels.wait_timer");
    case "command": return !what ? t("lib-state-labels.wait_a_command") : SAYS_WAIT.test(what) ? what.trim().replace(/[。.]$/, "") : t("lib-state-labels.wait_command", { what });
    case "agent": return who ? t("lib-state-labels.wait_agent", { who }) : t("lib-state-labels.wait_answer");
    case "task": return !what ? t("lib-state-labels.wait_turn") : more ? t("lib-state-labels.wait_tasks", { what: shortName(what), count: more + 1 }) : t("lib-state-labels.wait_task", { what: shortName(what) });
  }
  // somebody or something outside, and any kind a newer manager names
  const thing = bare(what);
  // what names itself who holds it says them once
  const by = who && !thing.startsWith(who) ? who : "", gap = /[A-Za-z0-9]$/.test(by) && /^[A-Za-z0-9]/.test(thing) ? " " : "";
  if (kind === "outside" && !by && thing && IS_STATUS.test(thing)) return thing;
  return by && thing ? t("lib-state-labels.wait_by", { who: by, what: gap + thing }) : by || thing ? t("lib-state-labels.wait_for", { what: thing || by }) : t("lib-state-labels.wait_outside");
}

/** The line under a task or an Agent that waits: what for, and when it is looked at again, else for how long already. "定时器 · 14:42 再看",
 *  "等审批人审批 · 14:55 再看", "额度用完 · 16:10 恢复", "等后台命令 gh run watch · 3 分钟", "督办 14:55 再看". `overdue`: said in place of when. */
export function waitLine(wait: TodoWait | undefined, now: number, overdue?: string): string {
  if (!wait) return "";
  const end = overdue || waitEnd(wait, now);
  if (wait.kind === "check") return end ? `${looker(wait.who)} ${end}` : t("lib-state-labels.wait_look", { who: looker(wait.who) });
  return dots(subject(wait), end || lasted(wait.since, now));
}

/** Whoever supervises it has a look this moment. That changes nothing about the task but this line. */
export const lookingLine = (main: boolean) => t("lib-state-labels.wait_looking", { who: looker(main ? "main" : undefined) });

/** Objects made from the fields of before, one per row, so that whoever picks a wait out of the store picks the same one. */
const made = new WeakMap<Session, TodoWait>();

/** What an Agent waits for, as its row says it. A manager of before says it in fields of its own: commands that only wait (its row
 *  is "working" then), or a usage limit. */
export function waitOf(s: Session): TodoWait | undefined {
  if (s.wait) return s.wait;
  const commands = Boolean(s.background_waiting) && stateOf(s) === "working";
  if (!commands && !usageLimitAgent(s)) return undefined;
  let wait = made.get(s);
  if (!wait) {
    const list = (s.background ?? []).filter((b) => b.kind === "shell" || b.kind === "monitor"), first = list[0];
    made.set(s, wait = commands
      ? { kind: "command", what: (first?.description || first?.command || "").split("\n")[0]!.trim(), more: Math.max(0, list.length - 1), since: s.state_since }
      : { kind: "model", until: s.turn_error_resets_at });
  }
  return wait;
}

/** Its turn is over and work of its own goes on: the manager's word (a command that only waits is none). */
export const moves = (s: Session | undefined) => Boolean(s?.background_working && !s.background_waiting);

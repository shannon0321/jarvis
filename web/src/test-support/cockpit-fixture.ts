// The cockpit's shared data (spec/fixtures/cockpit/rail.json, AGENTS/fixtures/cockpit.md), its times read against `now`.
import fixture from "../../../spec/fixtures/cockpit/rail.json";
import type { InteractiveTerminalWait } from "../lib/interactive-terminals";
import type { Todo } from "../lib/todos";
import type { ExternalDecision, Interaction, Item, Machine, Session } from "../lib/types";

const TIME = /^(now|today)(?:([+-]\d+)([smhd]))?(?:@(\d\d):(\d\d))?$/;
const UNIT = { s: 1_000, m: 60_000, h: 3_600_000, d: 86_400_000 };

/** "now-20s", "now+1d@09:00" (that day at nine), "today-35m" (35 minutes ago, but never before today began). */
export function cockpitTime(text: string, now: number): string {
  const [, from, amount, unit, hour, minute] = TIME.exec(text)!;
  const at = new Date(now + (amount ? Number(amount) * UNIT[unit as keyof typeof UNIT] : 0));
  if (hour) at.setHours(Number(hour), Number(minute), 0, 0);
  const day = new Date(now).setHours(0, 0, 0, 0);
  return (from === "today" && +at < day ? new Date(day) : at).toISOString();
}

export interface CockpitFixture {
  machines: Machine[];
  main: Session;
  /** The tasks the seven questions are about, which the tray over the message box asks. */
  asked: string[];
  /** The ids of each zone of the rail, in no order. */
  rail: Record<"active" | "waiting" | "done" | "reminders", string[]>;
  /** An Agent (`<machine>/<session>`) for each way the rail stands beside one. */
  agents: Record<"one_task" | "subtask" | "supervisor" | "several_tasks" | "no_task" | "finished", string>;
  todos: Todo[];
  decisions: ExternalDecision[];
  interactions: Interaction[];
  terminals: InteractiveTerminalWait[];
  sessions: Session[];
  items: Record<string, Item[]>;
}

export const cockpitFixture = (now = Date.now()): CockpitFixture =>
  JSON.parse(JSON.stringify(fixture), (_, value) => typeof value === "string" && TIME.test(value) ? cockpitTime(value, now) : value);

// The mark of a verdict, the same over a task's Agents and in its log. A state is the one its glyph draws everywhere
// (ui/icons/StateGlyph.tsx); what a supervisor did has the drawing of the act. Its colour is the mark's alone.
import { StateGlyph, type GlyphState } from "../../ui/icons/StateGlyph";
import { Icon, type IconName } from "../../ui/icons";

const STATES: Readonly<Record<string, { state: GlyphState; className: string }>> = {
  verified: { state: "done", className: "text-green" },
  rework: { state: "refused", className: "text-red" },
  closed: { state: "refused", className: "text-red" },
  asks_owner: { state: "needs", className: "" },
  handed_in: { state: "claimed", className: "text-ink-2" },
  none: { state: "next", className: "" },
};
const ACTS: Readonly<Record<string, { name: IconName; className: string }>> = {
  waiting: { name: "alarm", className: "text-status-waiting" },
  steer: { name: "send", className: "text-status-working" },
  escalated: { name: "ask", className: "text-ink-2" },
  heartbeat: { name: "eye", className: "text-ink-3" },
};

/** `kind`: a verdict's (lib/todo-view-wire.ts), `asks_owner` for a question that is the owner's, and for a line without a verdict
 *  `handed_in` or `none`. */
export function VerdictMark({ kind }: { kind: string }) {
  const act = ACTS[kind], drawn = STATES[kind] ?? STATES.none;
  return (
    <span aria-hidden data-verdict={kind} className="flex h-5 w-4 shrink-0 items-center justify-center">
      {act ? <Icon name={act.name} size={14} className={act.className} /> : <StateGlyph state={drawn.state} size={15} className={drawn.className} />}
    </span>
  );
}

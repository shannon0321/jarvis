// What a conversation's Agent may do without asking: the last value of the row under its box (ComposerBar.tsx), and the menu of modes
// it opens. `/permissions` in the message box opens the same one.
import { memo, useCallback, useEffect, useMemo, useRef } from "react";
import { t } from "../../i18n";
import { stateOf } from "../../lib/format";
import { bypassNote, leavePlanTo, modeConfirmation, modeMenuItems, pickerIcon } from "../../lib/header-mode";
import { modeFixed, onPermissionPicker } from "../../lib/permissions-command";
import { BYPASS_MODE, BYPASS_WARNING, hasModes, LAUNCHER_DEFAULT, listedModesOf, modeOption, modeTitle, shownModeOf } from "../../lib/session-actions";
import type { Session } from "../../lib/types";
import { Menu, useMenu, type MenuItem } from "../../ui/atoms";
import { LISTED_DEFAULT_ICON, ModeValue } from "./mode-chip";
import { applyModes, useModeSet } from "./SessionDialogs";

const PLAN = "plan";

/** The modes, each with its symbol and what it does on hover. A disabled one keeps its reason under its name (a disabled row
 *  shows no tooltip); Full access keeps its words there where it does not take effect at once (`bypassNote`: a restart, the next
 *  message). */
function modes(s: Session, pick: (mode: string) => void, main?: boolean): MenuItem[] {
  const later = bypassNote(s, main);
  const listed = !main && listedModesOf(s);
  return modeMenuItems(s, pick, { assistant: main }).map((r) => ({
    ...r,
    // a session's own approval (#8261) is no "Ask": the plain shield
    icon: listed && r.key === "default" ? LISTED_DEFAULT_ICON : pickerIcon(r.key),
    ...(r.disabled || (r.key === BYPASS_MODE && later) ? {} : { detail: undefined, tip: r.detail }),
    danger: r.danger || (r.key === BYPASS_MODE && (r.checked || s.bypass_pending)),
  }));
}

/** The mode of a Persona conversation whatever its state (the hub applies it, #2416: `main`), and of an Agent with modes while it
 *  runs, is not archived and its computer is not out of reach (`away`). A mode not known yet (Claude Code's before its first prompt,
 *  which can still be changed) is named by no value, never by one the Agent may not have (#5756). Where the mode is decided elsewhere
 *  it is only there to be read, as far as it is known. */
export const PermissionPill = memo(function PermissionPill({ session, main, away }: { session: Session; main?: boolean; away?: boolean }) {
  const menu = useMenu();
  const { set } = useModeSet(session);
  const button = useRef<HTMLButtonElement>(null);
  // a session that lists its own modes (#8261) always runs in one of them: no mode reported is its own approval
  const listed = !main && Boolean(listedModesOf(session));
  const fixed = modeFixed(session);
  const switches = !fixed && (main || !away && !session.archived && (hasModes(session) || listed) && stateOf(session) !== "offline");
  const openAt = useRef(menu.openAt);
  openAt.current = menu.openAt;
  const key = `${session.machine_id}/${session.session_id}`;
  useEffect(() => (switches ? onPermissionPicker(key, () => openAt.current(button.current)) : undefined), [switches, key]);
  const mode = !main ? shownModeOf(session) : session.permission_mode ? modeOption(session.permission_mode) : undefined;
  if (fixed || !switches && !mode) return null;
  const words = mode?.title ?? t("chat-sessiondialogs.permission_mode");
  // a restart into Full access waits for the turn to end: the mode named is the one it runs in until then
  const tip = session.bypass_pending ? bypassNote(session, main) : mode?.id === BYPASS_MODE ? BYPASS_WARNING : mode?.detail;
  return (
    <>
      <ModeValue
        data-testid="permission-picker" data-pending={session.bypass_pending ? BYPASS_MODE : undefined}
        mode={mode?.id} icon={mode === LAUNCHER_DEFAULT ? LISTED_DEFAULT_ICON : pickerIcon(mode?.id)} words={words} tip={tip}
        label={mode ? t("chat-sessiondialogs.header_mode", { mode: words }) : words}
        open={Boolean(menu.anchor)} onOpen={switches ? menu.open : undefined} buttonRef={button}
      />
      {menu.anchor && <Menu anchor={menu.anchor} onClose={menu.close} side="top" align="right" width={300} items={modes(session, (m) => void set({ permission_mode: m }), main)} />}
    </>
  );
});

/** The + panel's Plan mode row (#5324): checked while the session plans; unchecking goes back to the mode it had before, as
 *  this page saw it (`leavePlanTo`). Undefined where the session has no modes to switch. */
export interface PlanMode {
  on: boolean;
  toggle: () => void;
}

// the mode each chat had before Plan mode, as this page saw it
const beforePlan = new Map<string, string>();

export function usePlanMode(session: Session | undefined, assistant?: boolean): PlanMode | undefined {
  const latest = useRef(session);
  latest.current = session;
  const key = session ? `${session.machine_id}/${session.session_id}` : "";
  const mode = session?.permission_mode;
  useEffect(() => {
    if (key && mode && mode !== PLAN) beforePlan.set(key, mode);
  }, [key, mode]);
  const toggle = useCallback(() => {
    const s = latest.current;
    if (!s) return;
    const to = s.permission_mode === PLAN ? leavePlanTo(s, beforePlan.get(`${s.machine_id}/${s.session_id}`), assistant) : PLAN;
    // into Plan mode from a Full access the agent can't come back to asks first, as the picker's row does
    if (modeConfirmation(s, to, assistant) === "leave" && !confirm(`${t("chat-sessiondialogs.leave_bypass_confirm", { mode: modeTitle(to) })}\n\n${t("chat-sessiondialogs.leave_bypass_detail")}`)) return;
    void applyModes(() => latest.current ?? s, { permission_mode: to });
  }, [assistant]);
  const on = mode === PLAN;
  return useMemo(() => (key ? { on, toggle } : undefined), [key, on, toggle]);
}

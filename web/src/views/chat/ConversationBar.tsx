// The row under the box of a conversation that exists, Main's and an Agent's (ComposerBar.tsx has its look and why it is there).
import { memo } from "react";
import { t } from "../../i18n";
import { contextLabel, contextProgress } from "../../lib/context-progress";
import { useColumn } from "../../lib/entry";
import { backTo, inspectedSession, leaveColumn, openInspector, togglePanel } from "../../lib/panel";
import { navigate } from "../../lib/router";
import { placeOf, placePaths } from "../../lib/session-place";
import type { Session } from "../../lib/types";
import { isCritical, isWarn } from "../../lib/usage-windows";
import type { IconName } from "../../ui/icons";
import { StateGlyph } from "../../ui/icons/StateGlyph";
import { useRailControls } from "../cockpit/rail-context";
import { BarPlace, BarValue, ComposerBar } from "./ComposerBar";
import { PermissionPill } from "./conversation-permission";
import { AgentModelPill, AssistantModelPill } from "./ModelPill";

export function ContextRing({ session, main }: { session: Session; main: boolean }) {
  const { machine_id: mid, session_id: sid } = session;
  const progress = contextProgress(session, main);
  const { percent, compacting, mismatch } = progress;
  const name = contextLabel(progress);
  const tone = mismatch || isCritical(percent ?? 0) ? "text-red"
    : compacting || isWarn(percent ?? 0) ? "text-[var(--hue-orange)]" : "text-status-working";
  const column = useColumn();
  const { agent, stands, floating } = useRailControls();
  const shown = inspectedSession(column, agent);
  const open = (stands || floating) && shown?.mid === mid && shown.sid === sid;
  const toggle = () => {
    if (!open) openInspector({ mid, sid });
    else if (floating) leaveColumn();
    else backTo({ task: column.task ?? null });
  };
  return (
    <BarValue data-context-value="" label={name} title={name} arrow={false} popup={false} open={open} onOpen={toggle} tone={tone}>
      <StateGlyph state="next" size={18} plain share={percent == null ? undefined : percent / 100} />
    </BarValue>
  );
}

export const ConversationBar = memo(function ConversationBar({ session, main, machineName, computerMark, away }: {
  /** None while it is not read yet: the row keeps its height. */
  session?: Session | null;
  main: boolean;
  machineName: string;
  computerMark?: IconName;
  /** Its computer is out of reach: its values are there to be read. */
  away: boolean;
}) {
  if (!session) return <ComposerBar place={<BarPlace computer={machineName} computerMark={computerMark} />} />;
  const { machine_id: mid, session_id: sid, cwd } = session;
  const place = placeOf(session, machineName);
  // Private .persona working folders keep the workspace label visible without opening a file drawer.
  const files = cwd && place.directory ? () => togglePanel({ kind: "files", mid, sid, cwd }) : undefined;
  return (
    <ComposerBar place={<BarPlace {...place} directory={place.directory || (cwd && t("chat-modelpill.workspace"))} computerMark={computerMark}
      title={[machineName, ...(place.directory ? placePaths(session) : []), files && t("chat-title.files")].filter(Boolean).join("\n")}
      onComputer={() => navigate({ name: "machine", mid })} onOpen={files} />}>
      <ContextRing session={session} main={main} />
      {main ? <AssistantModelPill session={session} /> : <AgentModelPill session={session} away={away} />}
      <PermissionPill session={session} main={main} away={away} />
    </ComposerBar>
  );
});

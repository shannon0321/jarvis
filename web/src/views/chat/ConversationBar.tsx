// The row under the box of a conversation that exists, Main's and an Agent's (ComposerBar.tsx has its look and why it is there).
import { memo, useState } from "react";
import { t } from "../../i18n";
import { contextProgress } from "../../lib/context-progress";
import { togglePanel } from "../../lib/panel";
import { navigate } from "../../lib/router";
import { placeOf, placePaths } from "../../lib/session-place";
import type { Session } from "../../lib/types";
import { cx, Spinner } from "../../ui/atoms";
import { lazyDialog } from "../../ui/LazyOverlay";
import type { IconName } from "../../ui/icons";
import { BarPlace, BarValue, ComposerBar } from "./ComposerBar";
import { PermissionPill } from "./conversation-permission";
import { AgentModelPill, AssistantModelPill } from "./ModelPill";

const ContextUsageDialog = lazyDialog(() => import("./ContextUsageDialog").then((m) => m.ContextUsageDialog));

function ContextValue({ session, main }: { session: Session; main: boolean }) {
  const [open, setOpen] = useState(false);
  const { label, compactLabel, compacting, mismatch, percent } = contextProgress(session, main);
  const name = t("chat-modelpill.context_label", { value: label });
  const short = compactLabel !== label;
  return (
    <>
      <BarValue data-context-value="" label={name} title={name} arrow={false} popup="dialog" open={open}
        tone={mismatch ? "text-red" : percent != null && percent >= 80 ? "text-attention" : undefined} onOpen={() => setOpen(true)}>
        <span data-context-full className={cx("tabular-nums", short ? "@max-[520px]/composer:hidden" : compacting && "@max-[340px]/composer:hidden")}>{label}</span>
        {short && <span data-context-compact aria-hidden className={cx("hidden tabular-nums @max-[520px]/composer:inline", compacting && "@max-[340px]/composer:hidden")}>{compactLabel}</span>}
        {compacting && <span data-context-spinner aria-hidden className="hidden @max-[340px]/composer:inline-flex"><Spinner size={12} /></span>}
      </BarValue>
      <ContextUsageDialog open={open} onClose={() => setOpen(false)} session={session} main={main} />
    </>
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
      <ContextValue key={JSON.stringify([mid, sid])} session={session} main={main} />
      {main ? <AssistantModelPill session={session} /> : <AgentModelPill session={session} away={away} />}
      <PermissionPill session={session} main={main} away={away} />
    </ComposerBar>
  );
});

// The row under the box of a conversation that exists, Main's and an Agent's (ComposerBar.tsx has its look and why it is there).
import { memo } from "react";
import { t } from "../../i18n";
import { togglePanel } from "../../lib/panel";
import { placeOf, placePaths } from "../../lib/session-place";
import type { Session } from "../../lib/types";
import type { IconName } from "../../ui/icons";
import { BarPlace, ComposerBar } from "./ComposerBar";
import { PermissionPill } from "./conversation-permission";
import { AgentModelPill, AssistantModelPill } from "./ModelPill";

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
  const files = !main && cwd ? () => togglePanel({ kind: "files", mid, sid, cwd }) : undefined;
  return (
    <ComposerBar place={<BarPlace {...placeOf(session, machineName)} computerMark={computerMark} title={[machineName, ...placePaths(session), files && t("chat-title.files")].filter(Boolean).join("\n")} onOpen={files} />}>
      {main ? <AssistantModelPill session={session} /> : <AgentModelPill session={session} away={away} />}
      <PermissionPill session={session} main={main} away={away} />
    </ComposerBar>
  );
});

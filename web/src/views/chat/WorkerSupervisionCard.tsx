import { t } from "../../i18n";
import { openTask } from "../../lib/handoff";
import { askOf } from "../../lib/mission";
import { navigate } from "../../lib/router";
import { useStore } from "../../lib/store";
import { handedIn, parseSupervisorRef, workerSupervision } from "../../lib/todo-supervisor";
import type { Session } from "../../lib/types";
import { StatusMark } from "../../ui/StatusMark";
import { AgentLinkCard } from "../../ui/StreamCard";
import { useMissionPart } from "../cockpit/mission-context";
import { revealNeed } from "../cockpit/reveal-need";
import { LiveWorkLine } from "./WorkGroup";

/** Who has the work of the Agent on this page now: its supervisor or Main at work on it, in one live line; the owner, a card that leads
 *  to the question. Who supervises it and when they look next is said by the task beside the conversation, and only there. */
export function WorkerSupervisionCard({ session }: { session: Session }) {
  const supervision = useStore((s) =>
    workerSupervision(session, s.todos, s.interactions, s.assistant?.main));
  const ask = useMissionPart(({ needs, tasks }) => supervision && askOf(supervision.todo.id, needs, tasks));
  if (!supervision) return null;
  const { todo, state } = supervision;
  const supervisor = parseSupervisorRef(todo.supervision?.supervisor);
  const open = state === "main" ? () => navigate({ name: "persona" }) : state === "processing" && supervisor
    ? () => navigate({ name: "session", mid: supervisor.machine_id, sid: supervisor.session_id, view: "chat" })
    : () => ask ? revealNeed(ask) : openTask(todo.id);
  const data = { "data-worker-supervision": state };

  if (state !== "owner") {
    const words = state === "main" ? t("chat-supervisionreport.worker_main_processing")
      : handedIn(todo) ? t("chat-supervisionreport.worker_checking", { round: (todo.supervision?.round ?? 0) + 1 }) : t("chat-supervisionreport.worker_processing");
    return <div aria-live="polite" {...data}><LiveWorkLine words={words} whole onOpen={open} /></div>;
  }

  const label = t("chat-supervisionreport.worker_owner"), action = t("decisions.review");
  return <div aria-live="polite">
    <AgentLinkCard
      data={data}
      title={label}
      wrapTitle
      lead={<StatusMark state="needs_you" size="sm" label={false} />}
      status={<span className="hidden whitespace-nowrap text-label font-medium text-accent-ink sm:inline">{action}</span>}
      tooltip={action}
      ariaLabel={`${label} · ${action}`}
      onClick={open}
    />
  </div>;
}

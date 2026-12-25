// Work that stopped before it was done, or never began: what is known of why, and the two ways on.
import { useRef, useState } from "react";
import { t } from "../../i18n";
import { resumeAgent, useResume } from "../../lib/agent-resume";
import { errorText } from "../../lib/api";
import { isStoppedAgent } from "../../lib/format";
import { outboxEntry, queueToSession, retryOutboxEntry } from "../../lib/outbox";
import { putTodo, refreshTodos } from "../../lib/store";
import { retryTodo } from "../../lib/todo-actions";
import { useTodoLookup } from "../../lib/todo-owner-needs";
import { interruption, mostUrgentAgent, stalledLine, todoStatus, type Todo } from "../../lib/todos";
import { Button } from "../../ui/atoms";
import { CardFrame } from "../../ui/CardFrame";
import { Notice } from "../../ui/ErrorNotice";
import { useHandOver } from "./to-main";

export function Recovery({ todo, interrupted }: { todo: Todo; interrupted: boolean }) {
  const lookup = useTodoLookup();
  const lead = mostUrgentAgent(todo, lookup);
  const agent = lead?.agent ?? todo.agents?.findLast((a) => !a.dismissed_at && a.session_id);
  const resuming = useResume(agent?.machine_id ?? "", agent?.session_id ?? "");
  const [starting, setStarting] = useState(false);
  const [error, setError] = useState("");
  const busy = starting || interrupted && resuming.phase === "resuming";
  const failure = error || (interrupted && resuming.phase === "failed" ? resuming.error : "");
  const session = lead?.session;
  const why = interrupted ? stalledLine(todo, todoStatus(todo))?.reason || interruption(session)?.reason : todo.start_error;
  const told = useRef("");
  const { hand, sending, handed } = useHandOver(todo, t(interrupted ? "cockpit.recover_words_interrupted" : "cockpit.recover_words_not_started"));

  const go = async () => {
    if (busy) return;
    setError("");
    // once it went through it stays busy: the list takes this card away a moment later, and pressed again meanwhile it
    // would start twice. The next time it stops is a new question, with a card of its own.
    setStarting(true);
    try {
      if (!interrupted) return putTodo(await retryTodo(todo));
      const { machine_id: mid, session_id: sid } = agent!;
      // Only a stopped Agent has to be opened, and neither that nor waiting at its prompt makes it work: it is told to go
      // on, as its chat's Retry tells it.
      if (!isStoppedAgent(session) || await resumeAgent(mid, sid)) {
        // pressed again, the word that did not arrive goes again, so an Agent it did reach is not told twice
        const { id, sent } = outboxEntry(mid, sid, told.current) ? retryOutboxEntry(mid, sid, told.current) : queueToSession(mid, sid, { text: t("chat-chatview.continue_text") });
        told.current = id;
        if (await sent) return void refreshTodos();
        setError(outboxEntry(mid, sid, id)?.error ?? t("lib-api.cant_reach_hub"));
      }
    } catch (err) {
      setError(errorText(err));
    }
    setStarting(false);
  };

  return (
    <CardFrame
      kind="ask"
      data={{ "data-recovery": interrupted ? "interrupted" : "failed_start" }}
      title={t(interrupted ? "cockpit.recover_interrupted" : "cockpit.recover_not_started")}
      reason={why?.trim()}
      actionsClassName="justify-start"
      actions={<>
        {(!interrupted || agent) && <Button size="sm" tone="primary" busy={busy} disabled={busy} testId="recovery-go" onClick={() => void go()}>{t(interrupted ? "cockpit.recover_continue" : "cockpit.recover_retry")}</Button>}
        {hand && <Button size="sm" tone="quiet" testId="recovery-hand" busy={sending} disabled={handed} icon={handed ? "check" : undefined} onClick={hand}>
          {t(handed && !sending ? "cockpit.sent_to_main" : "cockpit.recover_hand")}
        </Button>}
      </>}
    >
      {failure && <Notice tone="danger" compact role="alert" className="mt-2" message={failure} />}
    </CardFrame>
  );
}

import { useRef, useState } from "react";
import { t } from "../../i18n";
import { archiveSession } from "../../lib/agent-archives";
import { ApiError, errorText, isTransient, sessionPath } from "../../lib/api";
import { NEW_MAIN_FEATURE } from "../../lib/compaction";
import { uuid } from "../../lib/format";
import { apiOp } from "../../lib/ops";
import { navigate } from "../../lib/router";
import { hubHas, upsertSession, useStore } from "../../lib/store";
import type { Session } from "../../lib/types";
import { Button, toast } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { lazyDialog } from "../../ui/LazyOverlay";

const NewMainDialog = lazyDialog(() => import("../assistant/NewMainDialog").then((m) => m.NewMainDialog));

export function ContextRestartNotice({ session, isMain }: { session: Session; isMain: boolean }) {
  const canNewMain = useStore((s) => hubHas(s.features, NEW_MAIN_FEATURE));
  const key = "context-restart-dismissed:" + JSON.stringify([session.manager, session.machine_id, session.session_id]);
  const [dismissed, setDismissed] = useState(() => {
    try { return localStorage.getItem(key) === "1"; } catch { return false; }
  });
  const [newMain, setNewMain] = useState(false);
  const [starting, setStarting] = useState(false);
  const operation = useRef<string | undefined>(undefined);
  if (dismissed || session.archived || session.is_subagent || session.read_only_reason ||
      session.compaction?.state === "running" || (isMain && !canNewMain)) return null;

  const dismiss = () => {
    setDismissed(true);
    try { localStorage.setItem(key, "1"); } catch { /* The notice stays dismissed while this chat is open. */ }
  };
  const start = async () => {
    if (isMain) {
      setNewMain(true);
      return;
    }
    if (starting) return;
    const sourcePage = location.href;
    setStarting(true);
    try {
      const path = `${sessionPath(session.machine_id, session.session_id)}/continue-in-new-chat`;
      const opId = operation.current ??= uuid();
      let result: { state?: string; session?: Session };
      do {
        result = await apiOp(path, { method: "POST", json: {}, opId, timeout: 150_000 });
      } while (result.state === "pending");
      const next = result.session;
      if (!next || result.state === "unknown") {
        toast(t("chat-contextrestart.unknown"), "error");
        return;
      }
      const manager = next.manager ?? session.manager;
      upsertSession({ ...next, manager });
      if (location.href === sourcePage) {
        navigate({ name: "session", mid: next.machine_id, sid: next.session_id });
      }
      dismiss();
      // the old chat can be archived from the toast
      toast(t("chat-contextrestart.started"), "info", {
        label: t("chat-contextrestart.archive"),
        sticky: true,
        run: () => void archiveSession(session).then(() => toast(t("chat-contextrestart.archived"), "ok"),
          (e) => toast(errorText(e), "error")),
      });
    } catch (e) {
      if (e instanceof ApiError && e.status < 500 && !isTransient(e) && e.body.delivered !== "unknown") {
        operation.current = undefined;
      }
      toast(errorText(e), "error");
    } finally {
      setStarting(false);
    }
  };
  const action = isMain ? t("assistant-assistantchat.new_main_ellipsis")
    : starting ? t("chat-contextrestart.starting") : t("chat-contextrestart.continue");

  return (
    <>
      <Notice
        tone="attention"
        compact
        role="status"
        data-context-restart-notice
        message={isMain ? t("chat-contextrestart.main") : t("chat-contextrestart.regular")}
        actions={
          <Button size="sm" tone="secondary" className="touch-hit shrink-0 whitespace-nowrap" onClick={start} disabled={starting}>
            {action}
          </Button>
        }
        onDismiss={dismiss}
        dismissLabel={t("chat-contextrestart.dismiss")}
        dismissDisabled={starting}
      />
      {newMain && isMain && <NewMainDialog open onClose={() => setNewMain(false)} session={session} />}
    </>
  );
}

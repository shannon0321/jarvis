import { useState } from "react";
import { t } from "../i18n";
import { appArchiveDeps, restoreAgent } from "../lib/agent-archives";
import type { Session } from "../lib/types";
import { Button } from "./atoms";
import { Notice } from "./ErrorNotice";
import { Icon } from "./icons";

export function SessionDetailNotice({ error, retry }: { error: string; retry: () => void }) {
  return (
    <Notice
      tone="danger"
      compact
      role="alert"
      className="shrink-0 rounded-none border-x-0 border-t-0"
      message={error}
      actions={<Button size="sm" tone="quiet" onClick={retry}>{t("sidebar.retry")}</Button>}
    />
  );
}

/** An archived agent's chat (lib/agent-archives.ts): it is out of the lists until restored or used again. */
export function ArchivedNotice({ session }: { session: Session }) {
  const [busy, setBusy] = useState(false);
  return (
    <Notice
      tone="info"
      compact
      role="status"
      data-archived-notice
      className="shrink-0 rounded-none border-x-0 border-t-0"
      icon={<Icon name="archive" size={13} className="shrink-0 text-ink-3" />}
      message={t("chat-chatview.archived_notice")}
      actions={
        <Button size="sm" tone="quiet" icon="undo" busy={busy} onClick={() => { setBusy(true); void restoreAgent(session, appArchiveDeps).finally(() => setBusy(false)); }}>
          {t("chat-chatview.restore")}
        </Button>
      }
    />
  );
}

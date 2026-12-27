// "Session info" (iOS SessionInfoSheet), a chunk of its own: SessionDialogs.tsx loads it on the dialog's first open, so its
// fetch, its rows and the Persona conversation's standing permissions are not the first screen's, nor their words (the
// chat-sessioninfo namespace, which the first screen's catalog leaves to the rest) (#8261).
import { useEffect, useState } from "react";
import { api, errorText, sessionPath } from "../../lib/api";
import { contextProgress } from "../../lib/context-progress";
import { contextFacts } from "./ContextUsageDialog";
import { isMainSession } from "../../lib/conversation-role";
import { ago, externalLink, resumeCommand, shortPath } from "../../lib/format";
import { openLink } from "../../lib/links";
import { effortTitle, listedModeOption, listedModesOf, modeTitle } from "../../lib/session-actions";
import { useStore } from "../../lib/store";
import { formatTokens } from "../../lib/tokens";
import type { Session } from "../../lib/types";
import { Button, copyText, cx, Dialog, IconButton, Loading, toast } from "../../ui/atoms";
import { t } from "../../i18n";
import { AlwaysPermissions } from "./AlwaysPermissions";

interface SessionInfo {
  session_id?: string;
  transcript_path?: string;
  cwd?: string;
  model?: string;
  launcher?: string;
  git_branch?: string;
  version?: string;
  permission_mode?: string;
  effort?: string;
  context_tokens?: number;
  output_tokens?: number;
  compactions?: number;
  turns?: number;
  /** Nobody gives its counts (a runtime's session with no transcript on the computer, #8261): the zeros beside it stand
   *  in for older apps and are not shown. */
  usage_unknown?: boolean;
  started_at?: string;
  last_activity?: string;
}

/** How full the context is, and for Main what comes then; in words once it is. The count alone while the Manager names no limit. */
function contextText({ used, limit, percent, reading, label, rollover, compacts }: ReturnType<typeof contextProgress>) {
  if (percent == null || !limit || used == null) return reading.state ? label : tokens(used);
  if (percent === 100) return t(rollover ? "chat-sessioninfo.context_full_switches" : compacts ? "chat-sessioninfo.context_full_compacts" : "chat-sessioninfo.context_full");
  return t(rollover ? "chat-sessioninfo.context_switches" : "chat-sessioninfo.context_of", { percent, used: formatTokens(used), limit: formatTokens(limit) });
}

// Token counts as the Machines page and the apps write them (1.2K, 1.23M: lib/tokens.ts) with a localized unit; "" for a
// count nobody gave.
const tokens = (n?: number) => (n === undefined ? "" : t("chat-sessioninfo.tokens", { value: formatTokens(n) }));

// How it runs, how much it used, where it lives; ids and the resume command copy.
/** `title`: the conversation's name, which its export is called by. `copyAll`: everything there is to say of it as text, in place of
 *  the id alone (the main conversation's). */
export function SessionInfoDialog({ session, title, machineName, open, onClose, copyAll }: { session: Session; title: string; machineName: string; open: boolean; onClose: () => void; copyAll?: () => string }) {
  const [info, setInfo] = useState<SessionInfo | null>(null);
  const [error, setError] = useState("");
  const isMain = useStore((state) => isMainSession(state.assistant, session.session_id));
  useEffect(() => {
    if (!open) return;
    let live = true;
    setInfo(null);
    setError("");
    api<SessionInfo>(`${sessionPath(session.machine_id, session.session_id)}/info`)
      .then((r) => live && setInfo(r))
      .catch((e) => live && setError(errorText(e)));
    return () => {
      live = false;
    };
  }, [open, session.machine_id, session.session_id]);

  // counts nobody gives (#8261) are left out, not shown as zeros; a session that lists its own modes runs in one of them
  const counted = info && !info.usage_unknown ? info : undefined;
  const progress = contextProgress(session, isMain, counted?.context_tokens);
  const listed = listedModesOf(session);
  const mode = listed ? listedModeOption(info?.permission_mode && listed.includes(info.permission_mode) ? info.permission_mode : "default").title : modeTitle(info?.permission_mode);
  // a value in code, and what its button copies
  const groups: { title: string; rows: [string, string | undefined, boolean?, string?][] }[] = info
    ? [
        { title: t("chat-sessioninfo.group_run"), rows: [[t("chat-sessioninfo.model"), info.model], [t("chat-sessioninfo.launcher"), info.launcher || session.launcher], [t("chat-sessiondialogs.permission_mode"), mode], [t("chat-sessioninfo.effort"), effortTitle(info.effort)], [t("chat-sessioninfo.version"), info.version, true]] },
        { title: t("chat-sessioninfo.group_usage"), rows: [[t("chat-sessioninfo.context"), contextText(progress)], ...contextFacts(session, progress), [t("chat-sessioninfo.output"), tokens(counted?.output_tokens)], [t("chat-sessioninfo.turns"), counted?.turns !== undefined ? String(counted.turns) : ""], [t("chat-sessioninfo.compaction"), counted?.compactions ? t("chat-sessioninfo.compactions", { count: counted.compactions }) : ""], [t("chat-sessioninfo.started"), info.started_at && ago(info.started_at)], [t("chat-sessioninfo.last_activity"), info.last_activity && ago(info.last_activity)]] },
        { title: t("chat-sessioninfo.group_location"), rows: [[t("chat-sessioninfo.machine"), machineName], [t("chat-sessiondialogs.folder"), info.cwd ? shortPath(info.cwd) : undefined, true, info.cwd], [t("chat-sessioninfo.branch"), info.git_branch, true], [t("chat-sessioninfo.transcript"), info.transcript_path ? shortPath(info.transcript_path) : undefined, true]] },
      ]
    : [];

  return (
    <Dialog
      open={open}
      onClose={onClose}
      title={t(copyAll ? "chat-chatview.session_overview" : "chat-sessioninfo.info_title")}
      width={480}
      footer={
        <>
          {/* the whole conversation as Markdown (#7375): its dialog takes this one's place, a chunk of its own */}
          <Button tone="quiet" icon="download" onClick={() => {
            onClose();
            void import("./ExportDialog").then((m) => m.openExportDialog({ session, title, machineName, assistant: Boolean(copyAll) }), (e: unknown) => toast(errorText(e), "error"));
          }}>
            {t("chat-chatview.export")}
          </Button>
          <Button tone="quiet" icon="copy" onClick={() => copyText(session.session_id)}>
            {t("chat-sessioninfo.copy_session_id")}
          </Button>
          {copyAll && <Button tone="secondary" icon="copy" onClick={() => copyText(copyAll())}>{t("chat-sessioninfo.copy_all")}</Button>}
          {externalLink(session) && (
            <Button tone="secondary" icon="external" onClick={() => openLink(externalLink(session)!)}>
              {t("chat-sessioninfo.open_in_lark")}
            </Button>
          )}
          {/* none for a runtime's session (resumeCommand): its runtime keeps it */}
          {!session.assistant && resumeCommand(session) && (
            <Button tone="secondary" icon="terminal" onClick={() => copyText(resumeCommand(session))}>
              {t("chat-sessioninfo.copy_resume_command")}
            </Button>
          )}
        </>
      }
    >
      {!info && !error && (
        <div className="flex justify-center py-6">
          <Loading />
        </div>
      )}
      {error && <p className="py-4 text-[13px] text-red">{error}</p>}
      <div className="flex flex-col gap-3">
        {open && session.assistant && <AlwaysPermissions key={session.session_id} session={session.session_id} />}
        {groups.map((g) => {
          const rows = g.rows.filter(([, v]) => v);
          if (!rows.length) return null;
          return (
            <section key={g.title}>
              <h3 className="mb-1 text-submeta font-medium text-ink-3">{g.title}</h3>
              <div className="divide-y divide-line overflow-hidden rounded-[10px] bg-inset shadow-hairline">
                {rows.map(([k, v, mono, copy]) => (
                  <div key={k} className="flex items-center gap-3 px-3 py-1.5 text-[12.5px]">
                    <span className="max-w-[42%] min-w-16 shrink-0 text-ink-3">{k}</span>
                    <span title={v} className={cx("min-w-0 flex-1 text-ink", mono ? "truncate font-mono text-[12px]" : "[overflow-wrap:anywhere]")}>
                      {v}
                    </span>
                    {copy && <IconButton icon="copy" label={t("chat-sessioninfo.copy_folder")} size={20} iconSize={12} className="shrink-0" onClick={() => void copyText(copy)} />}
                  </div>
                ))}
              </div>
            </section>
          );
        })}
      </div>
    </Dialog>
  );
}

// A stopped Agent's chat: uses the unified Notice surface (info tone normally, danger tone on resume failure)
// with explicit next-step controls (Terminal and Resume).
import { t } from "../../i18n";
import { resumeInTerminal, useResume } from "../../lib/agent-resume";
import { Button } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { Icon } from "../../ui/icons";

export function StoppedAgentLine({ mid, sid, onTerminal }: { mid: string; sid: string; onTerminal: () => void }) {
  const resume = useResume(mid, sid);
  const failed = resume.phase === "failed";
  return (
    <Notice
      tone={failed ? "danger" : "info"}
      compact
      role="status"
      data-stopped-agent
      icon={failed ? undefined : <Icon name="stop" size={13} className="shrink-0 text-ink-3" />}
      message={t("chat-chatview.stopped_line")}
      description={failed ? <span role="alert" className="text-red">{t("chat-chatview.resume_failed", { error: resume.error })}</span> : undefined}
      actions={
        <>
          <Button size="sm" tone="quiet" icon="terminal" onClick={onTerminal}>{t("chat-chatview.terminal")}</Button>
          <Button
            size="sm"
            tone="secondary"
            icon="play"
            busy={resume.phase === "resuming"}
            onClick={() => void resumeInTerminal(mid, sid, onTerminal)}
          >
            {t("chat-chatview.resume")}
          </Button>
        </>
      }
    />
  );
}

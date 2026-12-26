// Status banners and stopped-state views for the dev server preview panel.
import { useState } from "react";
import { safeExternal } from "../../../lib/preview";
import { Button, cx, IconButton } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import { hasKey, t } from "../../../i18n";
import { Empty } from "../files/parts";
import type { Bar, Conn } from "./model";

/** Text in an empty state that breaks between words (the state's own breaks anywhere, for paths). */
export function Words({ children }: { children: React.ReactNode }) {
  return <span className="break-normal">{children}</span>;
}

/** Why the page is not shown any more, and what to do. */
export function PreviewStopped({ conn, port, machineName, onRetry, onGone }: { conn: Conn; port: number; machineName: string; onRetry: () => void; onGone: () => void }) {
  if (conn.kind === "closed") return <Empty icon="web" title={t("preview.closed")} action={<Button icon="retry" onClick={onRetry}>{t("preview.reopen")}</Button>} />;
  if (conn.kind !== "error") return null;
  switch (conn.code) {
    case "no_browser":
      return <Empty icon="web" title={t("preview.no_browser_title", { machine: machineName })} detail={<Words>{t("preview.no_browser_detail")}</Words>} action={<Button icon="retry" onClick={onRetry}>{t("preview.retry")}</Button>} />;
    case "port_gone":
      return (
        <Empty
          icon="web"
          title={t("preview.port_gone", { port })}
          detail={<Words>{t("preview.port_gone_detail")}</Words>}
          action={
            <div className="flex gap-2">
              <Button icon="retry" onClick={onRetry}>{t("preview.retry")}</Button>
              <Button tone="quiet" onClick={onGone}>{t("preview.servers")}</Button>
            </div>
          }
        />
      );
    case "offline":
      return <Empty icon="machine" title={t("preview.offline", { machine: machineName })} action={<Button icon="retry" onClick={onRetry}>{t("preview.retry")}</Button>} />;
    case "node_outdated":
      return <Empty icon="info" title={t("preview.old_title")} detail={<Words>{t("preview.old_detail", { machine: machineName })}</Words>} />;
    default:
      return <Empty icon="info" title={t("preview.open_failed")} detail={conn.error} action={<Button icon="retry" onClick={onRetry}>{t("preview.retry")}</Button>} />;
  }
}

/** A line over the page: a link it wanted to open elsewhere, a load that failed, a dialog it is waiting on. */
export function PreviewBar({ bar, onClose, send }: { bar: Bar; onClose: () => void; send: (m: Record<string, unknown>) => void }) {
  const [answer, setAnswer] = useState(bar.kind === "dialog" ? (bar.dialog.default ?? "") : "");
  const row = "flex shrink-0 items-center gap-2 border-b border-line bg-surface px-3 py-2 text-[12.5px] text-ink-2";
  if (bar.kind === "external") {
    const url = safeExternal(bar.url);
    return (
      <div className={row} data-preview-bar="external">
        <Icon name="external" size={13} className="shrink-0 text-ink-3" />
        <span className="line-clamp-2 min-w-0 flex-1 [overflow-wrap:anywhere]" title={bar.url}>
          {t("preview.external", { url: bar.url })}
        </span>
        {url && (
          <a href={url} target="_blank" rel="noopener noreferrer" onClick={onClose} className="shrink-0 rounded-[6px] px-1.5 py-0.5 font-medium whitespace-nowrap text-accent-ink hover:bg-hover">
            {t("preview.open_tab")}
          </a>
        )}
        <IconButton icon="x" label={t("preview.dismiss")} size={24} iconSize={13} onClick={onClose} />
      </div>
    );
  }
  if (bar.kind === "dialog") {
    const d = bar.dialog;
    const answerIt = (accept: boolean) => {
      send({ t: "dialog", accept, text: accept ? answer : "" });
      onClose();
    };
    return (
      <div className={cx(row, "flex-wrap")} data-preview-bar="dialog">
        <Icon name="info" size={13} className="shrink-0 text-ink-3" />
        <span className="min-w-0 flex-1 [overflow-wrap:anywhere]">{d.kind === "beforeunload" ? t("preview.leave") : d.message}</span>
        {d.kind === "prompt" && (
          <input autoFocus value={answer} onChange={(e) => setAnswer(e.target.value)} onKeyDown={(e) => e.key === "Enter" && answerIt(true)} className="h-7 min-w-0 flex-1 rounded-[6px] bg-field px-2 text-[12.5px] text-ink outline-none" />
        )}
        {d.kind !== "alert" && (
          <Button tone="quiet" onClick={() => answerIt(false)}>
            {t("preview.cancel")}
          </Button>
        )}
        <Button tone="accent" onClick={() => answerIt(true)}>
          {t("preview.ok")}
        </Button>
      </div>
    );
  }
  const text = bar.kind === "failed" ? t("preview.failed", { error: bar.error }) : bar.kind === "crashed" ? t("preview.crashed") : hasKey(`preview.notice_${bar.code}`) ? t(`preview.notice_${bar.code}`) : bar.code;
  return (
    <div className={row} data-preview-bar={bar.kind}>
      <Icon name="warning" size={13} className="shrink-0 text-orange" />
      <span className="min-w-0 flex-1 truncate" title={text}>
        {text}
      </span>
      {bar.kind !== "notice" && (
        <button type="button" onClick={() => send({ t: "reload" })} className="shrink-0 rounded-[6px] px-1.5 py-0.5 font-medium whitespace-nowrap text-accent-ink hover:bg-hover">
          {t("preview.reload")}
        </button>
      )}
      <IconButton icon="x" label={t("preview.dismiss")} size={24} iconSize={13} onClick={onClose} />
    </div>
  );
}

// Above the composer while a session runs on a fallback model after an upstream refusal: uses the unified attention Notice
// surface (neutral bg-surface card with amber warning mark, collapsible details, and explicit next-step actions).
import { useState } from "react";
import { fallbackView } from "../../lib/model-fallback";
import { restoreErrorText, restoreModel } from "../../lib/model-restore";
import { replyModelName } from "../../lib/model-change";
import type { Session } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { Notice } from "../../ui/ErrorNotice";
import { t } from "../../i18n";

export function ModelFallbackCard({ session, headless, onNewMain }: { session: Session; headless: boolean; onNewMain?: () => void }) {
  const [busy, setBusy] = useState(false);
  const [error, setError] = useState("");
  const v = fallbackView(session);
  if (!v) return null;
  const working = session.state === "working";
  const restore = async () => {
    setBusy(true);
    setError("");
    try {
      await restoreModel(session.machine_id, session.session_id);
    } catch (e) {
      setError(restoreErrorText(e));
    } finally {
      setBusy(false);
    }
  };
  const canRestore = headless && !v.pending;
  const facts = (
    <>
      {v.original && <span className="[overflow-wrap:anywhere]">{t("chat-refusal.original", { model: v.original })}</span>}
      <span className="[overflow-wrap:anywhere]">{t("chat-refusal.fallback", { model: v.fallback })}</span>
      {v.error && <span className="break-words whitespace-pre-wrap">{t("chat-refusal.error_after", { text: v.error })}</span>}
      {v.pending && <span>{t("chat-refusal.unverified")}</span>}
      {headless && <span>{t("chat-refusal.no_promise")}</span>}
    </>
  );
  const headline = headless
    ? v.pending
      ? t("chat-refusal.pending_title")
      : v.cause
        ? t("chat-refusal.plain_card_cause", { model: replyModelName(v.fallback), cause: v.cause })
        : t("chat-refusal.plain_card", { model: replyModelName(v.fallback) })
    : v.pending
      ? t("chat-refusal.pending_title")
      : t("chat-refusal.title");

  return (
    <Notice
      tone={error ? "danger" : "attention"}
      role="status"
      data-testid="model-fallback"
      message={<span className="font-medium text-ink">{headline}</span>}
      description={
        <div className="flex flex-col gap-1">
          {headless ? (
            <>
              {v.pending && v.target && <span className="text-ink">{t("chat-refusal.pending_target", { model: replyModelName(v.target) })}</span>}
              {v.returning && (
                <span className="text-ink" data-testid="model-fallback-returning">
                  {t("chat-refusal.returning", { model: replyModelName(v.returning) })}
                </span>
              )}
              <details data-testid="model-fallback-details" className="text-ink-3">
                <summary className="cursor-pointer select-none">{t("chat-refusal.details")}</summary>
                <div className="mt-1 flex flex-col gap-1 text-ink-2">{facts}</div>
              </details>
            </>
          ) : (
            <>
              <div className="flex flex-col gap-1">{facts}</div>
              <span className="text-ink-3">{t("chat-refusal.terminal_hint")}</span>
            </>
          )}
          {error && (
            <span role="alert" className="text-red">
              {error}
            </span>
          )}
        </div>
      }
      actions={(canRestore || onNewMain) ? (
        <>
          {onNewMain && <Button size="sm" onClick={onNewMain}>{t("chat-refusal.new_main")}</Button>}
          {canRestore && (
            <Button size="sm" tone="primary" busy={busy} disabled={working || busy} onClick={() => void restore()}>
              {t("chat-refusal.restore")}
            </Button>
          )}
        </>
      ) : undefined}
    />
  );
}

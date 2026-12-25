import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { readKnowledgePage } from "../../lib/knowledge-store";
import type { KnowledgePage } from "../../lib/types";
import { Button, Loading } from "../../ui/atoms";
import { Markdown } from "../../ui/Markdown";
import { PanelHeader } from "../../ui/PanelHeader";

/** Remove a leading H1 that duplicates the panel header title so the title is shown once. */
function stripDuplicateHeading(text: string, title: string): string {
  const m = /^\s*#\s+([^\n]+)\n+/.exec(text);
  if (m && m[1].trim().toLowerCase() === title.trim().toLowerCase()) {
    return text.slice(m[0].length);
  }
  return text;
}

/** Read-only viewer for a knowledge page opened from a main-chat memory receipt. */
export function KnowledgePagePanel({ pageRef, title, category }: { pageRef: string; title?: string; category?: string }) {
  const [page, setPage] = useState<KnowledgePage | null>(null);
  const [error, setError] = useState("");
  const [attempt, setAttempt] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    setPage(null);
    setError("");
    readKnowledgePage(pageRef, controller.signal).then(
      (doc) => { if (!controller.signal.aborted) setPage(doc); },
      (err: unknown) => { if (!controller.signal.aborted) setError(errorText(err) || t("knowledge-settings.page_load_failed")); },
    );
    return () => controller.abort();
  }, [pageRef, attempt]);

  const heading = page?.title || title || t("knowledge-settings.title");
  const subtitle = [
    page?.category || category,
    page?.last_confirmed && t("knowledge-settings.page_confirmed", { date: page.last_confirmed }),
  ].filter(Boolean).join(" · ") || undefined;

  return (
    <div className="flex min-h-0 flex-1 flex-col bg-page" data-knowledge-page-panel={pageRef}>
      <PanelHeader title={heading} subtitle={subtitle} />
      <div className="min-h-0 flex-1 overflow-y-auto px-5 py-4">
        {!page && !error && (
          <div className="motion-wait flex justify-center py-12">
            <Loading />
          </div>
        )}
        {error && (
          <div className="flex flex-col items-start gap-3 py-8">
            <p className="text-meta text-ink-2">{error}</p>
            <Button tone="quiet" icon="retry" onClick={() => setAttempt((n) => n + 1)}>
              {t("knowledge-settings.page_retry")}
            </Button>
          </div>
        )}
        {page && (
          <div className="mx-auto max-w-[680px]">
            <Markdown text={stripDuplicateHeading(page.text, heading)} />
          </div>
        )}
      </div>
    </div>
  );
}

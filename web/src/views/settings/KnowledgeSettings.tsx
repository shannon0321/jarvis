import { useEffect, useState } from "react";
import { t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { readKnowledgeStore } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import type { KnowledgeStoreStatus } from "../../lib/types";
import { Button } from "../../ui/atoms";
import { KnowledgeRules } from "./KnowledgeRules";
import { Group, Row } from "./SettingsParts";

function syncLabel(status: string): string {
  switch (status) {
    case "local": return t("knowledge-settings.local");
    case "up_to_date": return t("knowledge-settings.up_to_date");
    case "ahead": return t("knowledge-settings.ahead");
    case "behind": return t("knowledge-settings.behind");
    case "diverged": return t("knowledge-settings.diverged");
    case "dirty": return t("knowledge-settings.dirty");
    case "remote_mismatch": return t("knowledge-settings.remote_mismatch");
    case "unmounted": return t("knowledge-settings.unmounted");
    default: return t("knowledge-settings.unknown");
  }
}

// The knowledge store's state, read-only: the main conversation changes it (persona_settings knowledge.store), so its button
// writes that request, with the store as it is now, into the main chat's box.
export function KnowledgeSettings() {
  const [state, setState] = useState<KnowledgeStoreStatus | null>(null);
  const [loadError, setLoadError] = useState("");
  const [retry, setRetry] = useState(0);

  useEffect(() => {
    const controller = new AbortController();
    readKnowledgeStore(controller.signal).then(
      (status) => { if (!controller.signal.aborted) setState(status); },
      (error: unknown) => {
        if (!controller.signal.aborted && !(error instanceof ApiError && error.status === 404)) {
          setLoadError(errorText(error));
        }
      },
    );
    return () => controller.abort();
  }, [retry]);

  if (!state && !loadError) return null;
  const mode = state?.mode === "remote" ? t("knowledge-settings.remote") : state?.mounted ? t("knowledge-settings.local") : t("knowledge-settings.unmounted");

  return (
    <>
      <Group title={t("knowledge-settings.title")} anchor="knowledge-store">
        {loadError && <Row label={loadError}>
          <Button tone="quiet" onClick={() => { setLoadError(""); setRetry((n) => n + 1); }}>
            {t("knowledge-settings.reload")}
          </Button>
        </Row>}
        {state && <>
          <Row label={t("knowledge-settings.mode")}>{mode}</Row>
          {state.mounted && <>
            <Row label={t("knowledge-settings.branch")} mono>{state.branch}</Row>
            <Row label={t("knowledge-settings.sync")}>{syncLabel(state.sync)}</Row>
            <Row label={t("knowledge-settings.documents")}>{state.documents}</Row>
            <Row label={t("knowledge-settings.chunks")}>{state.chunks}</Row>
          </>}
          <div className="flex justify-end px-4 py-2.5">
            <Button tone="quiet" icon="chat" onClick={() => void prefillPersona(t("knowledge-settings.ask_text", { state: [mode, state.mounted && state.branch].filter(Boolean).join(" · ") }))}>
              {t("knowledge-settings.ask")}
            </Button>
          </div>
        </>}
      </Group>
      {/* Below the store: it is read after the store's state, and nothing above it may move. */}
      {state?.mounted && <KnowledgeRules />}
    </>
  );
}

import { useEffect, useState } from "react";
import { formatDate, t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { loadFeedNotices, useFeed } from "../../lib/feed";
import { field, instructionConflict } from "../../lib/feed-content";
import { useStore } from "../../lib/store";
import { readKnowledgeRules, readKnowledgeStore } from "../../lib/knowledge-store";
import { prefillPersona } from "../../lib/outbox";
import type { KnowledgeStoreStatus } from "../../lib/types";
import { Button, cx } from "../../ui/atoms";
import { FoldGroup, Group, Row } from "./SettingsParts";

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

/** The sync states somebody has to do something about. */
const OFF_SYNC = new Set(["behind", "diverged", "dirty", "remote_mismatch"]);

/** How many rules are in force, and how many of them somebody disputes. */
type RuleCount = { active: number; disputed: number };

// The knowledge store's state, read-only: the main conversation changes it (persona_settings knowledge.store), so its button
// writes that request, with the store as it is now, into the main chat's box. The owner's rules have a page of their own;
// a row here says how many are in force and leads to it.
export function KnowledgeSettings({ onOpenRules }: { onOpenRules: () => void }) {
  return <><KnowledgeStore onOpenRules={onOpenRules} /><InstructionNotices /></>;
}

function KnowledgeStore({ onOpenRules }: { onOpenRules: () => void }) {
  const [state, setState] = useState<KnowledgeStoreStatus | null>(null);
  const [loadError, setLoadError] = useState("");
  const [retry, setRetry] = useState(0);
  // null: not read, or not readable now; "none": this hub has no rules.
  const [rules, setRules] = useState<RuleCount | "none" | null>(null);

  useEffect(() => {
    const controller = new AbortController();
    readKnowledgeStore(controller.signal).then(
      (status) => {
        if (controller.signal.aborted) return;
        setState(status);
        if (!status.mounted) return;
        readKnowledgeRules(controller.signal).then(
          ({ rules: active }) => {
            if (!controller.signal.aborted) setRules({ active: active.length, disputed: active.filter((rule) => rule.disputed?.length).length });
          },
          (error: unknown) => {
            if (!controller.signal.aborted && error instanceof ApiError && error.status === 404) setRules("none");
          },
        );
      },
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
    <Group title={t("knowledge-settings.title")} anchor="knowledge-store">
      {loadError && <Row label={loadError}>
        <Button onClick={() => { setLoadError(""); setRetry((n) => n + 1); }}>
          {t("knowledge-settings.reload")}
        </Button>
      </Row>}
      {state && <Row anchor="knowledge-state" label={<>
        {mode}
        {state.mounted && state.sync !== "local" && <> · <span className={cx(OFF_SYNC.has(state.sync) && "text-attention")}>{syncLabel(state.sync)}</span></>}
        {state.mounted && <> · {t("knowledge-settings.documents_count", { count: state.documents })}</>}
      </>}>
        <Button icon="chat" onClick={() => void prefillPersona(t("knowledge-settings.ask_text", { state: [mode, state.mounted && state.branch].filter(Boolean).join(" · ") }))}>
          {t("knowledge-settings.ask")}
        </Button>
      </Row>}
      {state?.mounted && rules !== "none" && <Row anchor="rules" label={t("knowledge-settings.rules")} onClick={onOpenRules}
        hint={rules && <>
          {t("knowledge-settings.active_count", { count: rules.active })}
          {rules.disputed > 0 && <> · <span className="text-attention">{t("knowledge-settings.review_count", { count: rules.disputed })}</span></>}
        </>} />}
    </Group>
  );
}

/** A sync report records a past event. Only the manager knows whether the files still differ. */
function InstructionNotices() {
  const main = useStore((s) => s.assistant?.main);
  const feed = useFeed((s) => main ? s.feeds[main] : undefined);
  const [open, setOpen] = useState(false);
  useEffect(() => {
    if (main) void loadFeedNotices(main);
  }, [main]);
  const reports = new Map<string, string>();
  for (const item of feed ?? []) {
    if (!instructionConflict(item)) continue;
    const text = field(item, "text")?.trim();
    if (text) reports.set(text, item.at);
  }
  if (!reports.size) return null;
  return (
    <FoldGroup anchor="instruction-sync" label={t("knowledge-settings.sync_notices", { count: reports.size })} open={open} onToggle={() => setOpen(!open)}>
      {[...reports].sort(([, a], [, b]) => Date.parse(b) - Date.parse(a)).map(([message, at]) => (
        <Row key={message} label={formatDate(new Date(at), { dateStyle: "medium", timeStyle: "short" })} hint={<span className="[overflow-wrap:anywhere]">{message}</span>} wrapHint />
      ))}
    </FoldGroup>
  );
}

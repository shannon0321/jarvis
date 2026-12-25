import { useEffect, useState } from "react";
import { formatDate, t } from "../../i18n";
import { ApiError, errorText } from "../../lib/api";
import { changeKnowledgeRule, readKnowledgeRules } from "../../lib/knowledge-store";
import type { KnowledgeRule, KnowledgeRules as Rules } from "../../lib/types";
import { Button, Collapse, cx, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Group, Row, SettingsHint } from "./SettingsParts";

/** "所有工作", or the repository's name. */
const scopeName = (scope: string) => scope === "global" ? t("knowledge-settings.all_work") : scope.replace(/^repo:/, "");

/** What the owner said or picked, without the card's id. */
function said(quote: string): string {
  const card = /^odc_[0-9a-f]+:\s*/.exec(quote);
  return card ? t("knowledge-settings.card_answer", { text: quote.slice(card[0].length) }) : t("knowledge-settings.you_said", { text: quote });
}

// A date without a time: read in UTC, so that no time zone turns it into the day before.
const day = (date: string) => formatDate(date, { month: "short", day: "numeric", timeZone: "UTC" });

/** One rule on one line; a press opens what it rests on and what the owner can do with it. */
function RuleRow({ rule, ended, open, busy, onToggle, onAct }: {
  rule: KnowledgeRule; ended?: boolean; open: boolean; busy: boolean; onToggle: () => void; onAct: () => void;
}) {
  return (
    <li>
      <button type="button" aria-expanded={open} onClick={onToggle}
        className="flex w-full min-w-0 items-center gap-2 px-4 py-2 text-left text-meta transition-colors duration-(--dur-touch) hover:bg-hover focus-ring-inset pointer-coarse:min-h-11">
        <span className={cx("min-w-0 flex-1", ended ? "text-ink-3" : "text-ink", open ? "break-words" : "truncate max-sm:line-clamp-2 max-sm:whitespace-normal")}>{rule.rule}</span>
        <Icon name="chevronRight" size={12} className={cx("shrink-0 text-ink-3 transition-transform duration-(--dur-touch)", open && "rotate-90")} />
      </button>
      <Collapse open={open} lazy>
        <div className="flex flex-col gap-1.5 px-4 pb-3 text-label text-ink-2">
          {rule.quotes?.map((quote) => <p key={quote} className="break-words">{said(quote)}</p>)}
          {rule.disputed?.map((text) => <p key={text} className="break-words">{t("knowledge-settings.disputed", { text })}</p>)}
          <div className="flex items-center justify-between gap-2">
            <span className="text-ink-3">
              {[rule.since && t("knowledge-settings.since", { date: day(rule.since) }), rule.until && t("knowledge-settings.until", { date: day(rule.until) })].filter(Boolean).join(" · ")}
            </span>
            <Button size="sm" tone="quiet" busy={busy} onClick={onAct}>
              {ended ? t("knowledge-settings.restore") : t("knowledge-settings.end")}
            </Button>
          </div>
        </div>
      </Collapse>
    </li>
  );
}

// The owner's standing rules, which Agents are handed with their work. Only the owner changes them: here they end or
// restore one; a new or changed one is said to the main conversation.
export function KnowledgeRules() {
  const [data, setData] = useState<Rules | null>(null);
  const [loadError, setLoadError] = useState("");
  const [retry, setRetry] = useState(0);
  const [open, setOpen] = useState("");
  const [showEnded, setShowEnded] = useState(false);
  const [busy, setBusy] = useState("");

  useEffect(() => {
    const controller = new AbortController();
    readKnowledgeRules(controller.signal).then(
      (rules) => { if (!controller.signal.aborted) setData(rules); },
      (error: unknown) => {
        if (!controller.signal.aborted && !(error instanceof ApiError && error.status === 404)) setLoadError(errorText(error));
      },
    );
    return () => controller.abort();
  }, [retry]);

  const change = async (op: "end" | "restore", page: string) => {
    setBusy(page);
    try {
      setData(await changeKnowledgeRule({ op, page }));
      setOpen("");
      if (op === "end") {
        toast(t("knowledge-settings.ended_toast"), "ok", { label: t("knowledge-settings.undo"), run: () => void change("restore", page) });
      } else {
        toast(t("knowledge-settings.restored_toast"), "ok");
      }
    } catch (error) {
      toast(errorText(error), "error");
    } finally {
      setBusy("");
    }
  };

  useEffect(() => {
    if (!data || typeof location === "undefined" || location.hash !== "#settings-rules") return;
    document.getElementById("settings-rules")?.scrollIntoView?.({ block: "start" });
  }, [data]);

  // Nothing to show without a knowledge store or from a hub without rules.
  if (!data && !loadError) return null;
  const scopes = [...new Set(data?.rules.map((rule) => rule.applies_to))];
  const row = (rule: KnowledgeRule, ended?: boolean) => (
    <RuleRow key={rule.page} rule={rule} ended={ended} open={open === rule.page} busy={busy === rule.page}
      onToggle={() => setOpen((page) => page === rule.page ? "" : rule.page)}
      onAct={() => void change(ended ? "restore" : "end", rule.page)} />
  );

  const any = !!data && data.rules.length + data.ended.length > 0;
  return (
    <Group id="settings-rules" title={t("knowledge-settings.rules")} anchor="rules" footer={any ? t("knowledge-settings.rules_hint") : undefined}>
      {loadError && <Row label={loadError}>
        <Button tone="quiet" onClick={() => { setLoadError(""); setRetry((n) => n + 1); }}>{t("knowledge-settings.reload")}</Button>
      </Row>}
      {data && !data.rules.length && !data.ended.length && <SettingsHint>{t("knowledge-settings.rules_empty")}</SettingsHint>}
      {scopes.map((scope) => (
        <section key={scope} data-rule-scope={scope}>
          <h3 className="px-4 pt-2.5 pb-1 text-label font-medium text-ink-3">{scopeName(scope)}</h3>
          <ul>{data!.rules.filter((rule) => rule.applies_to === scope).map((rule) => row(rule))}</ul>
        </section>
      ))}
      {!!data?.ended.length && <div>
        <button type="button" aria-expanded={showEnded} onClick={() => setShowEnded((x) => !x)}
          className="flex w-full items-center gap-2 px-4 py-2 text-left text-label text-ink-3 transition-colors duration-(--dur-touch) hover:bg-hover focus-ring-inset pointer-coarse:min-h-11">
          <span className="flex-1">{t("knowledge-settings.ended", { count: data.ended.length })}</span>
          <Icon name="chevronRight" size={12} className={cx("shrink-0 transition-transform duration-(--dur-touch)", showEnded && "rotate-90")} />
        </button>
        <Collapse open={showEnded} lazy>
          <ul>{data.ended.map((rule) => row(rule, true))}</ul>
        </Collapse>
      </div>}
    </Group>
  );
}

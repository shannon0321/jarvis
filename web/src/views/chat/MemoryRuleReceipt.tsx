import { useMemo, useState } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { useFeed, type FeedItem, type ReceiptFeedEntry } from "../../lib/feed";
import { changeKnowledgeRule } from "../../lib/knowledge-store";
import { openPanel } from "../../lib/panel";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import { mediaMatches, PHONE } from "../../lib/viewport";
import { Collapse, cx, Spinner, toast } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { useExpanded } from "./expanded";

/** What the hub writes in a `kind: "rule"` feed item body. */
interface RuleChange {
  action: "added" | "changed" | "replaced" | "ended" | "undone";
  rule: string;
  applies_to?: string;
  old?: string[];
}

/** What the hub writes in a `kind: "memory"` feed item body. */
interface MemoryChange {
  action?: "added" | "updated";
  title?: string;
  summary?: string;
  domain?: string;
  category?: string;
  kind?: string;
  page?: string;
}

const VALID_REF = /^[^/\\\x00]+$/;

function safePageRef(raw: unknown): string | undefined {
  if (typeof raw !== "string") return undefined;
  const ref = raw.trim();
  if (!ref || !VALID_REF.test(ref) || ref.includes("..")) return undefined;
  return ref;
}

function ruleScopeLabel(appliesTo: string | undefined): string {
  const scope = (appliesTo ?? "").trim();
  if (!scope || scope === "global") return t("knowledge-settings.receipt_scope_global");
  return scope.replace(/^repo:/, "");
}

function ruleActionLabel(action: RuleChange["action"]): string {
  switch (action) {
    case "added": return t("knowledge-settings.receipt_rule_added");
    case "ended": return t("knowledge-settings.receipt_rule_ended");
    case "undone": return t("knowledge-settings.receipt_rule_undone");
    default: return t("knowledge-settings.receipt_rule_updated");
  }
}

function memoryActionLabel(action: MemoryChange["action"]): string {
  return action === "updated"
    ? t("knowledge-settings.receipt_memory_updated")
    : t("knowledge-settings.receipt_memory_added");
}

function memoryCategoryLabel(change: MemoryChange): string | undefined {
  const cat = typeof change.category === "string" ? change.category.trim() : "";
  if (cat && !cat.includes("/") && !cat.includes("\\")) return cat;
  const domain = typeof change.domain === "string" ? change.domain.trim() : "";
  if (domain && !domain.includes("/") && !domain.includes("\\")) return domain;
  return undefined;
}

function memoryBodyText(change: MemoryChange): { lead?: string; body: string } | null {
  const title = typeof change.title === "string" ? change.title.trim() : "";
  const summary = typeof change.summary === "string" ? change.summary.trim() : "";
  if (!title && !summary) return null;
  if (!summary) return { body: title };
  if (!title) return { body: summary };
  const compactTitle = title.replace(/\s+/g, "").toLowerCase();
  const compactSummary = summary.replace(/\s+/g, "").toLowerCase();
  const prefix = compactTitle.slice(0, Math.min(4, compactTitle.length));
  if (compactSummary.includes(compactTitle) || (prefix.length >= 4 && compactSummary.startsWith(prefix))) {
    return { body: summary };
  }
  return { lead: title, body: summary };
}

function summarizeTags(tags: string[], maxShown = 3): string {
  if (!tags.length) return "";
  const counts = new Map<string, number>();
  for (const tag of tags) counts.set(tag, (counts.get(tag) ?? 0) + 1);
  const sorted = [...counts.entries()].sort((a, b) => b[1] - a[1]);
  const shown = sorted.slice(0, maxShown).map(([label, count]) => `${label} ${count}`);
  const rest = sorted.length - shown.length;
  if (rest > 0) shown.push(t("knowledge-settings.receipt_scope_more", { count: rest }));
  return shown.join(" · ");
}

function groupHeading(receiptKind: "rule" | "memory", items: readonly ReceiptFeedEntry[]): string {
  const count = items.length;
  if (receiptKind === "memory") {
    const allAdded = items.every((e) => (e.item.body as MemoryChange | undefined)?.action !== "updated");
    return t(allAdded ? "knowledge-settings.receipt_memory_group_added" : "knowledge-settings.receipt_memory_group_updated", { count });
  }
  const actions = items.map((e) => (e.item.body as RuleChange | undefined)?.action);
  if (actions.every((a) => a === "added")) return t("knowledge-settings.receipt_rule_group_added", { count });
  if (actions.every((a) => a === "ended")) return t("knowledge-settings.receipt_rule_group_ended", { count });
  return t("knowledge-settings.receipt_rule_group_updated", { count });
}

function openKnowledgePage(ref: string, title?: string, category?: string) {
  openPanel({ kind: "knowledge", ref, ...(title ? { title } : {}), ...(category ? { category } : {}) });
}

function openRulesSettings() {
  navigate(settingsHref("general", null, mediaMatches(PHONE), null, "rules"));
}

async function runUndoRule(lineId: string): Promise<void> {
  await changeKnowledgeRule({ op: "undo", line: lineId });
}

function UndoAction({ undone, busy, onUndo }: { undone: boolean; busy: boolean; onUndo: () => void }) {
  if (undone) {
    return (
      <span data-receipt-status="undone" className="text-label whitespace-nowrap text-ink-3">
        {t("knowledge-settings.receipt_undone")}
      </span>
    );
  }
  return (
    <button
      type="button"
      disabled={busy}
      aria-busy={busy}
      onClick={onUndo}
      className="touch-hit -my-0.5 -mr-1.5 inline-flex items-center gap-1 rounded-chip px-1.5 py-0.5 text-label whitespace-nowrap text-ink-3 transition-colors duration-(--dur-touch) hover:bg-hover hover:text-ink disabled:opacity-60"
    >
      {busy && <Spinner size={11} className="text-ink-3" />}
      <span>{t("knowledge-settings.line_undo")}</span>
    </button>
  );
}

function ViewMemoryAction({ onView }: { onView: () => void }) {
  return (
    <button
      type="button"
      data-memory-view
      onClick={onView}
      className="touch-hit -my-0.5 -mr-1.5 inline-flex items-center gap-0.5 rounded-chip px-1.5 py-0.5 text-label font-medium whitespace-nowrap text-accent-ink transition-colors duration-(--dur-touch) hover:bg-hover hover:underline"
    >
      <span>{t("knowledge-settings.receipt_memory_view")}</span>
      <Icon name="chevronRight" size={11} className="shrink-0" />
    </button>
  );
}

/** L1 frameless whisper-light receipt for a single rule change or a single non-rule memory write. */
export function MemoryRuleReceipt({ item, undone }: { item: FeedItem; undone?: boolean }) {
  if (item.kind === "memory") return <SingleMemoryReceipt item={item} />;
  return <SingleRuleReceipt item={item} undone={undone} />;
}

function SingleRuleReceipt({ item, undone }: { item: FeedItem; undone?: boolean }) {
  const storeUndone = useFeed((s) =>
    !!s.feeds[item.conversation]?.some((other) => other.kind === "rule" && other.ref === item.id));
  const [busy, setBusy] = useState(false);
  const change = item.body as RuleChange | undefined;
  if (!change?.rule) return null;
  const orphanUndone = change.action === "undone";
  const isUndone = Boolean(undone || storeUndone || orphanUndone);
  const scope = ruleScopeLabel(change.applies_to);
  const undo = async () => {
    setBusy(true);
    try {
      await runUndoRule(item.id);
    } catch (error) {
      toast(errorText(error), "error");
    } finally {
      setBusy(false);
    }
  };
  return (
    <div
      data-testid="rule-line"
      data-receipt-kind="rule"
      data-receipt-undone={isUndone ? "true" : undefined}
      className={cx("w-full min-w-0 max-w-[680px] text-left transition-opacity duration-(--dur-state)", isUndone && "opacity-55")}
    >
      <div className="flex min-h-5 items-center gap-2">
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <Icon name="shieldCheck" size={13} className="shrink-0 text-ink-3" />
          <span className="flex min-w-0 items-baseline gap-1.5">
            <span className="shrink-0 text-label font-medium text-ink-2">{ruleActionLabel(change.action)}</span>
            <span className="min-w-0 truncate text-label text-ink-3">· {scope}</span>
          </span>
        </span>
        {!orphanUndone && (
          <span className="ml-auto shrink-0 pl-3">
            <UndoAction undone={isUndone} busy={busy} onUndo={() => void undo()} />
          </span>
        )}
      </div>
      <div className="mt-0.5 pl-0 sm:pl-[21px]">
        <p className={cx("text-meta leading-[1.55] text-ink-2 [overflow-wrap:anywhere]", isUndone && "text-ink-3 line-through decoration-ink-3/60")}>
          {change.rule}
        </p>
        {!orphanUndone && change.old?.map((old) => (
          <p key={old} className="mt-0.5 text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
            {t("knowledge-settings.line_replaces", { old })}
          </p>
        ))}
      </div>
    </div>
  );
}

function SingleMemoryReceipt({ item }: { item: FeedItem }) {
  const change = item.body as MemoryChange | undefined;
  const content = change ? memoryBodyText(change) : null;
  if (!change || !content) return null;
  const category = memoryCategoryLabel(change);
  const pageRef = safePageRef(change.page);
  return (
    <div data-testid="memory-line" data-receipt-kind="memory" className="w-full min-w-0 max-w-[680px] text-left">
      <div className="flex min-h-5 items-center gap-2">
        <span className="flex min-w-0 flex-1 items-center gap-2">
          <Icon name="book" size={13} className="shrink-0 text-ink-3" />
          <span className="flex min-w-0 items-baseline gap-1.5">
            <span className="shrink-0 text-label font-medium text-ink-2">{memoryActionLabel(change.action)}</span>
            {category && <span className="min-w-0 truncate text-label text-ink-3">· {category}</span>}
          </span>
        </span>
        {pageRef && (
          <span className="ml-auto shrink-0 pl-3">
            <ViewMemoryAction onView={() => openKnowledgePage(pageRef, change.title, category)} />
          </span>
        )}
      </div>
      <div className="mt-0.5 pl-0 sm:pl-[21px]">
        <p className="text-meta leading-[1.55] text-ink-2 [overflow-wrap:anywhere]">
          {content.lead && <><span className="font-medium">{content.lead}</span> · </>}
          {content.body}
        </p>
      </div>
    </div>
  );
}

/** L1 collapsible batch receipt for >=2 contiguous rule changes or >=2 contiguous memory writes. */
export function MemoryRuleGroup({ receiptKind, items }: { receiptKind: "rule" | "memory"; items: readonly ReceiptFeedEntry[] }) {
  const first = items[0]?.item;
  const groupKey = first ? `receipt-group:${receiptKind}:${first.id}` : `receipt-group:${receiptKind}`;
  const [open, setOpen] = useExpanded(groupKey);
  const [busyId, setBusyId] = useState<string | null>(null);
  const conversation = first?.conversation ?? "";
  const feedItems = useFeed((s) => (receiptKind === "rule" && conversation ? s.feeds[conversation] : undefined));
  const storeUndoneIds = useMemo(() => {
    const ids = new Set<string>();
    if (!feedItems) return ids;
    for (const other of feedItems) {
      if (other.kind === "rule" && other.ref) ids.add(other.ref);
    }
    return ids;
  }, [feedItems]);

  if (!items.length) return null;
  const isMemory = receiptKind === "memory";
  const heading = groupHeading(receiptKind, items);
  const breakdown = summarizeTags(
    isMemory
      ? items.flatMap((e) => {
        const cat = memoryCategoryLabel((e.item.body as MemoryChange | undefined) ?? {});
        return cat ? [cat] : [];
      })
      : items.map((e) => ruleScopeLabel((e.item.body as RuleChange | undefined)?.applies_to)),
  );

  const undo = async (lineId: string) => {
    setBusyId(lineId);
    try {
      await runUndoRule(lineId);
    } catch (error) {
      toast(errorText(error), "error");
    } finally {
      setBusyId((cur) => (cur === lineId ? null : cur));
    }
  };

  return (
    <div data-testid="rule-group" data-receipt-group={receiptKind} className="w-full min-w-0 max-w-[680px] text-left">
      <button
        type="button"
        aria-expanded={open}
        onClick={() => setOpen(!open)}
        data-receipt-group-toggle
        className="group -mx-2 flex min-h-8 max-w-[calc(100%+16px)] cursor-pointer items-center gap-2 rounded-control px-2 py-1 text-left select-none transition-colors duration-(--dur-touch) hover:bg-hover [@media(pointer:coarse)]:min-h-11"
      >
        <Icon name={isMemory ? "book" : "shieldCheck"} size={13} className="shrink-0 text-ink-3 transition-colors duration-(--dur-touch) group-hover:text-ink-2" />
        <span className="shrink-0 text-meta font-medium text-ink-2 transition-colors duration-(--dur-touch) group-hover:text-ink">{heading}</span>
        {breakdown && <span className="min-w-0 truncate text-label text-ink-3">· {breakdown}</span>}
        <Chevron open={open} from="down" size={13} className="shrink-0 text-ink-3 transition-colors duration-(--dur-touch) group-hover:text-ink" />
      </button>
      <Collapse open={open} lazy>
        <div
          data-receipt-rail
          className="mt-1 ml-[6px] flex flex-col gap-2.5 border-l border-tool-rail pt-1 pb-0.5 pl-3 sm:pl-[15px]"
        >
          {items.map(({ item, undone }) => {
            if (isMemory) {
              const change = (item.body as MemoryChange | undefined) ?? {};
              const content = memoryBodyText(change);
              if (!content) return null;
              const category = memoryCategoryLabel(change);
              const pageRef = safePageRef(change.page);
              return (
                <div
                  key={item.id}
                  data-receipt-row={item.id}
                  className="grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 sm:gap-x-4"
                >
                  <div className="min-w-0">
                    <p className="text-meta leading-[1.55] text-ink-2 [overflow-wrap:anywhere]">
                      {content.lead && <><span className="font-medium">{content.lead}</span> · </>}
                      {content.body}
                      {category && <span className="ml-1.5 text-label whitespace-nowrap text-ink-3">· {category}</span>}
                    </p>
                  </div>
                  <div className="shrink-0 text-right">
                    {pageRef && <ViewMemoryAction onView={() => openKnowledgePage(pageRef, change.title, category)} />}
                  </div>
                </div>
              );
            }
            const change = item.body as RuleChange | undefined;
            if (!change?.rule) return null;
            const itemUndone = Boolean(undone || storeUndoneIds.has(item.id) || change.action === "undone");
            const scope = ruleScopeLabel(change.applies_to);
            return (
              <div
                key={item.id}
                data-receipt-row={item.id}
                data-receipt-undone={itemUndone ? "true" : undefined}
                className={cx(
                  "grid grid-cols-[minmax(0,1fr)_auto] items-start gap-x-3 transition-opacity duration-(--dur-state) sm:gap-x-4",
                  itemUndone && "opacity-55",
                )}
              >
                <div className="min-w-0">
                  <p className={cx("text-meta leading-[1.55] text-ink-2 [overflow-wrap:anywhere]", itemUndone && "text-ink-3 line-through decoration-ink-3/60")}>
                    {change.rule}
                    <span className="ml-1.5 text-label whitespace-nowrap text-ink-3">· {scope}</span>
                  </p>
                  {change.action !== "undone" && change.old?.map((old) => (
                    <p key={old} className="mt-0.5 text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
                      {t("knowledge-settings.line_replaces", { old })}
                    </p>
                  ))}
                </div>
                <div className="shrink-0 text-right">
                  {change.action !== "undone" && (
                    <UndoAction undone={itemUndone} busy={busyId === item.id} onUndo={() => void undo(item.id)} />
                  )}
                </div>
              </div>
            );
          })}
          {!isMemory && (
            <div className="pt-0.5">
              <button
                type="button"
                data-manage-rules
                onClick={openRulesSettings}
                className="touch-hit -ml-1 inline-flex items-center gap-0.5 rounded-chip px-1 py-0.5 text-label text-accent-ink transition-colors duration-(--dur-touch) hover:underline"
              >
                <span>{t("knowledge-settings.receipt_manage_rules")}</span>
                <Icon name="chevronRight" size={11} className="shrink-0" />
              </button>
            </div>
          )}
        </div>
      </Collapse>
    </div>
  );
}

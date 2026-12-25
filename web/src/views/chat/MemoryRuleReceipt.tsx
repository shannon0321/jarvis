import { useMemo, useState, type ReactNode } from "react";
import { t } from "../../i18n";
import { errorText } from "../../lib/api";
import { useFeed, type FeedItem, type ReceiptFeedEntry } from "../../lib/feed";
import { changeKnowledgeRule } from "../../lib/knowledge-store";
import { openPanel } from "../../lib/panel";
import { navigate } from "../../lib/router";
import { settingsHref } from "../../lib/settings-href";
import { mediaMatches, PHONE } from "../../lib/viewport";
import { Collapse, cx, Spinner, toast } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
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

// A receipt's first line, and the thin rail that holds what it folds: the text under it starts where the line's words do.
const HEAD = "flex min-h-8 items-center gap-2 rounded-control px-2 py-1 text-left [@media(pointer:coarse)]:min-h-11";
const TOGGLE = cx(HEAD, "group cursor-pointer select-none transition-colors duration-(--dur-touch) hover:bg-hover");
const LABEL = "shrink-0 text-label font-medium text-ink-2 transition-colors duration-(--dur-touch) group-hover:text-ink";
const RAIL = "ml-[6px] border-l border-tool-rail pl-[14px]";
const BODY = "text-meta leading-[1.55] text-ink-2 [overflow-wrap:anywhere]";
const STRUCK = "line-through decoration-ink-3/60";
// a group row's action column has the text's own line box, so the two share a baseline
const ACTIONS = "shrink-0 text-right text-meta leading-[1.55]";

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

/** A receipt's first line: what folds it open, or only the line when nothing is folded away. What can be done with it stays
 *  at the far end, outside the toggle. `batch`: it is the line of a group. */
function Head({ mark, open, onToggle, batch, action, children }: { mark: IconName; open?: boolean; onToggle?: () => void; batch?: boolean; action?: ReactNode; children: ReactNode }) {
  const words = (
    <>
      <Icon name={mark} size={13} className="shrink-0 text-ink-3 transition-colors duration-(--dur-touch) group-hover:text-ink-2" />
      <span className="flex min-w-0 items-baseline gap-1.5">{children}</span>
      {onToggle && <Chevron open={open} from="down" size={13} className="text-ink-3 transition-colors duration-(--dur-touch) group-hover:text-ink" />}
    </>
  );
  return (
    <div className="flex items-center justify-between gap-2">
      {onToggle ? (
        <button
          type="button"
          aria-expanded={open}
          data-receipt-toggle={batch ? undefined : true}
          data-receipt-group-toggle={batch || undefined}
          onClick={onToggle}
          className={cx(TOGGLE, "-ml-2 min-w-0")}
        >
          {words}
        </button>
      ) : <div className={cx(HEAD, "-ml-2 min-w-0")}>{words}</div>}
      {action && <span className="flex shrink-0 pl-2">{action}</span>}
    </div>
  );
}

/** L1 frameless receipt for a single rule change or a single knowledge-page write. */
export function MemoryRuleReceipt({ item, undone }: { item: FeedItem; undone?: boolean }) {
  if (item.kind === "memory") return <SingleMemoryReceipt item={item} />;
  return <SingleRuleReceipt item={item} undone={undone} />;
}

function SingleRuleReceipt({ item, undone }: { item: FeedItem; undone?: boolean }) {
  const storeUndone = useFeed((s) =>
    !!s.feeds[item.conversation]?.some((other) => other.kind === "rule" && other.ref === item.id));
  const [busy, setBusy] = useState(false);
  // open from the start: a rule holds for every dispatch from now on, and it is short
  const [open, setOpen] = useExpanded(`receipt-single:${item.id}`, true);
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
      <Head
        mark="bookmark"
        open={open}
        onToggle={() => setOpen(!open)}
        action={!orphanUndone && <UndoAction undone={isUndone} busy={busy} onUndo={() => void undo()} />}
      >
        <span className={LABEL}>{ruleActionLabel(change.action)}</span>
        <span className="min-w-0 truncate text-label text-ink-3">· {scope}</span>
        {/* gives way first: the scope is whole for as long as the line has room for it */}
        {!open && <span data-receipt-preview className="min-w-0 shrink-[1000000] truncate text-label text-ink-3">· <span className={isUndone ? STRUCK : undefined}>{change.rule}</span></span>}
      </Head>
      <Collapse open={open}>
        <div data-receipt-rail className={cx("mt-0.5 py-0.5", RAIL)}>
          <p className={cx(BODY, isUndone && cx("text-ink-3", STRUCK))}>{change.rule}</p>
          {!orphanUndone && change.old?.map((old) => (
            <p key={old} className="mt-0.5 text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
              {t("knowledge-settings.line_replaces", { old })}
            </p>
          ))}
        </div>
      </Collapse>
    </div>
  );
}

function SingleMemoryReceipt({ item }: { item: FeedItem }) {
  // folded from the start: a page's summary runs to several lines, and the page itself is one press away
  const [open, setOpen] = useExpanded(`receipt-single:${item.id}`, false);
  const change = item.body as MemoryChange | undefined;
  const content = change ? memoryBodyText(change) : null;
  if (!change || !content) return null;
  const category = memoryCategoryLabel(change);
  const pageRef = safePageRef(change.page);
  const title = typeof change.title === "string" ? change.title.trim() : "";
  const summary = typeof change.summary === "string" ? change.summary.trim() : "";
  // with nothing beyond the title there is nothing to open, and no arrow that would do nothing
  const folds = !!summary && summary !== title;
  const titled = !(folds && open);
  return (
    <div data-testid="memory-line" data-receipt-kind="memory" className="w-full min-w-0 max-w-[680px] text-left">
      <Head
        mark="book"
        open={open}
        onToggle={folds ? () => setOpen(!open) : undefined}
        action={pageRef && <ViewMemoryAction onView={() => openKnowledgePage(pageRef, change.title, category)} />}
      >
        <span className={LABEL}>{memoryActionLabel(change.action)}</span>
        {titled && <span data-receipt-preview className="min-w-0 truncate text-label text-ink-2">· {title || content.body}</span>}
        {/* beside the title it keeps a short name whole and cuts a long one: shrinking with the title would cut the short one too.
            A phone gives the folded line to the title; the category is there once it opens */}
        {category && <span className={cx("truncate text-label text-ink-3", titled ? "max-w-[10em] shrink-0" : "min-w-0", folds && !open && "hidden sm:inline")}>· {category}</span>}
      </Head>
      {folds && (
        <Collapse open={open} lazy>
          <div data-receipt-rail className={cx("mt-0.5 py-0.5", RAIL)}>
            <p className={BODY}>
              {content.lead && <><span className="font-medium">{content.lead}</span> · </>}
              {content.body}
            </p>
          </div>
        </Collapse>
      )}
    </div>
  );
}

/** The quiet word after a row's text, its scope or its category. It moves to the next line whole, so that a long name
 *  cannot overflow the column. */
function Cue({ word, struck }: { word: string; struck?: boolean }) {
  // the word alone is struck (a line through the dot reads as a dash); the paragraph's line stops at an inline block
  return <>{" "}<span className="inline-block max-w-full text-label text-ink-3">· <span className={struck ? STRUCK : undefined}>{word}</span></span></>;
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
      <Head mark={isMemory ? "book" : "bookmark"} open={open} onToggle={() => setOpen(!open)} batch>
        <span className={LABEL}>{heading}</span>
        {breakdown && <span className="min-w-0 truncate text-label text-ink-3">· {breakdown}</span>}
      </Head>
      <Collapse open={open} lazy>
        <div data-receipt-rail className={cx("mt-1 flex flex-col gap-2.5 pt-1 pb-0.5", RAIL)}>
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
                    <p className={BODY}>
                      {content.lead && <><span className="font-medium">{content.lead}</span> · </>}
                      {content.body}
                      {category && <Cue word={category} />}
                    </p>
                  </div>
                  <div className={ACTIONS}>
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
                  <p className={cx(BODY, itemUndone && cx("text-ink-3", STRUCK))}>
                    {change.rule}
                    <Cue word={scope} struck={itemUndone} />
                  </p>
                  {change.action !== "undone" && change.old?.map((old) => (
                    <p key={old} className="mt-0.5 text-label leading-snug text-ink-3 [overflow-wrap:anywhere]">
                      {t("knowledge-settings.line_replaces", { old })}
                    </p>
                  ))}
                </div>
                <div className={ACTIONS}>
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

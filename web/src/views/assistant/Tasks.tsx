// The hub's lines in the assistant's conversation (answered, routed, the daily brief, a notice, a change of the owner's
// rules; receipts, reviews and reports are not drawn, #8237), and what a task is now for the lists that name one.
import { memo, Suspense } from "react";
import { t } from "../../i18n";
import { recordedAnswers } from "../../lib/decision-receipt";
import { assistantAnswered, dayLabel, feedNotice, field, getFeedState, sentByPersona, type FeedItem, type ReceiptFeedEntry } from "../../lib/feed";
import { lazyPage } from "../../lib/lazy-page";
import { useStore } from "../../lib/store";
import { Icon } from "../../ui/icons";
import { DecisionReceipt } from "../chat/DecisionReceipt";

const BriefCard = lazyPage(() => import("./Brief").then((m) => m.BriefCard));
const MemoryRuleReceipt = lazyPage(() => import("../chat/MemoryRuleReceipt").then((m) => m.MemoryRuleReceipt));
const MemoryRuleGroup = lazyPage(() => import("../chat/MemoryRuleReceipt").then((m) => m.MemoryRuleGroup));
// the page this browser kept of Main is drawn before the hub answers, and does not wait for a brief that is in it (lib/feed.ts)
if (Object.values(getFeedState().feeds).some((feed) => feed.some(({ kind }) => kind === "brief"))) void BriefCard.preload().catch(() => {});

// ── what a task is now ──

// ── the hub's lines ──

export const FeedLineView = memo(function FeedLineView({ item, undone }: { item: FeedItem; undone?: boolean }) {
  const title = useStore((s) => s.todos.find((todo) => todo.id === item.ref)?.title) ?? t("assistant-tasks.task_fallback");
  switch (item.kind) {
    case "answered": {
      const decisions = assistantAnswered(item) ? [] : recordedAnswers(item);
      return decisions.length > 0 && <DecisionReceipt decisions={decisions} passedOn={item.body?.went === "main"} />;
    }
    case "routed":
      if (sentByPersona(item)) return null;
      // what the user said straight to the task (its card's Message); interrupted: from a hub before #1542
      return (
        <div className="flex flex-col gap-2">
          <div className="flex flex-col items-end gap-1 pl-10">
            <span className="inline-flex items-center gap-1 text-label font-medium text-accent">
              <Icon name={item.body?.interrupted === true ? "stop" : "send"} size={11} />
              {item.body?.interrupted === true ? t("assistant-tasks.said_to_interrupting", { title }) : t("assistant-tasks.say_to", { title })}
            </span>
            <div className="rounded-[18px] bg-field px-3.5 py-2 text-card-title">{field(item, "text")}</div>
          </div>
        </div>
      );
    case "brief":
      return <Suspense fallback={null}><BriefCard item={item} /></Suspense>;
    case "rule":
    case "memory":
      return <Suspense fallback={null}><MemoryRuleReceipt item={item} undone={undone} /></Suspense>;
    case "notice": {
      // a line the hub wrote (#4305): small and centered, as the chat's own notices
      const text = feedNotice(item);
      return text ? (
        <p data-testid="feed-notice" className="px-6 text-center text-label text-ink-2 [overflow-wrap:anywhere]">
          {text}
        </p>
      ) : null;
    }
    default:
      return null;
  }
});

export const FeedGroupView = memo(function FeedGroupView({ receiptKind, items }: { receiptKind: "rule" | "memory"; items: readonly ReceiptFeedEntry[] }) {
  return <Suspense fallback={null}><MemoryRuleGroup receiptKind={receiptKind} items={items} /></Suspense>;
});

export function DayLine({ date }: { date: Date }) {
  return <div className="py-1 text-center text-label text-ink-3">{dayLabel(date)}</div>;
}

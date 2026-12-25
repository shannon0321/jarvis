import { displayLines, useFeed, type FeedItem } from "../../lib/feed";
import { workOperation } from "../../lib/work-operation";
import { WorkOperationRow } from "../chat/WorkOperationRow";
import { FeedGroupView, FeedLineView } from "./Tasks";

export function ProjectedFeed({ item, items }: { item: FeedItem; items?: never } | { items: FeedItem[]; item?: never }) {
  const plans = useFeed((s) => s.plans);
  return displayLines([], items ?? [item], undefined, undefined, plans).map((row) => {
    if (row.kind === "chat" && row.line.kind === "segment") return row.line.seg.steps.map((step) => {
      const operation = workOperation(step);
      return operation && <WorkOperationRow key={step.id} operation={operation} mid="box" />;
    });
    if (row.kind === "feed") return <FeedLineView key={row.id} item={row.item} undone={row.undone} />;
    if (row.kind === "rule_group") return <FeedGroupView key={row.id} receiptKind={row.receiptKind} items={row.items} />;
    return null;
  });
}

import type { FeedItem } from "./feed";
import { stepPosition, type ChatLine, type Step } from "./timeline-types";
import { feedTaskPlan, workReceipt } from "./work-actions";
import { confirmedDelivery } from "./work-receipt";

export { dispatchedTodoId, feedTaskPlan, processCardAction, sendAction, workToolFailed } from "./work-actions";

type ToolStep = Extract<Step, { kind: "tool" }>;
type ReceiptIndex = Map<string, Set<ToolStep>>;

function indexReceipt(index: ReceiptIndex, id: string, step: ToolStep) {
  const matches = index.get(id);
  if (matches) matches.add(step);
  else index.set(id, new Set([step]));
}

function mapTimeline(lines: ChatLine[], visit: (step: Step) => Step): ChatLine[] {
  return lines.map((line) => {
    if (line.kind === "supervision") {
      const children = mapTimeline(line.lines, visit);
      return children.some((child, i) => child !== line.lines[i]) ? { ...line, lines: children } : line;
    }
    if (line.kind !== "segment") return line;
    const steps = line.seg.steps.map(visit);
    return steps.some((step, i) => step !== line.seg.steps[i]) ? { ...line, seg: { ...line.seg, steps } } : line;
  });
}

/** Bind against all loaded exchanges so a delayed feed anchor cannot move a receipt to another call. */
export function bindWorkFeeds(lines: ChatLine[], feed: FeedItem[]) {
  const bound = new Set<string>();
  const work = feed.filter((item) => (item.kind === "plan" || item.kind === "task") && item.ref);
  if (!work.length) return { lines, bound };
  const plans: ReceiptIndex = new Map(), planTodos: ReceiptIndex = new Map(), assignments: ReceiptIndex = new Map();
  mapTimeline(lines, (step) => {
    if (step.kind !== "tool") return step;
    const receipt = workReceipt(step);
    if (receipt?.kind === "plan") {
      if (receipt.plan) indexReceipt(plans, receipt.plan, step);
      else for (const id of receipt.todos) indexReceipt(planTodos, id, step);
    }
    if (receipt?.kind === "send" && receipt.todoId) indexReceipt(assignments, receipt.todoId, step);
    return step;
  });

  const exact = new Map<ToolStep, FeedItem[]>();
  const legacy = new Map<ToolStep, FeedItem[]>();
  const overlays = new Map<ToolStep, FeedItem>();
  for (const item of work) {
    const ref = item.ref!;
    if (item.kind === "task") {
      // The send that dispatched the task and the task's card are one hand-off: drawn once, as the card with the Agent's
      // live state where the send was. A send whose delivery is in doubt keeps its own card, which says so.
      const sends = assignments.get(ref);
      if (sends?.size !== 1) continue;
      bound.add(item.id);
      const [step] = sends;
      const receipt = workReceipt(step);
      if (receipt?.kind === "send" && confirmedDelivery(receipt.delivery) && !overlays.has(step)) overlays.set(step, item);
      continue;
    }
    const direct = plans.get(ref);
    const matches = direct ?? new Set(feedTaskPlan(item)?.tasks.flatMap((task) =>
      task.todo_id ? [...(planTodos.get(task.todo_id) ?? [])] : []));
    if (matches.size !== 1) continue;
    const [step] = matches;
    const index = direct ? exact : legacy;
    const receipts = index.get(step);
    if (receipts) receipts.push(item);
    else index.set(step, [item]);
  }
  for (const [step, receipts] of [...exact, ...[...legacy].filter(([step]) => !exact.has(step))]) {
    if (receipts.length !== 1) continue;
    overlays.set(step, receipts[0]);
    bound.add(receipts[0].id);
  }
  return { bound, lines: overlays.size ? mapTimeline(lines, (step) => {
    if (step.kind !== "tool") return step;
    const workFeed = overlays.get(step);
    return workFeed ? { ...step, workFeed } : step;
  }) : lines };
}

export function insertWorkFeed(line: ChatLine, feed: FeedItem): ChatLine {
  if (line.kind === "supervision") {
    const index = line.lines.findLastIndex((child) => child.kind === "segment" &&
      (feed.after_seq === undefined
        ? Date.parse(child.seg.user?.ts ?? child.seg.start ?? "") <= Date.parse(feed.at)
        : (child.seg.user?.rawInput?.[0]?.seq ?? (child.seg.steps[0] ? stepPosition(child.seg.steps[0]).seq : 0)) <= feed.after_seq));
    if (index < 0) return line;
    const lines = line.lines.map((child, i) => i === index ? insertWorkFeed(child, feed) : child);
    return { ...line, lines };
  }
  if (line.kind !== "segment") return line;
  const { steps } = line.seg;
  const at = Date.parse(feed.at);
  const anchor = feed.after_seq;
  const index = steps.findLastIndex((step) => {
    const pos = stepPosition(step);
    return anchor === undefined ? !pos.ts || Date.parse(pos.ts) <= at : pos.seq <= anchor;
  });
  const seq = anchor ?? (index >= 0 ? stepPosition(steps[index]).seq : line.seg.user?.rawInput?.at(-1)?.seq ?? 0);
  const withFeed = [...steps.slice(0, index + 1), workFeedStep(feed, seq), ...steps.slice(index + 1)];
  return { ...line, seg: { ...line.seg, steps: withFeed } };
}

export function workFeedStep(feed: FeedItem, seq: number): Step {
  return { kind: "work_feed", id: `work-feed-${feed.id}`, seq, ts: feed.at, feed };
}

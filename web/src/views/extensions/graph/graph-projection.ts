import type { UIGraphNode } from "../../../lib/extension-ui";
import type { GraphLayout } from "../../../lib/graph-layout";

export interface GraphRow {
  node: UIGraphNode;
  parentTitle?: string;
  depth: number;
  hidden?: number;
  rich: boolean;
}

export type TimedNode = UIGraphNode & { started_at: number };

function needsAttention(node: UIGraphNode): boolean {
  return node.tone === "danger" || node.tone === "caution" || node.badge?.tone === "danger" || node.badge?.tone === "caution"
    || (node.started_at !== undefined && node.ended_at === undefined)
    || (node.progress !== undefined && node.progress > 0 && node.progress < 1);
}

/** The canvas, outline and timeline use the same visible nodes in reading order. */
export function projectGraph(nodes: readonly UIGraphNode[], slots: GraphLayout) {
  const nodesById = Object.fromEntries(nodes.map((node) => [node.id, node]));
  const parents = new Map<string, string>();
  for (const [from, to] of slots.edges) {
    if (!parents.has(to)) parents.set(to, nodesById[from].title);
  }
  const byId = new Map<string, GraphRow>();
  const timed: TimedNode[] = [];
  let attentionId: string | undefined;
  const rows = slots.order.map((id): GraphRow => {
    const node = nodesById[id];
    const row = {
      node,
      parentTitle: parents.get(id),
      depth: slots.depth[id] ?? 0,
      hidden: Object.hasOwn(slots.folds, id) ? slots.folds[id] : undefined,
      rich: Boolean(node.facts?.length || node.detail || node.links?.length),
    };
    byId.set(id, row);
    if (hasStart(node)) timed.push(node);
    if (attentionId === undefined && needsAttention(node)) attentionId = id;
    return row;
  });
  return { rows, byId, timed, attentionId };
}

function hasStart(node: UIGraphNode): node is TimedNode {
  return node.started_at !== undefined;
}

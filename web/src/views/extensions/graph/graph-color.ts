import { toneOf, type UIGraphNode } from "../../../lib/extension-ui";
import { hue } from "../../../lib/extension-ui-v6";

/** A node's tone (a role color) as one of the named hues the web's `--hue-*` colors are. */
const TONE_HUE: Record<string, string> = { positive: "green", caution: "orange", danger: "red" };
export const nodeColor = (n: UIGraphNode): string | undefined => (n.color ? hue(n.color) : n.tone ? hue(TONE_HUE[toneOf(n.tone)]) : undefined);

export function timelineColor(node: UIGraphNode): string | undefined {
  return nodeColor(node) ?? (node.badge?.color ? hue(node.badge.color) : node.badge?.tone ? hue(TONE_HUE[toneOf(node.badge.tone)]) : "var(--accent)");
}

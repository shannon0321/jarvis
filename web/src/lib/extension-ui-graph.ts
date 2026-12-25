// UI version 10: the graph's wire nodes are projected onto the visible topology.
import { type UIAction, type UITone } from "./extension-ui-model";
import { colorOf, type UIColor } from "./extension-ui-v6";
import { readTone } from "./extension-ui-appearance";
import { isObject, readAction } from "./extension-ui-read";
import { array, finite, readFact, text } from "./extension-ui-fields";

interface UIFact {
  label?: string;
  value: string;
  icon?: string;
}

interface UIGraphNodeLink {
  title: string;
  url: string;
}

export interface UIGraphNode {
  id: string;
  title: string;
  subtitle?: string;
  badge?: { text: string; tone?: UITone; color?: UIColor };
  tone?: UITone;
  color?: UIColor;
  icon?: string;
  progress?: number;
  group?: string;
  action?: UIAction;
  started_at?: number;
  ended_at?: number;
  facts?: UIFact[];
  detail?: string;
  links?: UIGraphNodeLink[];
}

interface UIGraph {
  nodes?: UIGraphNode[];
  edges?: { from: string; to: string }[];
  folded?: string[];
  layout?: "tree" | "layered";
  direction?: "right" | "down";
  selected?: string;
}

/** Only credential-free HTTPS links open from a node's inspector. */
export function isGraphLink(url?: string): boolean {
  if (!url) return false;
  try {
    const parsed = new URL(url);
    return parsed.protocol === "https:" && parsed.hostname !== "" && parsed.username === "" && parsed.password === "";
  } catch {
    return false;
  }
}

// Character bounds count Unicode code points, matching the Hub's rune counts.
const runeLength = (value: string) => Array.from(value).length;

function readFacts(raw: unknown): UIFact[] | undefined {
  if (!array(raw)) return undefined;
  const facts: UIFact[] = [];
  for (const entry of raw) {
    const fact = readFact(entry);
    if (!fact?.value || runeLength(fact.value) > 2000) continue;
    if (fact.label !== undefined && runeLength(fact.label) > 200) delete fact.label;
    facts.push(fact);
    if (facts.length === 8) break;
  }
  return facts.length ? facts : undefined;
}

function readLinks(raw: unknown): UIGraphNodeLink[] | undefined {
  if (!array(raw)) return undefined;
  const links: UIGraphNodeLink[] = [];
  for (const entry of raw) {
    if (!isObject(entry) || typeof entry.title !== "string" || !entry.title || runeLength(entry.title) > 80) continue;
    if (typeof entry.url !== "string" || runeLength(entry.url) > 2000 || !isGraphLink(entry.url)) continue;
    links.push({ title: entry.title, url: entry.url });
    if (links.length === 8) break;
  }
  return links.length ? links : undefined;
}

function readNode(raw: Record<string, unknown>, id: string, title: string): UIGraphNode {
  const node: UIGraphNode = { id, title };
  if (isObject(raw.badge) && typeof raw.badge.text === "string" && raw.badge.text) {
    const color = colorOf(text(raw.badge.color));
    const tone = typeof raw.badge.tone === "string" ? readTone(raw.badge.tone) ?? "neutral" : undefined;
    node.badge = { text: raw.badge.text, ...(tone ? { tone } : {}), ...(color ? { color } : {}) };
  }
  const tone = readTone(raw.tone);
  if (tone) node.tone = tone;
  const color = colorOf(text(raw.color));
  if (color) node.color = color;
  if (typeof raw.subtitle === "string") node.subtitle = raw.subtitle;
  if (typeof raw.icon === "string") node.icon = raw.icon;
  const progress = finite(raw.progress);
  if (progress !== undefined) node.progress = progress;
  if (typeof raw.group === "string" && raw.group) node.group = raw.group;
  const start = finite(raw.started_at);
  const end = finite(raw.ended_at);
  if (start !== undefined && start >= 0) node.started_at = start;
  if (end !== undefined && end >= (node.started_at ?? 0)) node.ended_at = end;
  const facts = readFacts(raw.facts);
  if (facts) node.facts = facts;
  if (typeof raw.detail === "string" && raw.detail) node.detail = Array.from(raw.detail).slice(0, 2000).join("");
  const links = readLinks(raw.links);
  if (links) node.links = links;
  const action = readAction(raw.action);
  if (action) node.action = action;
  return node;
}

/** An edge, selection or fold survives only while its node survives. */
export function readGraph(raw: Record<string, unknown>): UIGraph | undefined {
  if (!array(raw.nodes)) return undefined;
  const byId = new Map<string, UIGraphNode>();
  let drawable = false;
  for (const n of raw.nodes) {
    if (!isObject(n) || typeof n.id !== "string" || typeof n.title !== "string" || !n.title) continue;
    drawable = true;
    if (n.id) byId.set(n.id, readNode(n, n.id, n.title));
  }
  // An empty id used to leave the graph in the view without any renderable nodes.
  if (!byId.size) return drawable ? {} : undefined;
  const edges: NonNullable<UIGraph["edges"]> = [];
  const targets = new Map<string, Set<string>>();
  for (const e of array(raw.edges) ? raw.edges : []) {
    if (!isObject(e) || typeof e.from !== "string" || typeof e.to !== "string") continue;
    if (e.from === e.to || !byId.has(e.from) || !byId.has(e.to)) continue;
    let seen = targets.get(e.from);
    if (!seen) targets.set(e.from, seen = new Set());
    if (seen.has(e.to)) continue;
    seen.add(e.to);
    edges.push({ from: e.from, to: e.to });
  }
  const out: UIGraph = { nodes: [...byId.values()], edges };
  if (raw.layout === "tree" || raw.layout === "layered") out.layout = raw.layout;
  if (raw.direction === "right" || raw.direction === "down") out.direction = raw.direction;
  if (typeof raw.selected === "string" && byId.has(raw.selected)) out.selected = raw.selected;
  if (array(raw.folded)) out.folded = raw.folded.filter((f): f is string => typeof f === "string" && byId.has(f));
  return out;
}

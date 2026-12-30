const ATTR_RE = /(?:^|\s)([\w-]+)="([^"]*)"/g;

const NAMED_ENTITIES: Record<string, string> = { quot: '"', apos: "'", lt: "<", gt: ">", amp: "&" };

/** One pass, so an escaped entity stays itself; numeric ones too (Go's html.EscapeString writes `&#34;` and `&#39;`). */
function unescapeAttr(s: string) {
  return s.replace(/&(quot|apos|lt|gt|amp|#\d+|#[xX][0-9a-fA-F]+);/g, (m, e: string) => {
    if (e[0] !== "#") return NAMED_ENTITIES[e];
    const code = e[1] === "x" || e[1] === "X" ? parseInt(e.slice(2), 16) : Number(e.slice(1));
    return code > 0 && code <= 0x10ffff ? String.fromCodePoint(code) : m;
  });
}

/** A tag's `name="value"` attributes, unescaped. */
export function tagAttrs(attrs: string): Record<string, string> {
  const a: Record<string, string> = {};
  for (const m of attrs.matchAll(ATTR_RE)) a[m[1]] = unescapeAttr(m[2]);
  return a;
}

/** The hub's mid-turn interject note (server/internal/prompts/assistant/interject.md): instructions for the model
 *  inside `<persona-context kind="context" title="Interjection">`, never a quote the owner picked, so it never renders as one.
 *  The title is pinned by server/internal/node/assistant_interject_test.go. */
const INTERJECT_TITLES = ["Interjection", "插话"]; // i18n-ignore: canonical hub prompt title, and the Chinese one before it

/** Pure internal system context blocks injected by Persona for the model (compaction recovery checkpoints, interjections,
 *  segment continuity notes, and internal model instructions): never owner-picked attachments, never rendered as quote chips. */
const HIDDEN_SYSTEM_TITLES = new Set([
  "Compaction recovery", "压缩恢复块", // i18n-ignore: canonical model-context titles
  ...INTERJECT_TITLES,
  "Conversation continuity", "接续对话", // i18n-ignore: canonical model-context titles
]);

const HIDDEN_SYSTEM_KINDS = new Set([
  "skill-instructions",
  "file-instructions",
  "about-me",
  "supervision-policy",
  "gated-cli",
  "supervision-digest",
  "conversation-role",
  "room-audience",
  "ui-action",
  // the hub's "[Tasks Watch] stalled=N (…)" line ahead of Main's turns while tasks are stalled (contexts.go hiddenSystemKinds)
  "tasks-watch",
]);

/** A persona-context block injected purely for the model rather than picked by the user or forwarded from a channel. */
export function isHiddenSystemContext(attrs: { kind?: string; title?: string; checkpoint?: string }): boolean {
  if (attrs.checkpoint?.trim()) return true;
  if (attrs.kind && HIDDEN_SYSTEM_KINDS.has(attrs.kind)) return true;
  return (attrs.kind ?? "context") === "context" && HIDDEN_SYSTEM_TITLES.has(attrs.title ?? "");
}

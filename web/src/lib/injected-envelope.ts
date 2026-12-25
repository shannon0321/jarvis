import { LEAD_CONTEXT_RE as LEAD_CONTEXT } from "./compatibility";
import type { PersonaEnvelope } from "./envelope-wire";
import { id, list, record, shape, string } from "./wire-guards";

const ENVELOPE_START = "<persona-envelope>";
const ENVELOPE_END = "</persona-envelope>";
const envelopeStrings = ["level", "from_session", "title", "machine", "state"] as const;
const goEscapes: Record<string, string> = {
  "<": "\\u003c", ">": "\\u003e", "&": "\\u0026", "\u2028": "\\u2028", "\u2029": "\\u2029",
};

// Go's JSON encoder escapes HTML and sorts map keys by UTF-8 bytes, including numeric keys.
const envelopeString = (text: string) => JSON.stringify(text.replace(/[\uD800-\uDFFF]/gu, "\uFFFD")).replace(/[<>&\u2028\u2029]/gu, (c) => goEscapes[c]);
function compareCodePoints(a: string, b: string): number {
  const left = Array.from(a, (c) => c.codePointAt(0)!);
  const right = Array.from(b, (c) => c.codePointAt(0)!);
  for (let i = 0; i < Math.min(left.length, right.length); i++) {
    if (left[i] !== right[i]) return left[i] - right[i];
  }
  return left.length - right.length;
}

export function formatPersonaEnvelope(meta: PersonaEnvelope, body: string): string {
  const fields = [
    `"v":${meta.v}`, `"id":${envelopeString(meta.id)}`,
    `"channel":${envelopeString(meta.channel)}`, `"kind":${envelopeString(meta.kind)}`,
  ];
  if (meta.level) fields.push(`"level":${envelopeString(meta.level)}`);
  if (meta.todo_ids?.length) fields.push(`"todo_ids":[${meta.todo_ids.map(envelopeString).join(",")}]`);
  for (const key of envelopeStrings.slice(1)) {
    if (meta[key]) fields.push(`"${key}":${envelopeString(meta[key])}`);
  }
  const args = meta.args;
  if (args && Object.keys(args).length) {
    const pairs = Object.keys(args).sort(compareCodePoints).map((key) => `${envelopeString(key)}:${envelopeString(args[key])}`);
    fields.push(`"args":{${pairs.join(",")}}`);
  }
  return `${ENVELOPE_START}{${fields.join(",")}}${ENVELOPE_END}\n${body}`;
}

const envelopeShape = shape<PersonaEnvelope>({
  v: (value): value is number => value === 1,
  id,
  channel: id,
  kind: id,
}, {
  level: string,
  todo_ids: list(string),
  from_session: string,
  title: string,
  machine: string,
  state: string,
  args: (value): value is Record<string, string> => record(value) && Object.values(value).every(string),
});

/** The envelope version and byte form must match what the Go renderer writes. */
export function parsePersonaEnvelope(text: string): { meta: PersonaEnvelope; body: string } | null {
  if (!text.startsWith(ENVELOPE_START)) return null;
  const split = text.indexOf("\n");
  if (split < 0) return null;
  const head = text.slice(0, split);
  const body = text.slice(split + 1);
  if (!head.endsWith(ENVELOPE_END) || !body.trim()) return null;
  let value: unknown;
  try {
    value = JSON.parse(head.slice(ENVELOPE_START.length, -ENVELOPE_END.length));
  } catch {
    return null;
  }
  return envelopeShape(value) && formatPersonaEnvelope(value, body) === text ? { meta: value, body } : null;
}

/** Strip leading `<persona-context>` blocks before inspecting canonical envelope or injected headers. */
export function stripLeadingContexts(raw: string): string {
  let rest = raw;
  for (let match = LEAD_CONTEXT.exec(rest); match; match = LEAD_CONTEXT.exec(rest)) rest = rest.slice(match[0].length);
  return rest;
}

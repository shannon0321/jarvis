// Decode the older text, gateway and terminal formats when their tool cards are opened.
import { isRecord, personaToolAddress, terminalPersonaCalls } from "./persona-tool-address";
import type { Item } from "./types";

export function extractBalancedJsonObjects(text: string): Record<string, unknown>[] {
  const out: Record<string, unknown>[] = [];
  let from = text.indexOf("{");
  while (from >= 0 && from < text.length) {
    let depth = 0;
    let inString = false;
    let escape = false;
    let end = -1;
    for (let i = from; i < text.length; i++) {
      const ch = text[i];
      if (inString) {
        if (escape) escape = false;
        else if (ch === "\\") escape = true;
        else if (ch === '"') inString = false;
        continue;
      }
      if (ch === '"') {
        inString = true;
      } else if (ch === "{") {
        depth++;
      } else if (ch === "}") {
        depth--;
        if (depth === 0) {
          end = i;
          break;
        }
      }
    }
    if (end > from) {
      try {
        const parsed: unknown = JSON.parse(text.slice(from, end + 1));
        if (isRecord(parsed)) {
          out.push(parsed);
          from = text.indexOf("{", end + 1);
          continue;
        }
      } catch {
        // If outer braces were non-JSON wrapper braces, keep scanning inside from + 1.
      }
    }
    from = text.indexOf("{", from + 1);
  }
  return out;
}

const A2A_RESULT_KEYS = ["session_id", "machine_id", "input_id", "delivery", "title", "launcher", "note"] as const;

export function parseEmbeddedJsonObject(raw: string): Record<string, unknown> | null {
  const trimmed = raw.trim();
  if (!trimmed) return null;
  try {
    const direct: unknown = JSON.parse(trimmed);
    if (isRecord(direct)) return direct;
  } catch {
    // Fall through to balanced / outer-brace extraction.
  }
  const balanced = extractBalancedJsonObjects(trimmed);
  if (balanced.length > 0) {
    return balanced.find((obj) => A2A_RESULT_KEYS.some((k) => k in obj)) ?? balanced[0];
  }
  const first = trimmed.indexOf("{");
  const last = trimmed.lastIndexOf("}");
  if (first >= 0 && last > first) {
    try {
      const sliced: unknown = JSON.parse(trimmed.slice(first, last + 1));
      if (isRecord(sliced)) return sliced;
    } catch {
      return null;
    }
  }
  return null;
}

/** Reads one shell word from `src` starting at `pos`, handling single/double/ANSI-C quotes and backslash escapes so
 *  embedded `;`, `&`, `|`, spaces or newlines inside quotes never truncate the JSON payload. */
function readShellWord(src: string, startPos: number): { value: string; next: number } | null {
  let i = startPos;
  while (i < src.length && (src[i] === " " || src[i] === "\t")) i++;
  if (i >= src.length || src[i] === "\n" || src[i] === "\r" || ";|&<>".includes(src[i])) return null;

  let out = "";
  let consumed = false;
  while (i < src.length) {
    const ch = src[i];
    if (ch === " " || ch === "\t" || ch === "\n" || ch === "\r" || ";|&<>".includes(ch)) break;
    consumed = true;
    if (ch === "$" && src[i + 1] === "'") {
      i += 2;
      while (i < src.length && src[i] !== "'") {
        if (src[i] === "\\" && i + 1 < src.length) {
          const esc = src[i + 1];
          out += esc === "n" ? "\n" : esc === "r" ? "\r" : esc === "t" ? "\t" : esc;
          i += 2;
        } else {
          out += src[i++];
        }
      }
      if (i < src.length && src[i] === "'") i++;
    } else if (ch === "'") {
      i++;
      const end = src.indexOf("'", i);
      if (end < 0) {
        out += src.slice(i);
        i = src.length;
      } else {
        out += src.slice(i, end);
        i = end + 1;
      }
    } else if (ch === '"') {
      i++;
      while (i < src.length && src[i] !== '"') {
        if (src[i] === "\\" && i + 1 < src.length) {
          const next = src[i + 1];
          if (next === "\n") {
            i += 2;
          } else if ('"\\$`'.includes(next)) {
            out += next;
            i += 2;
          } else {
            out += "\\" + next;
            i += 2;
          }
        } else {
          out += src[i++];
        }
      }
      if (i < src.length && src[i] === '"') i++;
    } else if (ch === "\\" && i + 1 < src.length) {
      if (src[i + 1] === "\n") i += 2;
      else {
        out += src[i + 1];
        i += 2;
      }
    } else {
      out += src[i++];
    }
  }
  return consumed ? { value: out, next: i } : null;
}

const HEREDOC_RE = /<<(-?)\s*(?:'([^'\r\n]+)'|"([^"\r\n]+)"|\\?([A-Za-z0-9_.-]+))/;

function extractHeredocJson(afterTool: string): Record<string, unknown> | null {
  const nl = afterTool.indexOf("\n");
  if (nl < 0) return null;
  const lineRest = afterTool.slice(0, nl);
  const m = HEREDOC_RE.exec(lineRest);
  if (!m) return null;
  const stripTabs = m[1] === "-";
  const delim = m[2] ?? m[3] ?? m[4] ?? "";
  if (!delim) return null;
  const lines = afterTool.slice(nl + 1).split(/\r?\n/);
  const bodyLines: string[] = [];
  for (const line of lines) {
    const check = stripTabs ? line.replace(/^\t+/, "") : line;
    if (check === delim || check.trim() === delim) break;
    bodyLines.push(stripTabs ? check : line);
  }
  return parseEmbeddedJsonObject(bodyLines.join("\n"));
}

function parseTerminalArgsAfter(afterTool: string): Record<string, unknown> | null {
  const heredoc = extractHeredocJson(afterTool);
  if (heredoc) return heredoc;

  // Walk shell words on the invocation, skipping optional `--` or `-` flags before the JSON argument.
  let pos = 0;
  for (let step = 0; step < 4; step++) {
    const word = readShellWord(afterTool, pos);
    if (!word) break;
    pos = word.next;
    if (word.value === "--" || word.value === "-") continue;
    const parsed = parseEmbeddedJsonObject(word.value);
    if (parsed) return parsed;
  }

  // Fallback for unquoted JSON or redirected/piped JSON payloads: scan balanced `{...}` objects.
  const lineEnd = afterTool.indexOf("\n");
  const scope = lineEnd >= 0 ? afterTool.slice(0, lineEnd) : afterTool;
  const balanced = extractBalancedJsonObjects(scope);
  if (balanced.length > 0) return balanced[0];
  return parseEmbeddedJsonObject(afterTool);
}

export function personaToolCall(use: Item, names: ReadonlySet<string>) {
  const { name, args } = personaToolAddress(use);
  if (names.has(name)) {
    if (isRecord(args)) return { name, args };
    const parsed = typeof args === "string" ? parseEmbeddedJsonObject(args) : null;
    if (parsed) return { name, args: parsed };
  }

  for (const call of terminalPersonaCalls(use)) {
    if (!names.has(call.name)) continue;
    const parsed = parseTerminalArgsAfter(call.after);
    if (parsed) return { name: call.name, args: parsed };
  }
  return null;
}

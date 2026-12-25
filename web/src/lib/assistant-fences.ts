// The assistant's card fences in a reply's text, by the same rules as the hub (sdk/go/wire/assistantblocks.go, the
// shared vectors in schema/extension/examples/assistant-text/fences.json): standalone CommonMark fences only (backticks
// or tildes, a longer outer fence, any case of the language, LF / CRLF / CR), an example inside another code block does
// not count, a block that does not read still takes its number, and one never closed shows its fallback only.
// Dependency-free: the transcript reducers (chat-lines.ts) read it without the card checks of assistant-blocks.ts.

export interface AssistantBlock {
  /** The n-th persona-view block of the text, from 0; -1 for a persona-card block (not numbered). */
  index: number;
  start: number;
  end: number;
  language: string;
  raw: string;
  complete: boolean;
}

function fence(line: string): { char: string; n: number; info: string } | null {
  line = line.replace(/\n$/, "").replace(/\r$/, "");
  const spaces = line.length - line.replace(/^ +/, "").length;
  if (spaces > 3) return null;
  line = line.slice(spaces);
  if (line.length < 3 || (line[0] !== "`" && line[0] !== "~")) return null;
  const char = line[0];
  let n = 0;
  while (n < line.length && line[n] === char) n++;
  if (n < 3) return null;
  let info = line.slice(n).trim();
  if (char === "`" && info.includes("`")) return null;
  const first = info.split(/\s+/).filter(Boolean)[0];
  if (first) info = first;
  return { char, n, info: info.toLowerCase() };
}

/** The persona-view and persona-card blocks of a text, in order (AssistantViewBlocks). */
export function assistantBlocks(text: string): AssistantBlock[] {
  const out: AssistantBlock[] = [];
  let char = "";
  let length = 0;
  let start = 0;
  let content = 0;
  let index = 0;
  let language = "";
  let position = 0;
  const card = (l: string) => l === "persona-view" || l === "persona-card";
  while (position < text.length) {
    let end = text.length;
    const m = /[\r\n]/.exec(text.slice(position));
    if (m) {
      end = position + m.index + 1;
      if (text[end - 1] === "\r" && end < text.length && text[end] === "\n") end++;
    }
    const line = text.slice(position, end);
    const f = fence(line);
    if (!char) {
      if (f) [char, length, language, start, content] = [f.char, f.n, f.info, position, position + line.length];
    } else if (f && f.char === char && f.n >= length && f.info === "") {
      if (card(language)) {
        const ordinal = language === "persona-view" ? index++ : -1;
        out.push({ index: ordinal, start, end: position + line.length, language, raw: text.slice(content, position), complete: true });
      }
      char = "";
    }
    position += line.length;
  }
  if (char && card(language)) out.push({ index: language === "persona-view" ? index : -1, start, end: text.length, language, raw: text.slice(content), complete: false });
  return out;
}

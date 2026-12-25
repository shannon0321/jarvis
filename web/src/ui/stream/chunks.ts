// Streaming Markdown in chunks (ported from cindy's streamingMarkdownChunks): the text is cut at top-level blank lines,
// so the chunks before the last are sealed and keep their parse and DOM (React.memo); only the growing last one is
// parsed again at each update.

export interface Chunk {
  /** Where it starts in the text: its React key and its fade state's key. */
  start: number;
  content: string;
}

interface StreamList {
  /** Ordered lists keep their first written number, including zero. */
  orderedStart?: number;
  parts: Chunk[];
}

const LIST_LINES_PER_PART = 12;
const SIMPLE_ITEM = /^([-+*]|(\d{1,9})([.)]))(?: ([^\s].*)?)?\r?$/;
const NESTED_BLOCK = /^(?:[-+*](?:\s|$)|\d{1,9}[.)](?:\s|$)|[#><]|\x60{3}|~{3}|\[(?: |x|X)\](?:\s|$)|\[[^\]]+\]:)/;

/** A tight list of one-line items can seal a group of items at a time. The renderer puts them in one native list. */
export function streamList(chunk: Chunk): StreamList | undefined {
  const lines = chunk.content.split("\n");
  while (lines.length && !lines.at(-1)?.trim()) lines.pop();
  if (!lines.length) return;
  let style: string | undefined;
  let orderedStart: number | undefined;
  let offset = 0;
  let part = 0;
  const parts: Chunk[] = [];
  for (let n = 0; n < lines.length; n++) {
    const line = lines[n];
    const item = SIMPLE_ITEM.exec(line);
    if (!item || (!item[4] && n !== lines.length - 1) || NESTED_BLOCK.test(item[4] ?? "")) return;
    const marker = item[3] ?? item[1];
    if (style !== undefined && marker !== style) return;
    if (n === 0 && item[2] !== undefined) orderedStart = Number(item[2]);
    style = marker;
    if (n > 0 && n % LIST_LINES_PER_PART === 0) {
      parts.push({ start: chunk.start + part, content: chunk.content.slice(part, offset) });
      part = offset;
    }
    offset += line.length + 1;
  }
  parts.push({ start: chunk.start + part, content: chunk.content.slice(part) });
  return { orderedStart, parts };
}

export interface Fence {
  marker: string;
  length: number;
}

// A line that continues the block above it: indented, a list item (also one with no text yet, a "2." or "-" alone on
// its line, which is still the list's next item) or a quote.
const listItem = /^(?:[-+*]|\d{1,9}[.)])(?:[\t ]|$)/;
const continues = (line: string) => /^[\t ]/.test(line) || listItem.test(line) || line.startsWith(">");
const heading = /^#{1,6}(?:[\t ]|$)/;

// The growing last line may still become a list item (a "2" before its "."): no cut before it until it says (#1966).
const mayContinue = (line: string) => /^(?:[-+*]|\d{1,9}[.)]?)$/.test(line);

/** A code fence line (``` or ~~~, up to 3 spaces in): its character, length and what follows it. */
export function fenceRun(line: string): { marker: string; length: number; rest: string } | null {
  const m = /^ {0,3}(`{3,}|~{3,})(.*)$/.exec(line);
  return m ? { marker: m[1][0], length: m[1].length, rest: m[2] } : null;
}

/** Whether a fence line closes the open fence `f`. */
export const closes = (f: Fence, run: { marker: string; length: number; rest: string }) => run.marker === f.marker && run.length >= f.length && !run.rest.trim();

/**
 * Text whose parts depend on each other across blocks stays one chunk: reference definitions ([x]: url, used above
 * them), HTML blocks. (cindy also keeps several headings together for their ids; headings here have none.)
 */
const wholeDocument = /^ {0,3}(?:\[(?:\\[^\r\n]|[^\]\\\r\n])+\]:|<(?:!--|\?|!\[CDATA\[|![A-Za-z]|\/?[A-Za-z][A-Za-z0-9-]*(?:[\t />]|$)))/;

/**
 * The sealed top-level blocks and the growing tail. A cut is a blank line outside code fences and $$ blocks whose next
 * non-blank line starts a new top-level block (not an indented, list or quote continuation).
 */
export function splitChunks(md: string): Chunk[] {
  if (!md.includes("\n\n") && !md.includes("\r\n\r\n")) return [{ start: 0, content: md }];
  const cuts: number[] = [];
  let pending: number | null = null;
  let afterHeading = false;
  let fence: Fence | null = null;
  let math = false;
  for (let start = 0; start <= md.length; ) {
    const nl = md.indexOf("\n", start);
    const end = nl < 0 ? md.length : nl;
    const line = md.slice(start, end).replace(/\r$/, "");
    const blank = !line.trim();
    if (pending !== null && !blank) {
      // A root ATX heading cannot belong to the list below it. Sealing it gives that list its own streaming chunk.
      const startsBlock = (afterHeading && listItem.test(line)) || !continues(line);
      if (startsBlock && !(nl < 0 && mayContinue(line))) cuts.push(pending);
      pending = null;
    }
    const run = fenceRun(line);
    if (run) fence = !fence ? run : closes(fence, run) ? null : fence;
    // (one still open is \$\$ here: normalizeMath escapes a $$ until its closing one is written)
    else if (!fence && /^ {0,3}(?:\$\$|\\\$\\\$)[\t ]*$/.test(line)) math = !math;
    // a \[ … \] block still being written: normalizeMath makes it $$ … $$ only once its \] is there
    else if (!fence && /^ {0,3}\\\[[\t ]*$/.test(line)) math = true;
    else if (!fence && /^ {0,3}\\\][\t ]*$/.test(line)) math = false;
    else if (!fence && wholeDocument.test(line)) return [{ start: 0, content: md }];
    if (blank) {
      if (!fence && !math && nl >= 0) pending = nl + 1;
    } else {
      afterHeading = heading.test(line);
    }
    if (nl < 0) break;
    start = nl + 1;
  }
  if (!cuts.length) return [{ start: 0, content: md }];
  const out: Chunk[] = [];
  let at = 0;
  for (const c of cuts) {
    if (c <= at || c > md.length) continue;
    out.push({ start: at, content: md.slice(at, c) });
    at = c;
  }
  out.push({ start: at, content: md.slice(at) });
  return out;
}

// Synchronous windowed code and plain-text viewer with syntax coloring, line numbers, and line comments.
import { useEffect, useLayoutEffect, useMemo, useRef } from "react";
import { extOf } from "../../../lib/files";
import { columns, extendStates, languageOf, lexLine, splitLines, type FileContent, type Lang, type LexState, type Token } from "../../../lib/file-reader";
import { addCodeComment, commentKey, markedLines } from "../../../lib/comment-target";
import { codeQuote, rangeLabel, relativeTo } from "../../../lib/comments";
import { useQuotes } from "../../../lib/drafts";
import { bytes } from "../../../lib/format";
import { Button, cx } from "../../../ui/atoms";
import { formatNumber, t } from "../../../i18n";
import { TOKEN_CLASS } from "./file-data";
import { GutterNumber, LineBox, useLinePick, type LinePick } from "./LineComment";
import { Empty, useWindow } from "./parts";
import type { FileDoc } from "./use-file-doc";

const LH = 20; // px per code line
const PAD = 8; // px above the first line
const MAX_LINE = 4000; // longer lines (minified JS / JSON) are cut for display
const COLOR_LINES = 100_000;
const COLOR_BYTES = 8 << 20;

export function CodeFileView({ doc, file, text, line, lineTo, place, note, where }: {
  doc: FileDoc;
  file: FileContent;
  text: string;
  line?: number;
  lineTo?: number;
  place: React.RefObject<number>;
  note: string;
  where: { mid: string; sid?: string; cwd?: string };
}) {
  const name = file.name;
  const lines = useMemo(() => splitLines(text), [text]);
  const lang = useMemo<Lang | null>(() => (text.length <= COLOR_BYTES && lines.length <= COLOR_LINES ? languageOf(name, lines[0]) : null), [name, text.length, lines]);
  const plainBecauseBig = !lang && (text.length > COLOR_BYTES || lines.length > COLOR_LINES) && languageOf(name, lines[0]) !== null;
  // The lexer's state at each line start, filled as far as the window has gone (a page appended keeps the lines before).
  const states = useMemo<LexState[]>(() => [], [lang, text]); // new text or language: start over
  const width = useMemo(() => lines.reduce((m, l) => Math.max(m, l.length > MAX_LINE ? MAX_LINE + 1 : columns(l)), 0), [lines]);
  const digits = String(Math.max(lines.length, 9)).length;
  const scroller = useRef<HTMLDivElement>(null);
  const [start, end] = useWindow(scroller, lines.length, LH, PAD);
  if (lang) extendStates(lines, lang, states, end);

  // Open at a line: read on until it is there, then put it a third of the way down and mark it.
  const placed = useRef(false);
  const { more, next, loadingMore, pageError } = doc;
  useEffect(() => {
    if (!line || placed.current) return;
    if (line > lines.length && next > 0 && !loadingMore && !pageError) void more();
  }, [line, lines.length, next, loadingMore, pageError, more]);
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!line || placed.current || !el || line > lines.length) return;
    placed.current = true;
    el.scrollTop = Math.max(0, PAD + (line - 1) * LH - el.clientHeight / 3);
  }, [line, lines.length]);
  useLayoutEffect(() => {
    const el = scroller.current;
    if (!el) return;
    if (place.current) el.scrollTop = PAD + (place.current - 1) * LH;
    return () => { place.current = Math.floor(Math.max(0, el.scrollTop - PAD) / LH) + 1; };
  }, [place]);

  // comments on lines (LineComment.tsx): the + in the gutter, the box under the code, the cards' numbers beside their lines
  const key = commentKey(where.mid, where.sid);
  const pick = useLinePick(Boolean(key));
  const quotes = useQuotes(key ?? "").list;
  const marked = useMemo(() => markedLines(quotes, (s) => !s.diff && s.path === file.path), [quotes, file.path]);
  const picked = pick.sweeping ?? pick.range;

  const notes = [note, file.truncated && !file.next ? t("session-files-fileview.truncated_start") : "", plainBecauseBig ? t("session-files-fileview.too_big_uncolored") : ""].filter(Boolean);
  const rows: React.ReactNode[] = [];
  for (let i = start; i < end; i++) {
    const raw = lines[i];
    const cut = raw.length > MAX_LINE;
    const shown = cut ? raw.slice(0, MAX_LINE) : raw;
    const tokens = lang ? lexLine(shown, lang, states[i] ?? null).tokens : [];
    const n = i + 1;
    rows.push(
      <CodeRow
        key={i}
        n={n}
        digits={digits}
        text={shown}
        tokens={tokens}
        cut={cut}
        mark={line !== undefined && n >= line && n <= (lineTo ?? line)}
        picked={Boolean(picked && n >= picked.from && n <= picked.to)}
        gutter={key ? { pick, marked: marked.get(n) } : undefined}
      />,
    );
  }

  return (
    <>
      <div className="flex min-h-8 shrink-0 flex-wrap items-center gap-x-2 gap-y-0.5 border-b border-line px-3 py-1.5 text-[11.5px] text-ink-3">
        <span className="whitespace-nowrap tabular-nums">{t("session-files-fileview.lines", { count: lines.length, n: formatNumber(lines.length) })}</span>
        <span>·</span>
        <span className="whitespace-nowrap">{bytes(file.size)}</span>
        {lang?.id && (
          <>
            <span>·</span>
            <span className="whitespace-nowrap">{lang.id}</span>
          </>
        )}
        {notes.map((n) => (
          <span key={n} className="min-w-0 text-orange">
            {n}
          </span>
        ))}
      </div>
      {lines.length === 0 ? (
        <Empty icon="read" title={t("session-files-fileview.empty_file")} />
      ) : (
        <div ref={scroller} className="min-h-0 flex-1 overflow-auto bg-inset font-mono text-[12px]" style={{ lineHeight: `${LH}px` }} data-testid="file-code">
          <div style={{ minWidth: `calc(${digits}ch + ${width}ch + 25px + 36px)`, paddingTop: PAD, paddingBottom: PAD }}>
            <div style={{ height: start * LH }} />
            {rows}
            <div style={{ height: (lines.length - end) * LH }} />
            {doc.next > 0 && <MoreButton doc={doc} file={file} />}
          </div>
        </div>
      )}
      {key && pick.range && (
        <LineBox
          where={`${relativeTo(where.cwd, file.path)}:${rangeLabel(pick.range.from, pick.range.to)}`}
          onCancel={pick.clear}
          onAdd={(body) => {
            const r = pick.range!;
            const quote = codeQuote({ file: relativeTo(where.cwd, file.path), path: file.path, from: r.from, to: r.to, lines: lines.slice(r.from - 1, r.to), lang: extOf(file.name), mid: where.mid, sid: where.sid, cwd: where.cwd });
            addCodeComment(key, quote, body);
            pick.clear();
          }}
        />
      )}
    </>
  );
}

const NO_PICK: LinePick = { range: null, sweeping: null, down: () => {}, enter: () => {}, clear: () => {} };

function CodeRow({ n, digits, text, tokens, cut, mark, picked, gutter }: { n: number; digits: number; text: string; tokens: Token[]; cut: boolean; mark: boolean; picked: boolean; gutter?: { pick: LinePick; marked?: number } }) {
  const parts: React.ReactNode[] = [];
  let at = 0;
  for (const t of tokens) {
    if (t.from > at) parts.push(text.slice(at, t.from));
    parts.push(
      <span key={t.from} className={TOKEN_CLASS[t.kind]}>
        {text.slice(t.from, t.to)}
      </span>,
    );
    at = t.to;
  }
  if (at < text.length) parts.push(text.slice(at));
  return (
    <div className={cx("group/row flex", (mark || picked) && "bg-accent-tint")} style={{ height: LH }} data-line={n}>
      <GutterNumber
        n={n}
        pick={gutter?.pick ?? NO_PICK}
        marked={gutter?.marked}
        enabled={Boolean(gutter)}
        className={cx("sticky left-0 shrink-0 border-r border-line pr-3 pl-3 text-right tabular-nums select-none", mark || picked ? "font-semibold text-accent-ink" : "bg-inset text-ink-3")}
        style={{ width: `calc(${digits}ch + 25px)`, ...(mark || picked ? { background: "linear-gradient(var(--accent-tint), var(--accent-tint)), var(--inset)" } : {}) }}
      />
      <span className="pr-6 pl-3 whitespace-pre text-ink">
        {parts}
        {cut && <span className="text-ink-3 select-none">{t("session-files-fileview.line_cut", { max: MAX_LINE })}</span>}
      </span>
    </div>
  );
}

function MoreButton({ doc, file }: { doc: FileDoc; file: FileContent }) {
  return (
    <div className="sticky left-0 flex w-full max-w-[100vw] items-center gap-3 px-3 pt-3 pb-2 font-sans">
      <Button icon="arrowDown" onClick={() => void doc.more()} busy={doc.loadingMore}>
        {t("session-files-fileview.load_more")}
      </Button>
      <span className="text-[11.5px] whitespace-nowrap text-ink-3">
        {t("session-files-fileview.read_progress", { read: bytes(doc.next), size: bytes(file.size) })}
      </span>
    </div>
  );
}

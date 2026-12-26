import type { CSSProperties, ReactNode } from "react";
import ReactMarkdown from "react-markdown";
import { percent, toneOf } from "../../../lib/extension-ui-appearance";
import type { UIItem } from "../../../lib/extension-ui-model";
import { tableRows } from "../../../lib/extension-ui-presentation";
import { isHttps } from "../../../lib/extension-ui-read";
import { hue } from "../../../lib/extension-ui-v6";
import { openLink } from "../../../lib/links";
import { useLinkManager } from "../../../lib/manager-choice";
import { cx, EASE } from "../../../ui/atoms";
import { Icon } from "../../../ui/icons";
import remarkGfm from "../../../ui/remark-gfm-parse";
import remarkHtmlBreaks from "../../../ui/remark-html-breaks";
import { Rolling } from "../../../ui/Rolling";
import { glyphOf, Sparkline } from "../ViewBody6";
import { BAR, ROW_ICON, TEXT } from "./shared";

export function Metrics({ items, dense, style, className }: { items: UIItem[]; dense?: boolean; style?: CSSProperties; className?: string }) {
  return (
    <div className={cx("grid gap-x-4", dense ? "gap-y-2 px-3 py-2" : "gap-y-3 px-4 py-3", items.length === 1 ? "grid-cols-1" : items.length === 2 ? "grid-cols-2" : "grid-cols-2 sm:grid-cols-3", className)} style={style}>
      {items.map((it, i) => (
        <div key={i} className="min-w-0">
          <div className="flex min-w-0 items-center gap-1.5 text-[11.5px] text-ink-3">
            {/* UI version 6: the metric's icon, in its color */}
            {glyphOf(it.icon, ROW_ICON) && <Icon name={glyphOf(it.icon, ROW_ICON)!} size={13} className="shrink-0" style={it.icon_color ? { color: hue(it.icon_color) } : undefined} />}
            <span className="min-w-0 truncate">{it.label}</span>
          </div>
          <div className="mt-0.5 flex min-w-0 items-end gap-2">
            <span className={cx("min-w-0 truncate leading-tight font-semibold tabular-nums", dense ? "text-card-title" : "text-[20px]", TEXT[toneOf(it.tone)])}>{it.value && <Rolling value={it.value} />}</span>
            {it.spark && <Sparkline spark={it.spark} width={64} height={22} className="mb-0.5" />}
          </div>
          {it.detail && <div className="mt-0.5 truncate text-[11.5px] text-ink-3">{it.detail}</div>}
        </div>
      ))}
    </div>
  );
}

// stat_grid: 2 a row when narrow, 3 when there is room, all in one row when wide (a container query: a card is narrow
// on a wide page)
const STAT_COLS: Record<number, string> = {
  1: "grid-cols-1",
  2: "grid-cols-2",
  3: "grid-cols-2 @xs:grid-cols-3",
  4: "grid-cols-2 @lg:grid-cols-4",
  5: "grid-cols-2 @xs:grid-cols-3 @2xl:grid-cols-5",
  6: "grid-cols-2 @xs:grid-cols-3 @2xl:grid-cols-6",
};

export function StatGrid({ item, compact }: { item: UIItem; compact?: boolean }) {
  const stats = (item.stats ?? []).slice(0, 6);
  return (
    <div className="@container">
      <div className={cx("grid gap-x-4 gap-y-3 px-4", compact ? "py-2" : "py-3", STAT_COLS[stats.length] ?? STAT_COLS[6])}>
        {stats.map((st, i) => {
          const tone = toneOf(st.tone);
          return (
            <div key={i} className="min-w-0">
              <div className="truncate text-[11.5px] text-ink-3">{st.label}</div>
              <div className={cx("mt-0.5 truncate leading-tight font-semibold text-ink", compact ? "text-[18px]" : "text-[20px]")} title={st.value}>
                <Rolling value={st.value} />
              </div>
              {/* UI version 6: the stat's trend, under its number (beside it, a narrow column would cut the number short) */}
              {st.spark && <Sparkline spark={st.spark} width={64} height={18} className="mt-1" />}
              {st.detail && <div className={cx("mt-0.5 truncate text-[11.5px] tabular-nums", tone === "neutral" ? "text-ink-3" : TEXT[tone])}>{st.detail}</div>}
            </div>
          );
        })}
      </div>
    </div>
  );
}

export function TextItem({ item: it, padX, padY, dense }: { item: UIItem; padX: string; padY: string; dense?: boolean }) {
  const style = it.style ?? "body";
  if (style === "code")
    return (
      <div className={cx(padX, padY)}>
        <pre className="overflow-x-auto rounded-[8px] bg-inset px-2.5 py-2 font-mono text-[11.5px] leading-relaxed whitespace-pre-wrap break-all text-ink-2 shadow-hairline select-text">{it.text}</pre>
      </div>
    );
  // UI version 6: a section's big title and a small heading (headings, so a screen reader can move by them)
  if (style === "title" || style === "headline") {
    const H = style === "title" ? "h3" : "h4";
    return <H className={cx(padX, "break-words text-ink select-text", dense ? "pt-2 pb-0.5 text-meta font-medium" : style === "title" ? "pt-3 pb-1 text-[17px] leading-snug font-semibold" : "pt-2.5 pb-0.5 text-[14px] leading-snug font-semibold")}>{it.text}</H>;
  }
  return (
    <p className={cx(padX, padY, "leading-relaxed whitespace-pre-wrap break-words select-text", style === "secondary" ? "text-[12.5px] text-ink-2" : style === "caption" ? "text-[11.5px] text-ink-3" : "text-[13px] text-ink")}>
      {it.text}
    </p>
  );
}

export function ProgressItem({ item: it, padX, padY }: { item: UIItem; padX: string; padY: string }) {
  const pct = percent(it.ratio);
  const tone = toneOf(it.tone);
  return (
    <div className={cx(padX, padY)}>
      <div className="flex items-baseline gap-3">
        <span className="min-w-0 flex-1 truncate text-[13px] text-ink">{it.label}</span>
        {it.detail && <span className={cx("shrink-0 truncate text-[12px] tabular-nums", tone === "neutral" ? "text-ink-3" : TEXT[tone])}>{it.detail}</span>}
      </div>
      <div className="mt-1.5 h-1.5 overflow-hidden rounded-full bg-hover-2" role="progressbar" aria-label={it.label} aria-valuenow={pct} aria-valuemin={0} aria-valuemax={100}>
        <div className={cx("h-full rounded-full transition-[width] duration-300", BAR[tone])} style={{ width: `${pct}%`, transitionTimingFunction: EASE }} />
      </div>
    </div>
  );
}

// markdown: only the safe part — headings, paragraphs, lists, emphasis, code, quotes and https links. No HTML (a bare
// <br> is a line break, remark-html-breaks.ts), no pictures; anything else shows as its text.
// UI version 4 adds GFM's tables and task lists (a pull request's description has them).
const MD_ALLOWED = ["p", "h1", "h2", "h3", "ul", "ol", "li", "strong", "em", "del", "code", "pre", "blockquote", "a", "br", "hr", "table", "thead", "tbody", "tr", "th", "td", "input"];
const MD_REMARK = [remarkGfm, remarkHtmlBreaks];

export function ViewMarkdown({ text, compact }: { text: string; compact?: boolean }) {
  const manager = useLinkManager();
  return (
    <div className={cx("prose-j prose-sm px-4 py-2.5 select-text", compact && "prose-compact")}>
      <ReactMarkdown
        remarkPlugins={MD_REMARK}
        allowedElements={MD_ALLOWED}
        unwrapDisallowed
        skipHtml
        urlTransform={(url) => (isHttps(url) ? url : "")}
        components={{
          h1: ({ children }) => <h3>{children}</h3>,
          h2: ({ children }) => <h4>{children}</h4>,
          h3: ({ children }) => <h5>{children}</h5>,
          a: ({ href, children }) =>
            href ? (
              <a
                href={href}
                target="_blank"
                rel="noreferrer noopener"
                onClick={(e) => {
                  if (e.button !== 0 || e.metaKey || e.ctrlKey || e.shiftKey) return;
                  e.preventDefault();
                  openLink(href, undefined, manager);
                }}
              >
                {children}
              </a>
            ) : (
              <span>{children}</span>
            ),
        }}
      >
        {text.slice(0, 20000)}
      </ReactMarkdown>
    </div>
  );
}

// A table cell's text: a bare <br>, <br/> or <br /> (any case) is a line break, as in a Markdown table; anything else,
// a <br> with an attribute included, is its text.
const CELL_BR = /<br\s*\/?>/i;
function cellLines(text: string): ReactNode {
  if (!CELL_BR.test(text)) return text;
  return text.split(CELL_BR).flatMap((part, i) => (i ? [<br key={i} />, part] : [part]));
}

/** table: columns with their titles, a row a line (a <br> in a cell starts another); wider than the page scrolls
 *  sideways instead of squeezing. */
export function Table({ item, compact }: { item: UIItem; compact?: boolean }) {
  const columns = (item.columns ?? []).slice(0, 8);
  const rows = tableRows({ ...item, columns });
  const align = (i: number) => (columns[i]?.align === "end" ? "text-right" : "text-left");
  return (
    <div className={cx("px-4", compact ? "py-2" : "py-2.5")}>
      <div className="overflow-x-auto">
        <table className="w-full border-collapse text-[12.5px]">
          {item.caption && <caption className="pb-1.5 text-left text-[11.5px] text-ink-3">{item.caption}</caption>}
          <thead>
            <tr>
              {columns.map((c, i) => (
                <th key={i} scope="col" className={cx("border-b border-line px-2 py-1.5 font-medium whitespace-nowrap text-ink-3 first:pl-0 last:pr-0", align(i))}>
                  {cellLines(c.title)}
                </th>
              ))}
            </tr>
          </thead>
          <tbody>
            {rows.map((r, j) => (
              <tr key={j} className="border-b border-line last:border-b-0">
                {r.map((cell, i) => (
                  <td key={i} className={cx("px-2 py-1.5 whitespace-nowrap text-ink tabular-nums select-text first:pl-0 last:pr-0", align(i))}>
                    {cellLines(cell)}
                  </td>
                ))}
              </tr>
            ))}
          </tbody>
        </table>
      </div>
    </div>
  );
}

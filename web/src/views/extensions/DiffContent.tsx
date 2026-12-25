import { Fragment, useMemo, type ComponentProps, type ReactNode } from "react";
import { wordSpans, type LineCache, type Spot } from "../../lib/code-review";
import { gapBefore, highlightLines, hunkRows, hunkSides, languageOf, useHighlighter, type DiffRow, type Hunk } from "../../lib/code-view";
import type { UIItem } from "../../lib/extension-ui";
import { t } from "../../i18n";
import { cx } from "../../ui/atoms";
import { LH, type CodeHandlers } from "./CodeViews";
import { LineComposer, ThreadCard } from "./DiffAnnotations";
import { GapBar, HunkHeading, LegacyExpand } from "./DiffGapControls";
import { DiffRows } from "./DiffRows";
import { projectHunks, projectThreads, suggestionSource, type GapDirection, type VisibleGap } from "./diff-projection";
import type { useDiffContext } from "./use-diff-file";
import type { useDiffSelection } from "./use-diff-selection";

type RowControls = Pick<ComponentProps<typeof DiffRows>, "split" | "width" | "picker" | "pick" | "annotations">;

function ContextRows({ rows, language, controls }: { rows: DiffRow[]; language: string; controls: RowControls }) {
  const tokens = useMemo(() => language && rows.length ? highlightLines(rows.map((row) => row.text).join("\n"), language) : null, [rows, language]);
  return <DiffRows rows={rows} {...controls} syntax={{ old: tokens, new: tokens }} />;
}

function GapSection({ visible, language, controls, count, header, loading, onShow }: {
  visible: VisibleGap; language: string; controls: RowControls; count: number; header?: string; loading: boolean;
  onShow: (direction: GapDirection) => void;
}) {
  const { gap, top, bottom, hidden } = visible;
  return (
    <>
      <ContextRows rows={top} language={language} controls={controls} />
      {hidden > 0 && <GapBar hidden={hidden} first={gap.at === 0} last={gap.at === count} header={header} loading={loading} onShow={onShow} />}
      <ContextRows rows={bottom} language={language} controls={controls} />
      {hidden === 0 && header && !top.length && !bottom.length && <HunkHeading text={header} />}
    </>
  );
}

export function DiffContent({ item, hunks, split, whitespace, cache, context, selection, act, busy, local, room }: {
  item: UIItem;
  hunks: Hunk[];
  split: boolean;
  whitespace: boolean;
  cache: LineCache;
  context: ReturnType<typeof useDiffContext>;
  selection: ReturnType<typeof useDiffSelection>;
  room?: string;
} & Pick<CodeHandlers, "act" | "busy" | "local">) {
  const path = item.path ?? "";
  const raw = useMemo(() => hunks.map(hunkRows), [hunks]);
  const { rows, allWhitespace } = useMemo(() => projectHunks(raw, whitespace), [raw, whitespace]);
  const { visible, loadingGap, show } = context;
  const { at, rest, current } = useMemo(() => projectThreads(item.threads ?? [], raw, visible), [item.threads, raw, visible]);
  const spans = useMemo(() => allWhitespace ? [] : rows.map(wordSpans), [rows, allWhitespace]);
  const language = languageOf(item.language, path);
  const ready = useHighlighter(!!language && !allWhitespace);
  const syntax = useMemo(() => ready && !allWhitespace ? hunks.map((hunk) => {
    const { old, new: current } = hunkSides(hunk);
    return { old: highlightLines(old, language), new: highlightLines(current, language) };
  }) : [], [ready, hunks, language, allWhitespace]);
  const total = cache.total;
  const width = useMemo(() => {
    const last = hunks.reduce((max, h) => Math.max(max, h.old_start + h.lines.length, h.new_start + h.lines.length), total ?? 99);
    return `calc(${String(last).length}ch + 14px)`;
  }, [hunks, total]);

  if (allWhitespace) return <p className="px-4 py-4 text-center text-[12.5px] text-ink-3">{t("extensions-review.whitespace_only")}</p>;

  const { box, draft, openBox, pick, picker, setDraft } = selection;
  const annotations = at.size || box ? (spots: Spot[]) => {
    const content: ReactNode[] = [];
    for (const spot of spots) {
      for (const thread of at.get(`${spot.side}:${spot.line}`) ?? []) {
        content.push(<ThreadCard key={`t:${thread.id ?? spot.line}`} thread={thread} local={local} act={act} busy={busy} original={suggestionSource(thread, current, cache)} />);
      }
      if (box?.side === spot.side && box.line === spot.line) {
        content.push(
          <div key="box" className="border-y border-line bg-surface px-3 py-2.5 font-sans">
            <div className="sm:max-w-[760px]">
              <LineComposer
                path={path} comment={item.comment} draft={item.draft} suggestions={item.suggestions} pick={box}
                body={draft} setBody={setDraft} local={local} act={act} busy={busy}
                original={suggestionSource(box, current, cache)} onCancel={() => openBox(null)}
              />
            </div>
          </div>,
        );
      }
    }
    return content.length ? (
      <div className="sticky left-0 w-full max-w-[calc(100vw-2rem)]" style={room ? { maxWidth: room } : undefined}>
        {content}
      </div>
    ) : null;
  } : undefined;
  const controls = { split, width, picker, pick, annotations };
  const contextGap = (i: number) => {
    const gap = visible[i];
    if (!gap) return null;
    return (
      <GapSection
        visible={gap} language={ready ? language : ""} controls={controls} count={hunks.length} header={hunks[i]?.header}
        loading={loadingGap === i || !!local && !!busy} onShow={(direction) => void show(gap.gap, direction)}
      />
    );
  };
  const expand = item.expand;
  return (
    <div className="code-hl overflow-x-auto font-mono text-[12px]" style={{ lineHeight: `${LH}px` }}>
      <div className={split ? "min-w-full" : "min-w-max"}>
        {hunks.map((hunk, i) => {
          const hidden = !item.context && expand ? gapBefore(hunks, i) : 0;
          return (
            <Fragment key={i}>
              {item.context ? contextGap(i) : expand && hidden > 0 && <LegacyExpand hidden={hidden} hunk={i} path={path} action={expand} act={act} busy={busy} />}
              {hunk.header && !item.context && hidden === 0 && <HunkHeading text={hunk.header} />}
              <div className={cx(rows[i].length > 300 && "code-chunk")}>
                <DiffRows rows={rows[i]} spans={spans[i]} syntax={syntax[i]} {...controls} />
              </div>
            </Fragment>
          );
        })}
        {item.context ? contextGap(hunks.length) : expand && <LegacyExpand hunk={hunks.length - 1} path={path} action={expand} act={act} busy={busy} />}
      </div>
      {rest.length > 0 && (
        <div className="border-t border-line py-1 font-sans">
          <p className="px-4 pt-1.5 text-[11.5px] text-ink-3">{t("extensions-codeviews.elsewhere")}</p>
          {rest.map((thread, i) => <ThreadCard key={thread.id ?? i} thread={thread} local={local} act={act} busy={busy} original={[]} />)}
        </div>
      )}
    </div>
  );
}

// How a View's sections look (docs/extensions/extensions.md "Declarative UI" "UI slots"), with the web's design system: every kind of
// item — text, metric, progress, row (with an icon, a picture or a thumbnail), button, link, field, divider, chart,
// stat_grid, segmented, UI version 3's markdown, table, empty and loading, and UI version 4's code hosting components
// (CodeViews.tsx: header, breadcrumb, file_tree, code, diff, comment_thread, composer) and split layout — and a
// section's "Load more". An unknown item is left out. Shared by an extension's pages (settings/ExtensionView.tsx, which loads them and carries out what a
// press answers) and the assistant's cards (AssistantCard.tsx, which says which actions may be pressed now, which
// one was answered, and when the fields are locked). A tone becomes a role color.
import { Suspense } from "react";
import { t } from "../../i18n";
import type { UIAction, UIItem, UIMore, UISection, UIView } from "../../lib/extension-ui-model";
import { blocks } from "../../lib/extension-ui-presentation";
import { lazyPage } from "../../lib/lazy-page";
import { cx, EASE, Loading, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { presenceStyle, usePresence, type Present } from "../../ui/motion";
import { useNativeState } from "./native-state";
import { Empty, Field, ItemButton, LinkItem, MoreLine, Row, Segmented } from "./renderers/ActionItems";
import { CodeDiffItem } from "./renderers/CodeDiffItem";
import { Metrics, ProgressItem, StatGrid, Table, TextItem, ViewMarkdown } from "./renderers/MetricStatGrid";
import type { SectionProps, ViewHandlers } from "./renderers/shared";
import { ROW_ICON } from "./renderers/shared";
import { Carousel, Grid, ImageItem } from "./ViewBody6";

export { ROW_ICON, type SectionHeadAt, type ViewHandlers } from "./renderers/shared";
export { ViewMarkdown } from "./renderers/MetricStatGrid";
export { INERT } from "./view-sections-lazy";

// UI version 8's columns layout and a section's icon and link (ViewBody8.tsx) are a chunk of their own too: only an
// extension's dashboard page draws them. They load with the first view that has them, not at idle, and that view shows
// Loading meanwhile; ViewBody8 then draws it through ViewSections again, with its own head for the sections.
const Sections8 = lazyPage<ViewHandlers & { view: UIView; embedded?: boolean; compact?: boolean }>(() => import("./ViewBody8").then((m) => m.Sections8));

/** A view's sections. `embedded`: inside another page (lighter); `compact`: a card tile (no chrome); `dense`: a chat stream card. */
export function ViewSections({ view, embedded, compact, dense, ...handlers }: ViewHandlers & { view: UIView; embedded?: boolean; compact?: boolean; dense?: boolean }) {
  if (!handlers.head && (view.layout === "columns" || view.sections.some((s) => s.icon || s.link || s.columns)))
    return <Suspense fallback={<Loading />}><Sections8 view={view} embedded={embedded} compact={compact} {...handlers} /></Suspense>;
  if (view.layout === "split" && !compact && !embedded) return <SplitSections view={view} {...handlers} />;
  return (
    <>
      {view.sections.map((s, i) => (
        <Section key={s.key ?? i} section={s} embedded={embedded} compact={compact} dense={dense} {...handlers} />
      ))}
    </>
  );
}

/** The side pane's title on a narrow screen: its first section's, with how many files its tree has. */
function sideLabel(sections: UISection[]): string {
  const title = sections.find((s) => s.title)?.title || t("extensions-viewbody.side_pane");
  const files = sections.flatMap((s) => s.items).filter((it) => it.type === "file_tree").reduce((n, it) => n + (it.entries ?? []).filter((e) => e.kind !== "dir").length, 0);
  return files ? `${title} · ${files}` : title;
}

/**
 * A split view (UI version 4): wide, the side pane's sections in a column at the start that stays in view, the rest
 * beside it; narrow, the side pane folds into a bar on top that opens in place (and closes once a file is picked).
 */
function SplitSections({ view, ...handlers }: ViewHandlers & { view: UIView }) {
  const side = view.sections.filter((s) => s.pane === "side");
  const main = view.sections.filter((s) => s.pane !== "side");
  const [open, setOpen] = useNativeState(handlers.local, "side-open", false);
  const label = sideLabel(side);
  const picked = () => setOpen(false);
  return (
    <div className="flex flex-col gap-4 lg:grid lg:grid-cols-[minmax(240px,300px)_minmax(0,1fr)] lg:items-start lg:gap-5">
      {side.length > 0 && (
        <aside aria-label={label} className="min-w-0 lg:sticky lg:top-4 lg:max-h-[calc(100dvh-8rem)] lg:overflow-y-auto lg:rounded-card lg:bg-surface lg:shadow-card">
          <button
            type="button"
            onClick={() => setOpen((o) => !o)}
            aria-expanded={open}
            className="flex h-10 w-full items-center gap-2 rounded-card bg-surface px-4 text-left text-[13px] font-medium whitespace-nowrap text-ink shadow-card transition-colors hover:bg-hover lg:hidden"
          >
            <Icon name="list" size={14} className="shrink-0 text-ink-3" />
            <span className="min-w-0 flex-1 truncate">{label}</span>
            <Chevron open={open} className="text-ink-3" />
          </button>
          <div className={cx(open ? "mt-2 block overflow-hidden rounded-card bg-surface shadow-card" : "hidden", "lg:mt-0 lg:block lg:rounded-none lg:bg-transparent lg:shadow-none")}>
            {side.map((s, i) => (
              <Section key={s.key ?? `side${i}`} section={s} bare onPicked={picked} {...handlers} />
            ))}
          </div>
        </aside>
      )}
      <div className="flex min-w-0 flex-col gap-6">
        {main.map((s, i) => (
          <Section key={s.key ?? `main${i}`} section={s} {...handlers} />
        ))}
      </div>
    </div>
  );
}

/** The components drawn as cards of their own, one under another, not inside the section's card. */
const STANDALONE = new Set(["code", "diff", "comment_thread", "grid", "carousel", "html"]);

export function Section({ section, embedded, compact, dense, bare, card, onPicked, ...rest }: SectionProps) {
  // Section-level callbacks (including MoreLine) use the section's key under the explicit stream adapter.
  if (section.key && rest.nodeHandlers) rest = { ...rest, ...rest.nodeHandlers(section.key), nodeHandlers: rest.nodeHandlers };
  const items = section.items ?? [];
  const more = section.more && rest.onMore ? section.more : undefined;
  // runs of ordinary items share the section's card; a code, a diff or a thread is a card of its own
  const runs: { standalone: boolean; items: UIItem[] }[] = [];
  for (const it of items) {
    const standalone = STANDALONE.has(it.type) && !compact && !bare && !card;
    const last = runs[runs.length - 1];
    if (last && !standalone && !last.standalone) last.items.push(it);
    else runs.push({ standalone, items: [it] });
  }
  if (!runs.length) runs.push({ standalone: false, items: [] });
  const head = rest.head?.({ section, card, compact, embedded, bare, runs: runs.length }, rest);
  return (
    <section style={{ animation: `fade-up 280ms ${EASE} both` }} className={cx(runs.length > 1 && (dense ? "flex flex-col gap-2" : "flex flex-col gap-3"), bare && "py-0.5")}>
      {head ?? (section.title && <h3 className={cx("font-medium text-ink-3", compact ? "px-4 pt-1 text-[11.5px]" : dense ? "mb-1 px-0.5 text-submeta" : embedded ? "mb-1.5 px-1 text-[11.5px]" : bare ? "px-3 pt-2 pb-0.5 text-[11.5px]" : "mb-1.5 px-1 text-[12px]", runs.length > 1 && "-mb-1.5")}>{section.title}</h3>)}
      {runs.map((run, ri) =>
        run.standalone ? (
          <div key={run.items[0].key ?? `s${ri}`}>
            <Item item={run.items[0]} compact={compact} dense={dense} onPicked={onPicked} {...rest} />
          </div>
        ) : (
          <Run key={run.items[0]?.key ?? `r${ri}`} items={run.items} embedded={embedded} compact={compact} dense={dense} bare={bare || card} cols={section.columns} onPicked={onPicked} more={ri === runs.length - 1 ? more : undefined} {...rest} />
        ),
      )}
      {more && runs[runs.length - 1].standalone && <MoreLine more={more} busy={rest.busy} onMore={rest.onMore!} onObserveMore={rest.onObserveMore} preserveObserver={!!rest.nodeHandlers} divided={false} />}
      {section.footer && <p className={cx("leading-relaxed text-ink-3", compact ? "px-4 pb-1 text-[11px]" : card ? "px-4 pt-1.5 pb-1 text-submeta" : dense ? "mt-1 px-0.5 text-submeta" : "mt-1.5 px-1 text-[11.5px]")}>{section.footer}</p>}
    </section>
  );
}

// UI version 8: a section's rows side by side once its card is wide enough for each to keep about 18rem, everything else
// across the whole width; side by side, rows have no hairlines between them
const COLS: Record<number, string> = { 2: "grid @min-[36rem]:grid-cols-2", 3: "grid @min-[36rem]:grid-cols-2 @min-[54rem]:grid-cols-3" };

function Run({ items, embedded, compact, dense, bare, onPicked, more, cols, ...rest }: Omit<SectionProps, "section"> & { items: UIItem[]; more?: UIMore; cols?: number }) {
  const bs = blocks(items);
  // the first row of the run: a row after it begins the list's next entry even when the one before has more lines under
  // its row (a progress, a text: an account and its quota), so the hairline goes above it too
  const firstRow = bs.findIndex((b) => b.kind === "item" && b.item.type === "row");
  // each block by its key: one the extension adds comes in, one it takes away fades out where it was (#2757)
  const list: Present[] = bs.map((b, i) => {
    // rows that follow each other read as a list, and charts one under another as separate charts: a hairline between them
    const prev = i > 0 && bs[i - 1].kind === "item" ? (bs[i - 1] as { item: UIItem }).item.type : "";
    const nextEntry = b.kind === "item" && b.item.type === "row" && firstRow >= 0 && i > firstRow && prev !== "divider";
    const afterRow = b.kind === "item" && (nextEntry || (b.item.type === "chart" && prev === "chart"));
    // an item's key keeps it (and the list's place) when the extension draws the view again
    const key = (b.kind === "item" ? b.item.key : b.items[0]?.key) ?? `#${i}`;
    // UI version 8: with rows side by side, anything else takes the whole width
    const span = cols ? (b.kind === "item" && b.item.type === "row" ? "@min-[36rem]:border-t-0" : "col-span-full") : undefined;
    if (b.kind === "metrics" && !rest.renderItem) return { key, draw: (style) => <Metrics key={key} items={b.items} dense={dense} style={style} className={span} /> };
    if (b.kind === "metrics") return { key, draw: (style) => <div key={key} className={span} style={style}>{b.items.map((item) => <Item key={item.key} item={item} dense={dense} {...rest} />)}</div> };
    if (b.kind === "buttons")
      return { key, draw: (style) => (
        <div key={key} className={cx("flex flex-wrap items-center gap-1.5", dense ? "justify-end border-t border-line bg-inset px-3 py-1.5" : "px-4 py-2.5", span)} style={style}>
          {b.items.map((it, j) => (
            <ItemButton key={it.key ?? j} item={it} dense={dense} busy={rest.busy} onPress={rest.onPress} nodeHandlers={rest.nodeHandlers} canPress={rest.canPress} chosen={rest.chosen} />
          ))}
        </div>
      ) };
    const divided = afterRow || (b.kind === "item" && i > 0 && b.item.type === "composer");
    return { key, draw: (style) => (
      <div key={key} className={cx(divided && "border-t border-line", span)} style={style}>
        <Item item={b.item} compact={compact} dense={dense} onPicked={onPicked} {...rest} />
      </div>
    ) };
  });
  const drawn = usePresence(list).map(({ entry, phase }) => entry.draw(presenceStyle(phase)));
  return (
    <div className={cx("overflow-hidden", compact || bare ? "" : embedded ? "rounded-control bg-inset shadow-hairline" : "rounded-card bg-surface shadow-card", !!cols && "@container")}>
      {cols ? <div className={COLS[cols]}>{drawn}</div> : drawn}
      {more && <MoreLine more={more} busy={rest.busy} onMore={rest.onMore!} onObserveMore={rest.onObserveMore} preserveObserver={!!rest.nodeHandlers} divided={bs.length > 0} />}
    </div>
  );
}

function Item(props: Omit<SectionProps, "section" | "embedded" | "onMore" | "bare"> & { item: UIItem }) {
  const scoped = props.item.key ? props.nodeHandlers?.(props.item.key) : undefined;
  if (!scoped) return <NativeItem {...props} />;
  const handlers = { ...props, ...scoped };
  const custom = props.renderItem?.(props.item, handlers);
  return <div data-native-key={props.item.key}>{custom === undefined ? <NativeItem {...handlers} /> : custom}</div>;
}

function NativeItem({ item: it, compact, dense, values, setValue, busy, onPress, onChoose, canPress, chosen, locked, onAct, onPicked, draft, local, nativeFetch, nativeAvailable, renderHtml, ...v6 }: Omit<SectionProps, "section" | "embedded" | "onMore" | "bare"> & { item: UIItem }) {
  const padX = dense ? "px-3" : "px-4";
  const padY = dense ? "py-2" : "py-2.5";
  const pressable = (a: UIAction) => (canPress ? canPress(a) : true);
  const tiles = { glyphs: ROW_ICON, busy, onPress, canPress, ...v6 };
  switch (it.type) {
    case "html":
      return renderHtml ? renderHtml(it) : null;
    case "header":
    case "breadcrumb":
    case "file_tree":
    case "code":
    case "diff":
    case "comment_thread":
    case "composer":
    case "chart":
    case "graph":
      return <CodeDiffItem item={it} compact={compact} busy={busy} onPress={onPress} canPress={canPress} locked={locked} onAct={onAct} onPicked={onPicked} draft={draft} local={local} nativeFetch={nativeFetch} nativeAvailable={nativeAvailable} />;
    case "image":
      return <ImageItem item={it} compact={compact} onImageFailed={v6.onImageFailed} />;
    case "grid":
      return <Grid item={it} compact={compact} {...tiles} />;
    case "carousel":
      return <Carousel item={it} compact={compact} {...tiles} />;
    case "markdown":
      return <ViewMarkdown text={it.text ?? ""} compact={compact} />;
    case "table":
      return <Table item={it} compact={compact} />;
    case "empty":
      return <Empty item={it} compact={compact} busy={busy} onPress={onPress} />;
    case "loading":
      return (
        <div className={cx("flex items-center justify-center gap-2 px-4 text-[12.5px] text-ink-3", compact ? "py-3" : "py-6")}>
          <Spinner />
          <span className="truncate">{it.title || t("extensions-viewbody.loading")}</span>
        </div>
      );
    case "stat_grid":
      return <StatGrid item={it} compact={compact} />;
    case "segmented":
      return <Segmented item={it} value={values[it.name ?? ""] ?? it.value ?? ""} busy={!!busy || locked || (it.action ? !pressable(it.action) : false)} pending={busy === it.action?.id} onChoose={(v) => onChoose(it, v)} />;
    case "text":
      return <TextItem item={it} padX={padX} padY={padY} dense={dense} />;
    case "metric":
      return <Metrics items={[it]} dense={dense} />;
    case "progress":
      return <ProgressItem item={it} padX={padX} padY={padY} />;
    case "row":
      return <Row item={it} dense={dense} busy={busy} onPress={onPress} pressable={pressable} chosen={chosen} h={v6} />;
    case "button":
      return (
        <div className={cx(dense ? "flex justify-end border-t border-line bg-inset px-3 py-1.5" : `${padX} ${padY}`)}>
          <ItemButton item={it} dense={dense} busy={busy} onPress={onPress} canPress={canPress} chosen={chosen} />
        </div>
      );
    case "link":
      return <LinkItem item={it} padX={padX} padY={padY} />;
    case "field":
      return <><Field item={it} dense={dense} value={values[it.name ?? ""] ?? ""} locked={locked || !!local && it.kind === "secret"} onChange={(v) => it.name && setValue(it.name, v)} />{local && it.detail !== undefined && <p className={cx(padX, "pb-2 text-xs text-ink-3")}>{it.detail}</p>}</>;
    case "divider":
      return <div role="separator" className={cx(dense ? "mx-3" : "mx-4", "my-1 border-t border-line")} />;
    default:
      return null;
  }
}

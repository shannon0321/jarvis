import { useEffect, useRef, useState, type ReactNode } from "react";
import { foldedAtFirst } from "../../lib/code-review";
import { statusMark, useDiffMode, type Hunk } from "../../lib/code-view";
import type { UIItem } from "../../lib/extension-ui";
import { useMedia } from "../../lib/viewport";
import { t } from "../../i18n";
import { cx, Spinner } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";
import { Pill } from "../settings/SettingsParts";
import { card, LoadLine, MARK, type CodeHandlers } from "./CodeViews";
import { DiffContent } from "./DiffContent";
import { goTo, spotInView, step, useFileCommand } from "./diff-navigation";
import { useNativeState } from "./native-state";
import { useReview } from "./review-context";
import { useDiffContext, useDiffLoad } from "./use-diff-file";
import { useDiffSelection } from "./use-diff-selection";
import "./review.css";

export { KeysHelp, ReviewBar, ReviewKeys, ReviewToolbar } from "./DiffReviewPage";
export { ReviewProvider, reviewing } from "./ReviewPageState";

const EMPTY_HUNKS: Hunk[] = [];

const FOLD_NOTE: Record<string, string> = { generated: "extensions-review.folded_generated", big: "extensions-review.folded_big", viewed: "extensions-review.folded_viewed" };

/** One file's diff. */
export function DiffView({ item, act, busy, local, fetch, canFetch, note, room, askToLoad }: {
  item: UIItem;
  /** A session review's (#151): said in place of "no changes" for a diff with no lines (a file it does not show). */
  note?: string;
  /** The widest a comment box or thread may be: the page's by default, a side panel's own width there. */
  room?: string;
  /** A diff without its lines waits for Load diff instead of loading when it comes near (a big one). */
  askToLoad?: boolean;
} & CodeHandlers) {
  const review = useReview();
  const fetchQuiet = fetch ?? review.fetch;
  const path = item.path ?? "";
  const raw = item.hunks ?? EMPTY_HUNKS;
  const [mode, setMode] = useDiffMode();
  const roomy = useMedia("(min-width: 1024px)");
  const split = mode === "split" && roomy;
  const viewed = review.viewed(path);
  const [reason] = useState(() => foldedAtFirst({ ...item, viewed }));
  const [open, setOpen] = useNativeState(local, "open", !reason);
  const root = useRef<HTMLDivElement>(null);
  // a diff that came without its lines opens once they come
  const had = useRef(raw.length > 0);
  useEffect(() => {
    if (raw.length && !had.current) {
      had.current = true;
      setOpen(true);
    }
  }, [raw.length]);

  const cache = review.lines(path);
  const context = useDiffContext(raw, cache, item.status === "added" ? undefined : item.context, path, fetchQuiet, local);
  const selection = useDiffSelection(!!(item.comment || item.draft), local);
  const load = item.load;
  const autoLoad = !raw.length && !item.binary && reason !== "generated" && !askToLoad;
  const loadState = useDiffLoad(root, load, path, fetchQuiet, autoLoad, busy, local, canFetch);

  const setViewed = (next: boolean) => {
    if (local && busy) return;
    if (local && item.mark_viewed && fetch) {
      void fetch(item.mark_viewed, { path, viewed: String(next) }).then((result) => {
        if (!result) review.setViewed(path, viewed);
      });
    }
    review.setViewed(path, next);
    if (next) {
      setOpen(false);
      const el = root.current;
      if (el && el.getBoundingClientRect().top < 0) el.scrollIntoView({ block: "start" });
    }
  };
  useFileCommand(root, (command) => {
    switch (command) {
      case "viewed":
        setViewed(!viewed);
        if (!viewed) goTo(step("[data-diff-path]", true));
        break;
      case "fold":
        setOpen((value) => !value);
        break;
      case "comment": {
        if (!selection.picker.can || !root.current) break;
        setOpen(true);
        const spot = spotInView(root.current);
        if (spot) selection.openBox(spot);
        break;
      }
    }
  });

  const mark = statusMark(item.status);
  const threads = item.threads?.length ?? 0;
  let body: ReactNode;
  if (item.binary) body = <p className="px-4 py-4 text-center text-[12.5px] text-ink-3">{t("extensions-codeviews.binary")}</p>;
  else if (raw.length) body = open && (
    <DiffContent item={item} hunks={raw} split={split} whitespace={review.whitespace} cache={cache} context={context}
      selection={selection} act={act} busy={busy} local={local} room={room} />
  );
  else if (load) body = loadState === "loading" ? (
    <div className="flex items-center justify-center gap-2 px-4 py-3 text-[12.5px] text-ink-3">
      <Spinner />
      {t("extensions-review.loading_diff")}
    </div>
  ) : <LoadLine busy={busy === load.id} disabled={!!busy} onClick={() => act(load, { path })} title={reason === "generated" ? t("extensions-review.load_generated") : t("extensions-codeviews.load_diff")} />;
  else body = (
    <p className="px-4 py-4 text-center text-[12.5px] text-ink-3">
      {item.status === "renamed" ? t("extensions-review.renamed_only") : note ?? t("extensions-codeviews.no_changes")}
    </p>
  );
  const folded = !open && raw.length > 0 && reason && reason !== "collapsed" ? FOLD_NOTE[reason] : undefined;
  return (
    <div ref={root} className={cx(card, "code-lazy scroll-mt-3")} data-diff-path={path}>
      <div className={cx("sticky top-0 z-[2] flex h-10 items-center gap-2 bg-surface px-2.5 pointer-coarse:h-11", open && "border-b border-line")}>
        <button type="button" onClick={() => setOpen((o) => !o)} aria-expanded={open} aria-label={open ? t("extensions-codeviews.collapse") : t("extensions-codeviews.expand")} className="touch-hit flex size-7 shrink-0 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink">
          <Chevron open={open} />
        </button>
        {mark && (
          <span className={cx("w-3 shrink-0 text-center font-mono text-[11px] font-semibold", MARK[mark.tone])} aria-label={item.status}>
            {mark.letter}
          </span>
        )}
        <span className={cx("min-w-0 flex-1 truncate font-mono text-[12px] select-text", viewed ? "text-ink-3" : "text-ink")} title={item.old_path && item.old_path !== path ? `${item.old_path} → ${path}` : path} dir="rtl" style={{ textAlign: "left" }}>
          <bdi>
            {item.old_path && item.old_path !== path && <span className="text-ink-3">{item.old_path} → </span>}
            {path}
          </bdi>
        </span>
        {item.status === "renamed" && item.similarity !== undefined && <span className="hidden shrink-0 text-[11px] text-ink-3 tabular-nums sm:inline">{t("extensions-review.similar", { n: item.similarity })}</span>}
        {reason === "generated" && <span className="hidden shrink-0 sm:inline"><Pill>{t("extensions-review.generated")}</Pill></span>}
        {threads > 0 && (
          <span className="flex shrink-0 items-center gap-0.5 text-[11.5px] text-ink-3 tabular-nums">
            <Icon name="chat" size={12} />
            {threads}
          </span>
        )}
        <span className="shrink-0 font-mono text-[11.5px] tabular-nums">
          <span className="text-green">+{item.additions ?? 0}</span> <span className="text-red">−{item.deletions ?? 0}</span>
        </span>
        <button
          type="button"
          role="checkbox"
          disabled={local ? !!busy : undefined}
          aria-checked={viewed}
          onClick={() => setViewed(!viewed)}
          title={`${t("extensions-review.viewed")} (v)`}
          className={cx("touch-hit flex h-7 shrink-0 items-center gap-1.5 rounded-[8px] px-1.5 text-[11.5px] whitespace-nowrap transition-colors hover:bg-hover", viewed ? "text-green" : "text-ink-3")}
        >
          <span className={cx("flex size-3.5 items-center justify-center rounded-[4px]", viewed ? "bg-green-tint text-green" : "border border-line-strong")}>{viewed && <Icon name="check" size={10} />}</span>
          <span className="hidden sm:inline">{t("extensions-review.viewed")}</span>
        </button>
        {roomy && open && raw.length > 0 && (
          <div role="radiogroup" aria-label={t("extensions-codeviews.view_mode")} className="ml-1 hidden shrink-0 rounded-[8px] bg-field p-0.5 lg:flex">
            {(["unified", "split"] as const).map((m) => (
              <button
                key={m}
                type="button"
                role="radio"
                aria-checked={mode === m}
                onClick={() => setMode(m)}
                className={cx("h-6 rounded-[6px] px-2 text-[11.5px] whitespace-nowrap transition-colors", mode === m ? "bg-surface text-ink shadow-btn" : "text-ink-3 hover:text-ink")}
              >
                {m === "unified" ? t("extensions-codeviews.unified") : t("extensions-codeviews.split")}
              </button>
            ))}
          </div>
        )}
      </div>
      {folded && (
        <button type="button" onClick={() => setOpen(true)} className="flex w-full items-center justify-center gap-1.5 border-t border-line px-4 py-2.5 text-[12.5px] whitespace-nowrap text-ink-3 transition-colors hover:bg-hover hover:text-ink-2 pointer-coarse:min-h-11">
          {t(folded)}
          <span className="text-accent-ink">{t("extensions-review.show_diff")}</span>
        </button>
      )}
      {(open || !raw.length) && body}
    </div>
  );
}

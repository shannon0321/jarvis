import { Fragment, useEffect, useMemo, useState } from "react";
import { KEY_HELP, reviewCommand } from "../../lib/code-review";
import { useDiffMode } from "../../lib/code-view";
import { toneOf, type UIAction, type UIView } from "../../lib/extension-ui";
import { useMedia } from "../../lib/viewport";
import { t } from "../../i18n";
import { Button, cx, Dialog } from "../../ui/atoms";
import { Icon } from "../../ui/icons";
import { scrollBehavior } from "../../ui/stream/motion";
import { Box, whenDone, type CodeHandlers } from "./CodeViews";
import { currentDiff, goTo, step, tellDiff } from "./diff-navigation";
import { useReview } from "./review-context";

/** The keys of a page of diffs; ? opens their sheet. */
export function ReviewKeys({ onHelp }: { onHelp: () => void }) {
  const { whitespace, setWhitespace } = useReview();
  const [mode, setMode] = useDiffMode();
  useEffect(() => {
    const onKey = (e: KeyboardEvent) => {
      const cmd = reviewCommand(e);
      if (!cmd) return;
      switch (cmd) {
        case "next-file":
        case "prev-file":
          goTo(step("[data-diff-path]", cmd === "next-file"));
          break;
        case "next-change":
        case "prev-change":
          step("[data-change]", cmd === "next-change")?.scrollIntoView({ behavior: scrollBehavior(), block: "center" });
          break;
        case "next-thread":
        case "prev-thread":
          step("[data-unresolved]", cmd === "next-thread")?.scrollIntoView({ behavior: scrollBehavior(), block: "center" });
          break;
        case "whitespace":
          setWhitespace(!whitespace);
          break;
        case "mode":
          setMode(mode === "split" ? "unified" : "split");
          break;
        case "filter": {
          const input = document.querySelector<HTMLInputElement>("[data-file-filter]");
          if (!input) return;
          input.focus();
          break;
        }
        case "help":
          onHelp();
          break;
        default:
          tellDiff(currentDiff(), cmd);
      }
      e.preventDefault();
    };
    document.addEventListener("keydown", onKey);
    return () => document.removeEventListener("keydown", onKey);
  }, [onHelp, whitespace, setWhitespace, mode, setMode]);
  return null;
}

/** The keys' sheet. */
export function KeysHelp({ open, onClose }: { open: boolean; onClose: () => void }) {
  return (
    <Dialog open={open} onClose={onClose} width={380} title={t("extensions-review.keys")}>
      <dl className="grid grid-cols-[auto_1fr] items-center gap-x-4 gap-y-2 text-[13px]">
        {KEY_HELP.map(([keys, cmd]) => (
          <Fragment key={cmd}>
            <dt className="font-mono text-[12px] whitespace-nowrap text-ink">
              {keys.split(" / ").map((k, i) => (
                <Fragment key={k}>
                  {i > 0 && <span className="px-1 text-ink-3">/</span>}
                  <kbd className="rounded-[5px] bg-field px-1.5 py-0.5 shadow-inset-field">{k}</kbd>
                </Fragment>
              ))}
            </dt>
            <dd className="text-ink-2">{t(`extensions-review.key_${cmd.replace("-", "_")}`)}</dd>
          </Fragment>
        ))}
      </dl>
    </Dialog>
  );
}
/** Which diff is at the top of the screen (its place among the page's), following the scroll. */
function useCurrentFile(total: number): number {
  const [at, setAt] = useState(0);
  useEffect(() => {
    if (!total) return;
    let frame = 0;
    const on = () => {
      cancelAnimationFrame(frame);
      frame = requestAnimationFrame(() => {
        const els = [...document.querySelectorAll("[data-diff-path]")];
        const cur = currentDiff();
        setAt(Math.max(0, cur ? els.indexOf(cur) : 0));
      });
    };
    on();
    document.addEventListener("scroll", on, { capture: true, passive: true });
    return () => {
      cancelAnimationFrame(frame);
      document.removeEventListener("scroll", on, { capture: true });
    };
  }, [total]);
  return at;
}

/** A view's diffs and their threads: how many files, how many viewed, the threads still open. */
function tally(view: UIView, viewed: (p: string) => boolean) {
  const diffs = view.sections.flatMap((s) => s.items).filter((it) => it.type === "diff");
  const open = diffs.reduce((n, d) => n + (d.threads ?? []).filter((th) => !th.resolved && !th.pending).length, 0);
  return { files: diffs.length, viewed: diffs.filter((d) => viewed(d.path ?? "")).length, open };
}

/** Over a page of diffs: viewed so far, the open threads (pressed: the next one), whitespace, the keys. */
export function ReviewToolbar({ view, onHelp }: { view: UIView; onHelp: () => void }) {
  const review = useReview();
  const { files, viewed, open } = tally(view, review.viewed);
  const wide = useMedia("(min-width: 1024px)");
  return (
    <div className="flex min-w-0 flex-wrap items-center gap-x-3 gap-y-2 text-[12.5px]">
      {files > 1 && (
        <span className="flex items-center gap-2 whitespace-nowrap text-ink-2" title={t("extensions-review.viewed_of", { viewed, files })}>
          <span className="relative h-1.5 w-16 overflow-hidden rounded-full bg-field shadow-inset-field" aria-hidden>
            <span className="absolute inset-y-0 left-0 rounded-full bg-green transition-[width] duration-300" style={{ width: `${(viewed / files) * 100}%` }} />
          </span>
          <span className="tabular-nums">{t("extensions-review.viewed_of", { viewed, files })}</span>
        </span>
      )}
      {open > 0 && (
        <button
          type="button"
          // the next one, past the last the first: picked, then scrolled to once (scrollIntoView answers undefined, so
          // `a?.scrollIntoView() ?? b?.scrollIntoView()` would run both and always end on the first)
          onClick={() => (step("[data-unresolved]", true) ?? document.querySelector("[data-unresolved]"))?.scrollIntoView({ behavior: scrollBehavior(), block: "center" })}
          className="touch-hit flex h-7 items-center gap-1.5 rounded-[8px] px-2 whitespace-nowrap text-orange transition-colors hover:bg-hover"
          title={t("extensions-review.next_open")}
        >
          <Icon name="chat" size={13} />
          <span className="tabular-nums">{t("extensions-review.open_threads", { count: open })}</span>
          <Icon name="arrowDown" size={11} />
        </button>
      )}
      <span className="flex-1" />
      <button
        type="button"
        role="switch"
        aria-checked={review.whitespace}
        onClick={() => review.setWhitespace(!review.whitespace)}
        className={cx("touch-hit flex h-7 items-center gap-1.5 rounded-[8px] px-2 whitespace-nowrap transition-colors hover:bg-hover", review.whitespace ? "text-accent-ink" : "text-ink-3")}
      >
        <span className={cx("flex size-3.5 items-center justify-center rounded-[4px]", review.whitespace ? "bg-accent text-white" : "border border-line-strong")}>
          {review.whitespace && <Icon name="check" size={10} />}
        </span>
        {t("extensions-review.ignore_whitespace")}
      </button>
      {wide && (
        <button type="button" onClick={onHelp} aria-label={t("extensions-review.keys")} title={`${t("extensions-review.keys")} (?)`} className="flex size-7 items-center justify-center rounded-[8px] text-ink-3 transition-colors hover:bg-hover hover:text-ink">
          <Icon name="keyboard" size={14} />
        </button>
      )}
    </div>
  );
}

const BUTTON_TONE = { neutral: "secondary", positive: "accent", caution: "secondary", danger: "danger" } as const;

/** The pending review's summary and buttons (in the bar on a wide page, in a sheet on a narrow one). */
function ReviewForm({ review: r, act, busy, done }: {
  review: NonNullable<UIView["review"]>; done: () => void;
} & Pick<CodeHandlers, "act" | "busy">) {
  const [body, setBody] = useState(r.value ?? "");
  const { discard } = r;
  // closed (and the summary gone) only once it has been taken
  const press = (a: UIAction) => whenDone(act(a, { [r.name]: body }), done);
  return (
    <div className="flex flex-col gap-2.5">
      <Box value={body} onChange={setBody} placeholder={r.placeholder || t("extensions-review.summary")} onSubmit={() => r.buttons[0] && press(r.buttons[0].action)} disabled={!!busy} />
      <div className="flex flex-wrap items-center justify-end gap-2">
        {discard && (
          <Button tone="quiet" className="mr-auto" disabled={!!busy} onClick={() => press(discard)}>
            {t("extensions-review.discard")}
          </Button>
        )}
        {r.buttons.map((b, i) => (
          <Button key={i} tone={i === 0 && toneOf(b.tone) === "neutral" ? "primary" : BUTTON_TONE[toneOf(b.tone)]} busy={busy === b.action.id} disabled={!!busy && busy !== b.action.id} onClick={() => press(b.action)} title={b.title}>
            {b.title}
          </Button>
        ))}
      </div>
    </div>
  );
}

/**
 * At the foot of a page of diffs: the pending review (how many drafts; opened, its summary and buttons) and, narrow,
 * the file at the top of the screen with the one before and after.
 */
export function ReviewBar({ view, act, busy }: { view: UIView } & Pick<CodeHandlers, "act" | "busy">) {
  const wide = useMedia("(min-width: 1024px)");
  const files = useMemo(() => view.sections.flatMap((s) => s.items).filter((it) => it.type === "diff").length, [view]);
  const at = useCurrentFile(files);
  const [open, setOpen] = useState(false);
  const r = view.review;
  const drafts = r?.count ?? 0;
  if (!(r && (drafts > 0 || open)) && (wide || files < 2)) return null;
  const nav = !wide && files > 1 && (
    <div className="flex items-center gap-0.5">
      <button type="button" aria-label={t("extensions-review.prev_file")} onClick={() => goTo(step("[data-diff-path]", false))} className="touch-hit flex size-8 items-center justify-center rounded-[8px] text-ink-2 transition-colors hover:bg-hover">
        <Icon name="chevronLeft" size={14} />
      </button>
      <span className="min-w-[4.5ch] text-center text-[12.5px] text-ink-2 tabular-nums">
        {at + 1} / {files}
      </span>
      <button type="button" aria-label={t("extensions-review.next_file")} onClick={() => goTo(step("[data-diff-path]", true))} className="touch-hit flex size-8 items-center justify-center rounded-[8px] text-ink-2 transition-colors hover:bg-hover">
        <Icon name="chevronRight" size={14} />
      </button>
    </div>
  );
  return (
    <div className="sticky bottom-3 z-[3] mx-auto w-full max-w-[920px]">
      <div className="rounded-card bg-surface px-3 py-2 shadow-overlay" style={{ animation: "fade-up 220ms both" }}>
        <div className="flex min-h-9 items-center gap-2">
          {nav}
          {r && (
            <>
              <span className="flex min-w-0 flex-1 items-center gap-2 text-[13px] whitespace-nowrap text-ink">
                <Icon name="chat" size={14} className="shrink-0 text-orange" />
                <span className="truncate">{drafts ? t(wide ? "extensions-review.drafts" : "extensions-review.drafts_short", { count: drafts }) : t("extensions-review.review")}</span>
              </span>
              {wide ? (
                !open && (
                  <Button tone="primary" onClick={() => setOpen(true)}>
                    {t("extensions-review.finish")}
                  </Button>
                )
              ) : (
                <Button tone="primary" onClick={() => setOpen(true)}>
                  {t("extensions-review.submit")}
                </Button>
              )}
            </>
          )}
          {!r && <span className="flex-1" />}
        </div>
        {wide && open && r && (
          <div className="pt-2 pb-1">
            <ReviewForm review={r} act={act} busy={busy} done={() => setOpen(false)} />
          </div>
        )}
      </div>
      {!wide && r && (
        <Dialog open={open} onClose={() => setOpen(false)} width={480} title={drafts ? t("extensions-review.drafts", { count: drafts }) : t("extensions-review.review")}>
          <ReviewForm review={r} act={act} busy={busy} done={() => setOpen(false)} />
        </Dialog>
      )}
    </div>
  );
}

import { useEffect, useLayoutEffect, useRef, useState, type RefObject } from "react";
import { t } from "../../i18n";
import { SEARCH_PAGES } from "../../lib/chat-search";
import { hanLang } from "../../lib/fonts";
import { onAppSocket } from "../../lib/store";
import { documentPage } from "../../lib/visible-poll";
import { usePageVisible } from "../../lib/use-page-visible";
import { Icon } from "../../ui/icons";
import { useAnimatedPresence } from "../../ui/motion";

export interface UnreadMarker {
  id: string;
  divider: React.ReactElement;
}

export interface UnreadStart {
  id: string;
  row: string;
  count: number;
}

interface UnreadRange {
  scope: string;
  through: number;
  after: number;
}

/** Advance the visit's watched prefix only while it reaches the end. A missed range survives
 * returning to the end until the reader acknowledges it. */
export function useUnreadRange(scope: string, newest: number | undefined, read: number, unread: boolean, watching: () => boolean) {
  const [range, setRange] = useState<UnreadRange>();
  const here = range?.scope === scope ? range : undefined;
  const interrupted = useRef(false);
  useLayoutEffect(() => {
    const interrupt = () => { interrupted.current = true; };
    const offPage = documentPage.subscribe(() => { if (!documentPage.visible()) interrupt(); });
    const offSocket = onAppSocket((connected) => { if (!connected) interrupt(); });
    document.addEventListener("freeze", interrupt);
    window.addEventListener("pagehide", interrupt);
    return () => {
      offPage();
      offSocket();
      document.removeEventListener("freeze", interrupt);
      window.removeEventListener("pagehide", interrupt);
    };
  }, []);
  useLayoutEffect(() => {
    if (newest === undefined) return;
    const through = Math.max(here?.through ?? 0, newest);
    let after = Math.max(read, here?.after ?? (unread ? read : through));
    // Visibility and socket readiness may return before their catch-up data. Keep the
    // interruption until replies actually advance; an empty render cannot settle it.
    if (here && through > here.through && !interrupted.current && after >= here.through && watching()) after = Math.max(after, through);
    if (!here || through > here.through) interrupted.current = false;
    if (here?.through !== through || here.after !== after) setRange({ scope, through, after });
  });
  const after = Math.max(read, here?.after ?? read);
  return {
    after: here && after < here.through ? after : undefined,
    observed: newest !== undefined && here !== undefined && here.through >= newest,
  };
}

/** Never put a divider at a page cut. Stop at the same budget as history navigation or a stalled cursor. */
export function useUnreadPages(open: boolean, before: number | undefined, loading: boolean, older: () => void) {
  const batch = useRef({ pages: 0, before: Infinity });
  const [stopped, setStopped] = useState(false);
  useEffect(() => {
    if (!open) {
      batch.current = { pages: 0, before: Infinity };
      setStopped(false);
    } else if (before !== undefined && !loading && !stopped) {
      if (batch.current.pages >= SEARCH_PAGES || before >= batch.current.before) return setStopped(true);
      batch.current = { pages: batch.current.pages + 1, before };
      older();
    }
  }, [open, before, loading, older, stopped]);
  return before !== undefined && stopped ? () => {
    batch.current = { pages: 0, before: Infinity };
    setStopped(false);
  } : undefined;
}

/** The manager owns the receipt. Only the divider the reader has encountered belongs to this visit. */
export function useUnreadBoundary(scroller: RefObject<HTMLElement | null>, start: UnreadStart | undefined,
  jump: (marker: HTMLElement) => void, dismiss: () => void, resume?: () => void) {
  const marker = useRef<HTMLDivElement>(null);
  const [visited, setVisited] = useState<UnreadStart>();
  const [above, setAbove] = useState<string>();
  const visible = usePageVisible();
  // Keep a short thread's divider in place after its visible messages have been acknowledged.
  const anchor = start ?? visited;
  const encountered = !!anchor && visited?.id === anchor.id;
  useEffect(() => {
    const el = scroller.current;
    if (!el || !anchor || !visible) return;
    const measure = () => {
      const node = marker.current;
      if (!node || el.closest("[inert]")) return;
      const view = el.getBoundingClientRect(), rect = node.getBoundingClientRect();
      if (!view.height || !rect.height) return;
      setAbove(rect.bottom <= view.top ? anchor.id : undefined);
      if (rect.top >= view.top && rect.bottom <= view.bottom && !encountered) setVisited(anchor);
    };
    // The chat first restores its reading place, including the automatic placement at the end.
    const frame = requestAnimationFrame(measure);
    el.addEventListener("scroll", measure);
    const observer = new ResizeObserver(measure);
    observer.observe(el);
    if (el.firstElementChild) observer.observe(el.firstElementChild);
    return () => {
      cancelAnimationFrame(frame);
      observer.disconnect();
      el.removeEventListener("scroll", measure);
    };
  }, [scroller, anchor, visible, encountered]);

  const label = t("chat-chatview.unread_divider");
  const divider = anchor && (
    <div ref={marker} data-unread-divider role="separator" aria-label={label} lang={hanLang(label)}
      className="flex scroll-mt-5 items-center gap-3 text-label font-medium text-ink-2">
      <span className="h-px flex-1 bg-line" />{label}<span className="h-px flex-1 bg-line" />
    </div>
  );
  const pill = <UnreadPill open={Boolean(resume || (start && above === start.id && !encountered))}
    count={start?.count} jump={resume ?? (() => { if (marker.current) jump(marker.current); })}
    dismiss={() => { setVisited(undefined); dismiss(); }} />;
  return { anchor, divider, pill, canRead: !start || encountered };
}

function UnreadPill({ open, count, jump, dismiss }: { open: boolean; count?: number; jump: () => void; dismiss: () => void }) {
  const { mounted, leaving, ref } = useAnimatedPresence(open);
  const shown = useRef<{ label: string; count?: number }>({ label: "" });
  if (open) shown.current = { label: count ? t("chat-chatview.unread_jump", { count }) : t("chat-chatview.more_unread"), count };
  const { label, count: shownCount } = shown.current;
  if (!mounted) return null;
  const read = t("chat-chatview.mark_read");
  return (
    <div className="pointer-events-none absolute inset-x-0 top-0 z-10 flex justify-center pt-3 pb-5">
      <div ref={ref} inert={leaving} className="motion-arrive pointer-events-auto flex h-8 items-center rounded-full border border-line bg-float text-label font-medium text-ink shadow-float">
        <button type="button" data-unread-jump onClick={jump} lang={hanLang(label)}
          className="touch-hit flex h-full items-center gap-1.5 rounded-full px-3 whitespace-nowrap hover:bg-hover">
          {label}<Icon name="arrowUp" size={14} />
        </button>
        {shownCount && <>
          <span className="h-3.5 w-px bg-line" />
          <button type="button" data-unread-dismiss onClick={dismiss} title={read} aria-label={read}
            className="touch-hit flex h-full w-11 items-center justify-center rounded-full text-ink-2 hover:bg-hover hover:text-ink">
            <Icon name="check" size={14} />
          </button>
        </>}
      </div>
    </div>
  );
}

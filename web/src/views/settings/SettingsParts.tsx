import { useEffect, useRef, useState } from "react";
import { t } from "../../i18n";
import { Button, Collapse, cx, EASE } from "../../ui/atoms";
import { Icon, type IconName } from "../../ui/icons";
import { Chevron } from "../../ui/icons/IconTurn";

export const settingsInputClass =
  "h-8 w-full rounded-control bg-field px-2.5 text-meta text-ink shadow-inset-field outline-none placeholder:text-ink-3 focus:shadow-[inset_0_0_0_1px_var(--accent)] disabled:opacity-60";

export function Group({ title, footer, children, right, anchor, id }: { title?: React.ReactNode; footer?: React.ReactNode; children: React.ReactNode; right?: React.ReactNode; anchor?: string; id?: string }) {
  return (
    <section id={id} className="mb-5 scroll-mt-4 last:mb-0" data-settings-group={anchor}>
      {(title || right) && (
        <div className="mb-2 flex items-center justify-end gap-2">
          {title && <h2 className="min-w-0 flex-1 text-sm font-semibold text-ink">{title}</h2>}
          {right}
        </div>
      )}
      <div className="divide-y divide-line overflow-hidden rounded-card bg-surface shadow-card">{children}</div>
      {footer && <p className="mt-1.5 text-label leading-relaxed text-ink-3">{footer}</p>}
    </section>
  );
}


/** A list of up to ONE_PAGE entries stands on one page; a longer one goes in pages of PAGE. */
const ONE_PAGE = 12;
const PAGE = 10;
/** From this many entries a list can be searched. */
export const MANY = 8;

/** Entries on one card, in pages of PAGE past ONE_PAGE of them, with a bar that turns them. `start`: the entry the first
 *  page must hold (a link names one). A caller that filters gives a key of the filter, so the pages start over. */
export function PagedList<T>({ items, start = -1, status, children }: {
  items: T[]; start?: number; status: (page: number, pages: number) => string;
  /** One entry's row; `onPage`: the entries that stand with it. */
  children: (item: T, onPage: T[]) => React.ReactNode;
}) {
  const [page, setPage] = useState(() => start < 0 ? 1 : Math.floor(start / PAGE) + 1);
  const paged = items.length > ONE_PAGE;
  const pages = paged ? Math.ceil(items.length / PAGE) : 1;
  const at = Math.min(page, pages); // the last entry of the last page may be gone
  const onPage = paged ? items.slice((at - 1) * PAGE, at * PAGE) : items;
  return (
    <div>
      <ul className="divide-y divide-line">{onPage.map((item) => children(item, onPage))}</ul>
      {paged && (
        <div data-pages className="flex items-center gap-2 border-t border-line px-4 py-2">
          <span className="min-w-0 flex-1 text-label text-ink-3 tabular-nums">{status(at, pages)}</span>
          <Button size="sm" disabled={at === 1} onClick={() => setPage(at - 1)}>{t("settings.previous")}</Button>
          <Button size="sm" disabled={at === pages} onClick={() => setPage(at + 1)}>{t("settings.next")}</Button>
        </div>
      )}
    </div>
  );
}

/** What a list no longer has in force, folded at its foot: one line that says how many and opens. */
export function FoldGroup({ anchor, label, open, onToggle, children }: {
  anchor: string; label: string; open: boolean; onToggle: () => void; children: React.ReactNode;
}) {
  return (
    <Group anchor={anchor}>
      <div>
        <button type="button" aria-expanded={open} onClick={onToggle}
          className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-3 transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset pointer-coarse:min-h-11">
          <span className="flex-1">{label}</span>
          <Chevron open={open} from="down" size={12} className="shrink-0" />
        </button>
        <Collapse open={open} lazy>
          <div className="border-t border-line">{children}</div>
        </Collapse>
      </div>
    </Group>
  );
}

/** A search that finds nothing says so, and takes itself back. */
export function NoMatch({ anchor, text, onClear }: { anchor: string; text: string; onClear: () => void }) {
  return (
    <Group anchor={anchor}>
      <Row label={<span className="font-normal text-ink-3">{text}</span>}>
        <Button size="sm" onClick={onClear}>{t("settings.clear_search")}</Button>
      </Row>
    </Group>
  );
}

export function SettingsHint({ children, id, caution, alert }: { children: React.ReactNode; id?: string; caution?: boolean; alert?: boolean }) {
  return <p id={id} role={alert ? "alert" : undefined} className={cx("px-4 py-2.5 text-label leading-relaxed", alert ? "text-red" : caution ? "text-orange" : "text-ink-3")}>{children}</p>;
}

// A row's destructive action, confirmed in the row itself: the trigger gives way to "Cancel" and the confirm button. A
// popover under the trigger would be clipped by the card (Group's overflow-hidden) on the card's last row (#1504).
export function RowConfirm({ open, trigger, confirm, busy, onCancel, onConfirm }: {
  open: boolean;
  trigger: React.ReactNode;
  confirm: string;
  busy?: boolean;
  onCancel: () => void;
  onConfirm: () => void;
}) {
  // display:contents, so the row's flex layout sees the same children as before; it only scopes the focus moves below
  const box = useRef<HTMLSpanElement>(null);
  // which of the trigger's controls had the focus, counted from the end (ShortcutSettings' recorder keeps its place there
  // while the reset / clear buttons before it come and go), so closing hands it back to the same one
  const fromEnd = useRef(-1);
  const was = useRef(open);
  useEffect(() => {
    if (was.current === open) return;
    was.current = open;
    const el = box.current;
    if (!el) return;
    const list = [...el.querySelectorAll<HTMLElement>(FOCUSABLE)];
    // open: the trigger that had the focus is gone, so it goes to "Cancel" rather than dropping to <body>
    if (open) return list[0]?.focus({ preventScroll: true });
    // closed: back to the trigger, unless the focus has already moved somewhere else on purpose
    const active = document.activeElement;
    if (active && active !== document.body && !el.contains(active)) return;
    (list[list.length - 1 - fromEnd.current] ?? list[0])?.focus({ preventScroll: true });
  }, [open]);
  const remember = (e: React.FocusEvent) => {
    if (open || !box.current) return;
    const list = [...box.current.querySelectorAll<HTMLElement>(FOCUSABLE)];
    const i = list.indexOf(e.target as HTMLElement);
    if (i >= 0) fromEnd.current = list.length - 1 - i;
  };
  return (
    <span ref={box} className="contents" onFocus={remember}>
      {open ? (
        <span
          className="flex shrink-0 items-center gap-1"
          style={{ animation: `pop-in 160ms ${EASE} both` }}
          onKeyDown={(e) => {
            if (e.key !== "Escape" || busy) return;
            e.preventDefault();
            e.stopPropagation();
            onCancel();
          }}
        >
          <Button tone="quiet" disabled={busy} onClick={onCancel}>
            {t("common.cancel")}
          </Button>
          <Button tone="danger" busy={busy} onClick={onConfirm}>
            {confirm}
          </Button>
        </span>
      ) : (
        trigger
      )}
    </span>
  );
}

const FOCUSABLE = 'a[href], button:not([disabled]), input:not([disabled]):not([type="hidden"]), select:not([disabled]), textarea:not([disabled]), [tabindex]:not([tabindex="-1"])';

/** `wrapHint`: the hint wraps onto more lines instead of being cut at one (a sentence that says what the row does).
 *  `anchor`: the row's `data-settings-row`, where a settings search result (settings/search.ts) scrolls to. */
export function Row({ label, hint, children, onClick, mono, icon, wrapHint, wrapValue, stackOnNarrow, anchor }: { label: React.ReactNode; hint?: React.ReactNode; children?: React.ReactNode; onClick?: () => void; mono?: boolean; icon?: IconName; wrapHint?: boolean; wrapValue?: boolean; stackOnNarrow?: boolean; anchor?: string }) {
  const body = (
    <>
      {icon && (
        <span className="flex shrink-0 items-center justify-center text-ink-3">
          <Icon name={icon} size={16} />
        </span>
      )}
      <div className="min-w-0 flex-1">
        <div className="truncate text-meta font-medium text-ink max-sm:whitespace-normal max-sm:break-words">{label}</div>
        {hint && <div className={cx("mt-0.5 text-label text-ink-3", wrapHint ? "leading-snug" : "truncate max-sm:whitespace-normal max-sm:break-words")}>{hint}</div>}
      </div>
      {children !== undefined && <div className={cx("flex min-w-0 items-center gap-2 text-meta text-ink-2", wrapValue ? "max-w-1/2 shrink break-all" : "shrink-0", stackOnNarrow && "max-sm:w-full", mono && "font-mono")}>{children}</div>}
      {onClick && <Icon name="chevronRight" size={12} className="shrink-0 text-ink-3" />}
    </>
  );
  return onClick ? (
    <button type="button" onClick={onClick} data-settings-row={anchor} className="flex w-full items-center gap-3 whitespace-nowrap px-4 py-2.5 text-left focus-ring-inset transition-colors hover:bg-hover active:bg-hover-2 pointer-coarse:min-h-11">
      {body}
    </button>
  ) : (
    <div data-settings-row={anchor} className={cx("flex gap-3 px-4 py-2.5", stackOnNarrow ? "flex-col items-stretch sm:flex-row sm:items-center" : "items-center")}>{body}</div>
  );
}

/** A group's content that could not be read: what went wrong, and a button to read it again. */
export function RowFailed({ text, retry, onRetry }: { text: React.ReactNode; retry: string; onRetry: () => void }) {
  return (
    <div className="flex items-center gap-3 px-4 py-3">
      <p className="min-w-0 flex-1 text-meta text-red">{text}</p>
      <Button tone="secondary" icon="retry" onClick={onRetry}>
        {retry}
      </Button>
    </div>
  );
}

/** `animated`: crossfade tone changes (#2757). `wrap`: keep long explanatory chips inside a narrow row. */
export function Pill({ children, tone, animated, wrap }: { children: React.ReactNode; tone?: "accent" | "green" | "red" | "orange" | "attention"; animated?: boolean; wrap?: boolean }) {
  return (
    <span
      style={animated ? { transitionTimingFunction: EASE } : undefined}
      className={cx(
        animated && "transition-[background-color,color,box-shadow] duration-(--dur-state)",
        "inline-flex items-center rounded-chip px-2 text-label font-medium",
        wrap ? "min-h-5.5 max-w-full whitespace-normal break-words py-0.5 leading-snug" : "h-5.5 shrink-0 whitespace-nowrap leading-tight",
        tone === "accent" ? "bg-accent-tint text-accent-ink" : tone === "green" ? "bg-green-tint text-green" : tone === "red" ? "bg-red-tint text-red" : tone === "attention" ? "bg-field text-attention" : tone === "orange" ? "bg-orange-tint text-orange" : "bg-inset text-ink-2 shadow-hairline",
      )}
    >
      {children}
    </span>
  );
}

// The switch lives with the other atoms now (the chat's ultracode switch uses it too, #3428); settings pages keep importing it from here.
export { Switch } from "../../ui/atoms";

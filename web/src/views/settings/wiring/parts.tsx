// The pieces every section of Settings › Wiring is made of: a read with its retry, a row that opens in place, the pager
// and the filter chips.
import { createContext, useCallback, useContext, useEffect, useRef, useState, type ReactNode } from "react";
import { t } from "../../../i18n";
import { errorText } from "../../../lib/api";
import type { WiringList } from "../../../lib/types";
import { Button, Collapse, cx, Loading } from "../../../ui/atoms";
import { Chevron } from "../../../ui/icons/IconTurn";
import { Group, Row } from "../SettingsParts";

/** Reads with `read` when `key` changes or on reload(); what was read stays on screen while it is read again. */
export function useRead<T>(key: string, read: (signal: AbortSignal) => Promise<T>) {
  const [got, setGot] = useState<{ key: string; data: T } | null>(null);
  const [error, setError] = useState("");
  const [turn, setTurn] = useState(0);
  const reading = useRef(read);
  reading.current = read;
  useEffect(() => {
    const controller = new AbortController();
    reading.current(controller.signal).then(
      (data) => {
        if (controller.signal.aborted) return;
        setGot({ key, data });
        setError("");
      },
      (e: unknown) => { if (!controller.signal.aborted) setError(errorText(e)); },
    );
    return () => controller.abort();
  }, [key, turn]);
  const reload = useCallback(() => setTurn((n) => n + 1), []);
  return { data: got?.data ?? null, stale: got !== null && got.key !== key, error, reload };
}

/** What stands in a section's place before it is read, and when it could not be. */
export function Unread({ error, onRetry }: { error: string; onRetry: () => void }) {
  if (!error) return <Loading />;
  return (
    <Group anchor="wiring-failed">
      <Row label={<span className="font-normal text-ink-2">{t("wiring.load_failed")}</span>} hint={error} wrapHint>
        <Button size="sm" icon="retry" onClick={onRetry}>{t("wiring.reload")}</Button>
      </Row>
    </Group>
  );
}

/** Words in a row joined by dots; a short one is never broken across lines. Nothing when there are none. */
export function dotted(items: (string | 0 | false | undefined)[]): ReactNode {
  const shown = items.filter((item): item is string => Boolean(item));
  if (shown.length === 0) return undefined;
  return shown.map((item, i) => (
    <span key={i}>{i > 0 && "\u00a0· "}<span className={item.length <= 24 ? "whitespace-nowrap" : undefined}>{item}</span></span>
  ));
}

/** The list stands on a fold's card, so it draws none of its own. */
const InFold = createContext(false);

/** A list's card. */
export function Rows({ children, label }: { children: ReactNode; label: string }) {
  const inFold = useContext(InFold);
  return <ul aria-label={label} className={cx("divide-y divide-line", !inFold && "overflow-hidden rounded-card bg-surface shadow-card")}>{children}</ul>;
}

/** One row: its words in a button that opens what is under it, and a control of its own at its end. A row without one
 *  in a list that has them (`inset`) keeps its chevron in line with theirs. */
export function OpenRow({ id, open, onToggle, lead, title, chips, sub, trailing, inset, muted, children }: {
  id: string; open: boolean; onToggle: () => void; lead?: ReactNode; title: ReactNode; chips?: ReactNode; sub?: ReactNode;
  trailing?: ReactNode; inset?: boolean; muted?: boolean; children: ReactNode;
}) {
  return (
    <li data-wiring-row={id}>
      <div className="flex min-w-0 items-center">
        <button type="button" aria-expanded={open} onClick={onToggle}
          className="flex min-h-11 min-w-0 flex-1 items-center gap-2.5 px-4 py-2 text-left transition-colors duration-(--dur-touch) hover:bg-hover active:bg-hover-2 focus-ring-inset">
          {lead !== undefined && <span className="flex w-3 shrink-0 justify-center">{lead}</span>}
          <span className="min-w-0 flex-1">
            <span className="flex min-w-0 flex-wrap items-center gap-x-2 gap-y-0.5">
              <span className={cx("min-w-0 max-w-full truncate text-meta font-medium", muted ? "text-ink-3" : "text-ink")}>{title}</span>
              {chips}
            </span>
            {sub && <span className="mt-0.5 line-clamp-2 text-label text-ink-3">{sub}</span>}
          </span>
          <Chevron open={open} from="down" size={12} className="shrink-0 text-ink-3" />
          {!trailing && inset && <span aria-hidden="true" className="w-11 shrink-0" />}
        </button>
        {trailing && <span className="flex shrink-0 items-center pr-4">{trailing}</span>}
      </div>
      <Collapse open={open} lazy>
        <div className="flex flex-col gap-3 border-t border-line px-4 py-3 text-label text-ink-2">{children}</div>
      </Collapse>
    </li>
  );
}

/** The switched-off rows of a list, folded away under it; `children` is drawn once it is opened. */
export function Folded({ count, children }: { count: number; children: ReactNode }) {
  const [shown, setShown] = useState(false);
  if (count === 0) return null;
  return (
    <div data-wiring-folded="" className="mt-3 overflow-hidden rounded-card bg-surface shadow-card">
      <button type="button" aria-expanded={shown} onClick={() => setShown((s) => !s)}
        className="flex min-h-10 w-full items-center gap-2.5 px-4 py-2 text-left text-meta text-ink-3 hover:bg-hover focus-ring-inset pointer-coarse:min-h-11">
        <span className="flex-1">{t("wiring.inactive", { count })}</span>
        <Chevron open={shown} from="down" size={12} className="shrink-0" />
      </button>
      <Collapse open={shown} lazy>
        {shown && <div className="border-t border-line"><InFold.Provider value>{children}</InFold.Provider></div>}
      </Collapse>
    </div>
  );
}

/** A word on a flat ground; `tone` colours only the word. */
export function Chip({ children, tone }: { children: ReactNode; tone?: "attention" | "red" }) {
  return (
    <span className={cx("inline-flex h-5.5 shrink-0 items-center rounded-chip bg-field px-2 text-label",
      tone === "attention" ? "text-attention" : tone === "red" ? "text-red" : "text-ink-3")}>
      {children}
    </span>
  );
}

/** A fact of an opened row: its name, then it. */
export function Fact({ name, children }: { name: string; children: ReactNode }) {
  return (
    <div className="flex min-w-0 gap-3">
      <dt className="w-20 shrink-0 text-ink-3">{name}</dt>
      <dd className="min-w-0 flex-1 break-words text-ink">{children}</dd>
    </div>
  );
}

/** The pages of a list longer than one: nothing for a shorter one. `folded`: the pages of its switched-off rows. */
export function Pager({ list, folded, onPage }: { list: Pick<WiringList, "page" | "total_pages" | "counts">; folded?: boolean; onPage: (page: number) => void }) {
  if (list.total_pages <= 1) return null;
  return (
    <div data-wiring-pages className={folded ? "flex items-center gap-2 border-t border-line px-4 py-2" : "mt-2 flex items-center gap-2"}>
      <span className="min-w-0 flex-1 text-label text-ink-3 tabular-nums">
        {t("wiring.page_status", { page: list.page, pages: list.total_pages, count: folded ? list.counts.inactive : list.counts.total - list.counts.inactive })}
      </span>
      <Button size="sm" disabled={list.page === 1} onClick={() => onPage(list.page - 1)}>{t("wiring.previous")}</Button>
      <Button size="sm" disabled={list.page === list.total_pages} onClick={() => onPage(list.page + 1)}>{t("wiring.next")}</Button>
    </div>
  );
}

const chip = (on: boolean) => cx(
  "touch-hit inline-flex h-7 shrink-0 items-center gap-1.5 rounded-control px-2.5 text-meta whitespace-nowrap transition-colors duration-(--dur-touch) pointer-coarse:h-9",
  on ? "bg-accent-tint text-ink shadow-btn" : "text-ink-2 hover:bg-hover hover:text-ink active:bg-hover-2",
);

/** Choices, on as many rows as they need: none is cut off at the edge of a phone. */
export function Chips<K extends string>({ label, items, value, onPick, trailing }: {
  label: string; items: { key: K; label: string; count?: number }[]; value: K; onPick: (key: K) => void; trailing?: ReactNode;
}) {
  return (
    <div role="group" aria-label={label} className="flex max-w-full min-w-0 flex-wrap items-center gap-x-1 gap-y-1.5">
      {items.map((item) => (
        <button key={item.key} type="button" aria-pressed={value === item.key} onClick={() => onPick(item.key)} className={chip(value === item.key)}>
          {item.label}
          {item.count !== undefined && <span className="text-label text-ink-3 tabular-nums">{item.count}</span>}
        </button>
      ))}
      {trailing}
    </div>
  );
}
